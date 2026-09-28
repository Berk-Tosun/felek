// Package agent is felek's minimal agent loop: call the model, run the tools it asks for,
// repeat until it answers without tool calls or the Budget runs out.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Berk-Tosun/felek/internal/llm"
)

// UserMessage is the only user turn of a Run.
const UserMessage = "Run."

// Chatter is the LLM.
type Chatter interface {
	Chat(ctx context.Context, msgs []llm.Message, tools []llm.Tool) (llm.Message, llm.Usage, error)
}

// Tool is a function the model may call. Call returns text for the model; failures are
// reported to the model as text too, so it can recover.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema
	Call        func(ctx context.Context, args json.RawMessage) string
}

// Budget bounds a Run.
type Budget struct {
	MaxCalls  int
	MaxTokens int
}

// Usage is what a Run consumed.
type Usage struct {
	Calls            int
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// ErrBudget is wrapped by errors from an exhausted Budget.
var ErrBudget = errors.New("budget exceeded")

// Run executes the loop and returns the model's final message. Everything sent and received
// is written to log. A final answer is accepted even if its call crossed max_tokens: the run
// already ended; the budget only stops further calls.
func Run(ctx context.Context, c Chatter, system string, tools []Tool, b Budget, log io.Writer) (string, Usage, error) {
	var usage Usage
	defs := make([]llm.Tool, len(tools))
	byName := make(map[string]Tool, len(tools))
	for i, t := range tools {
		defs[i] = llm.Tool{Type: "function", Function: llm.Function{Name: t.Name, Description: t.Description, Parameters: t.Parameters}}
		byName[t.Name] = t
	}

	msgs := []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: UserMessage}}
	section(log, "system", system)
	for _, d := range defs {
		fmt.Fprintf(log, "tool available: %s\n", d.Function.Name)
	}
	section(log, "user", UserMessage)

	for {
		if usage.Calls >= b.MaxCalls {
			return "", usage, fmt.Errorf("%w: max_calls (%d)", ErrBudget, b.MaxCalls)
		}
		if b.MaxTokens > 0 && usage.TotalTokens >= b.MaxTokens {
			return "", usage, fmt.Errorf("%w: max_tokens (%d used of %d)", ErrBudget, usage.TotalTokens, b.MaxTokens)
		}

		msg, u, err := c.Chat(ctx, msgs, defs)
		if err != nil {
			fmt.Fprintf(log, "\nerror: %v\n", err)
			return "", usage, err
		}
		usage.Calls++
		usage.PromptTokens += u.PromptTokens
		usage.CompletionTokens += u.CompletionTokens
		usage.TotalTokens += u.TotalTokens

		section(log, fmt.Sprintf("assistant · call %d · %d tokens", usage.Calls, u.TotalTokens), msg.Content)
		for _, tc := range msg.ToolCalls {
			fmt.Fprintf(log, "→ %s %s\n", tc.Function.Name, tc.Function.Arguments)
		}

		if len(msg.ToolCalls) == 0 {
			out := strings.TrimSpace(msg.Content)
			if out == "" {
				return "", usage, errors.New("the model returned an empty final message")
			}
			return out, usage, nil
		}

		msgs = append(msgs, llm.Message{Role: "assistant", Content: msg.Content, ToolCalls: msg.ToolCalls})
		for _, tc := range msg.ToolCalls {
			result := call(ctx, byName, tc)
			section(log, "tool "+tc.Function.Name, result)
			msgs = append(msgs, llm.Message{Role: "tool", ToolCallID: tc.ID, Content: result})
		}
	}
}

func call(ctx context.Context, tools map[string]Tool, tc llm.ToolCall) string {
	t, ok := tools[tc.Function.Name]
	if !ok {
		return fmt.Sprintf("error: unknown tool %q", tc.Function.Name)
	}
	args := json.RawMessage(tc.Function.Arguments)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !json.Valid(args) {
		return "error: arguments are not valid JSON"
	}
	return t.Call(ctx, args)
}

func section(w io.Writer, title, body string) {
	fmt.Fprintf(w, "\n=== %s ===\n%s\n", title, strings.TrimRight(body, "\n"))
}
