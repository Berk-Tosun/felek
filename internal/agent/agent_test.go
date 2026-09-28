package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Berk-Tosun/felek/internal/llm"
	"github.com/Berk-Tosun/felek/internal/sandbox"
)

// script is a fake Chatter replaying canned replies and recording what it was sent.
type script struct {
	replies []llm.Message
	tokens  int
	seen    [][]llm.Message
}

func (s *script) Chat(_ context.Context, msgs []llm.Message, _ []llm.Tool) (llm.Message, llm.Usage, error) {
	s.seen = append(s.seen, msgs)
	if len(s.replies) == 0 {
		return llm.Message{}, llm.Usage{}, errors.New("no more replies")
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r, llm.Usage{PromptTokens: s.tokens - 1, CompletionTokens: 1, TotalTokens: s.tokens}, nil
}

func toolCall(id, name, args string) llm.Message {
	tc := llm.ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, args
	return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}
}

func answer(s string) llm.Message { return llm.Message{Role: "assistant", Content: s} }

func echoTool() Tool {
	return Tool{Name: "echo", Parameters: json.RawMessage(`{}`), Call: func(_ context.Context, a json.RawMessage) string {
		return "echo:" + string(a)
	}}
}

func TestRunLoop(t *testing.T) {
	c := &script{tokens: 10, replies: []llm.Message{
		toolCall("1", "echo", `{"x":1}`),
		toolCall("2", "nope", `{}`),
		answer("  Concerts: Iron Maiden.\n"),
	}}
	var log strings.Builder
	out, usage, err := Run(context.Background(), c, "SYSTEM", []Tool{echoTool()}, Budget{MaxCalls: 5}, &log)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Concerts: Iron Maiden." {
		t.Errorf("out = %q", out)
	}
	if usage.Calls != 3 || usage.TotalTokens != 30 {
		t.Errorf("usage = %+v", usage)
	}

	first := c.seen[0]
	if first[0].Role != "system" || first[0].Content != "SYSTEM" || first[1].Content != UserMessage {
		t.Errorf("first request = %+v", first)
	}
	last := c.seen[2]
	if got := last[len(last)-3]; got.Role != "tool" || got.ToolCallID != "1" || got.Content != `echo:{"x":1}` {
		t.Errorf("tool result = %+v", got)
	}
	if got := last[len(last)-1]; !strings.Contains(got.Content, `unknown tool "nope"`) {
		t.Errorf("unknown tool result = %+v", got)
	}
	for _, want := range []string{"=== system ===\nSYSTEM", "=== user ===\nRun.", `→ echo {"x":1}`, "=== tool echo ===", "Iron Maiden"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log.String())
		}
	}
}

func TestRunBudget(t *testing.T) {
	loop := func() []llm.Message {
		return []llm.Message{toolCall("1", "echo", "{}"), toolCall("2", "echo", "{}"), toolCall("3", "echo", "{}"), answer("done")}
	}

	t.Run("max_calls", func(t *testing.T) {
		c := &script{tokens: 1, replies: loop()}
		_, usage, err := Run(context.Background(), c, "", []Tool{echoTool()}, Budget{MaxCalls: 2}, &strings.Builder{})
		if !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "max_calls") || usage.Calls != 2 {
			t.Errorf("err=%v usage=%+v", err, usage)
		}
	})

	t.Run("max_tokens", func(t *testing.T) {
		c := &script{tokens: 100, replies: loop()}
		_, usage, err := Run(context.Background(), c, "", []Tool{echoTool()}, Budget{MaxCalls: 10, MaxTokens: 150}, &strings.Builder{})
		if !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "max_tokens") || usage.Calls != 2 {
			t.Errorf("err=%v usage=%+v", err, usage)
		}
	})

	t.Run("final answer crossing max_tokens is kept", func(t *testing.T) {
		c := &script{tokens: 100, replies: []llm.Message{answer("done")}}
		out, _, err := Run(context.Background(), c, "", nil, Budget{MaxCalls: 1, MaxTokens: 50}, &strings.Builder{})
		if err != nil || out != "done" {
			t.Errorf("out=%q err=%v", out, err)
		}
	})
}

func TestRunErrors(t *testing.T) {
	c := &script{replies: []llm.Message{answer("   ")}}
	if _, _, err := Run(context.Background(), c, "", nil, Budget{MaxCalls: 3}, &strings.Builder{}); err == nil {
		t.Error("empty final message must fail")
	}
	c = &script{}
	if _, _, err := Run(context.Background(), c, "", nil, Budget{MaxCalls: 3}, &strings.Builder{}); err == nil {
		t.Error("llm error must fail")
	}
}

func TestReadFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "skill")
	os.MkdirAll(filepath.Join(dir, "felek", "runs", "20260901-0800"), 0o755)
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("instructions"), 0o644)
	os.WriteFile(filepath.Join(root, "secret"), []byte("nope"), 0o644)
	os.Symlink(filepath.Join(root, "secret"), filepath.Join(dir, "link"))
	os.WriteFile(filepath.Join(dir, "big"), []byte(strings.Repeat("a", MaxFileSize+10)), 0o644)

	tool := ReadFile(dir)
	read := func(p string) string {
		b, _ := json.Marshal(map[string]string{"path": p})
		return tool.Call(context.Background(), b)
	}

	cases := map[string]struct{ path, want string }{
		"file":             {"SKILL.md", "instructions"},
		"absolute inside":  {filepath.Join(dir, "SKILL.md"), "instructions"},
		"directory":        {"felek/runs", "20260901-0800/"},
		"root listing":     {".", "SKILL.md\n"},
		"dotdot escape":    {"../secret", "outside the skill directory"},
		"symlink escape":   {"link", "outside the skill directory"},
		"absolute outside": {"/etc/passwd", "outside the skill directory"},
		"missing":          {"nope.md", "not found"},
		"truncated":        {"big", "[truncated at"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := read(tc.path); !strings.Contains(got, tc.want) {
				t.Errorf("read(%q) = %.100q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestExec(t *testing.T) {
	dir := t.TempDir()
	tool := Exec(sandbox.Spec{Dir: dir})
	got := tool.Call(context.Background(), json.RawMessage(`{"command":"echo hi; exit 2"}`))
	if got != "hi\n\n[exit code 2]" {
		t.Errorf("got %q", got)
	}
	if got := tool.Call(context.Background(), json.RawMessage(`{"command":""}`)); !strings.HasPrefix(got, "error") {
		t.Errorf("empty command: %q", got)
	}
}
