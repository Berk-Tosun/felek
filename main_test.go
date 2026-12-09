package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Berk-Tosun/felek/internal/skill"
)

func TestCLIUsage(t *testing.T) {
	cfg := fixture(t, "")
	cases := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--help"}, 0, "Commands:"},
		{[]string{"version"}, 0, "felek "},
		{[]string{"version", "extra"}, 2, "Usage:"},
		{[]string{"--version"}, 2, "flag provided but not defined"},
		{[]string{}, 2, "Usage:"},
		{[]string{"--config", cfg, "run"}, 2, "Usage:"},
		{[]string{"--config", cfg, "bogus"}, 2, "Usage:"},
		{[]string{"--config", cfg, "ls", "--bogus"}, 2, "felek: ls: flag provided but not defined: -bogus"},
		{[]string{"--config", cfg, "ls", "--bogus"}, 2, "Usage:"},
		{[]string{"--config", cfg, "ls", "-h"}, 0, "--runs"},
		{[]string{"--config", cfg, "ls", "--help"}, 0, "--cm"},
		{[]string{"--config", cfg, "ls", "--cm"}, 0, "MATRIX"},
		{[]string{"--config", cfg, "ls", "--runs", "--cm"}, 0, "SEEN"},
		{[]string{"--config", cfg, "ls", "--path"}, 0, "PATH"},
		{[]string{"--config", cfg, "ls", "--help"}, 0, "--path"},
		{[]string{"--config", cfg, "ls", "extra"}, 2, `felek: ls: unexpected argument "extra"`},
		{[]string{"ls", "--config", cfg}, 2, "--config goes before the command"},
		{[]string{"ls", "--config=" + cfg}, 2, "--config goes before the command"},
		{[]string{"--config", cfg, "serve", "extra"}, 2, "Usage:"},
		{[]string{"--config", filepath.Join(t.TempDir(), "missing.yaml"), "serve"}, 1, "no such file"},
		{[]string{"--config", cfg, "add"}, 2, "Usage:"},
		{[]string{"--config", cfg, "add", "a", "b"}, 2, "Usage:"},
		{[]string{"--config", cfg, "remove"}, 2, "Usage:"},
		{[]string{"--config"}, 2, "flag needs an argument"},
		{[]string{"--config", cfg, "run", "nope"}, 1, "no SKILL.md"},
		{[]string{"--config", cfg, "add", t.TempDir()}, 1, "no SKILL.md"},
		{[]string{"--config", cfg, "remove", "nope"}, 1, "no skill named"},
		{[]string{"--config", cfg, "remove", "manual"}, 0, ""},
		{[]string{"--config", filepath.Join(t.TempDir(), "missing.yaml"), "ls"}, 1, "no such file"},
	}
	t.Setenv("K", "k")
	t.Setenv("T", "t")
	for _, tc := range cases {
		var stdout, stderr strings.Builder
		code := cli(tc.args, &stdout, &stderr)
		if code != tc.code || !strings.Contains(stderr.String()+stdout.String(), tc.want) {
			t.Errorf("cli(%v) = %d, %q; want %d containing %q", tc.args, code, stderr.String(), tc.code, tc.want)
		}
	}
}

func TestCLIDefaultConfig(t *testing.T) {
	xdg := t.TempDir()
	writeFile(t, filepath.Join(xdg, "felek", "config.yaml"), globalConfig)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	code, stdout, stderr := cliRun(t, "ls")
	if code != 0 || !strings.Contains(stdout, "no skills added") {
		t.Errorf("ls with $XDG_CONFIG_HOME/felek/config.yaml: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if _, err := os.Lstat(filepath.Join(xdg, "felek", "skills")); err == nil {
		t.Error("ls must not create the skills folder")
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if code, _, stderr := cliRun(t, "ls"); code != 1 || !strings.Contains(stderr, "felek:") {
		t.Errorf("no config dir: exit %d, stderr %q", code, stderr)
	}
}

// fakeLLM is an OpenAI-compatible endpoint that answers every call with reply, or fails with
// status when it is not 200. It counts calls and keeps the last system prompt.
type fakeLLM struct {
	reply  string
	status int
	calls  atomic.Int32
	system atomic.Value
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	var req struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if len(req.Messages) > 0 {
		f.system.Store(req.Messages[0].Content)
	}
	if f.status != 0 && f.status != http.StatusOK {
		w.WriteHeader(f.status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "model not found"}})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": f.reply}}},
		"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
	})
}

// consoleHome is a fake setup whose LLM is f, unsandboxed so scripts run without bwrap.
func consoleHome(t *testing.T, f *fakeLLM) *home {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("K", "sk-test")
	return newHome(t, "llm: {base_url: "+srv.URL+", model: m, api_key_env: K}\nsandbox: false\n")
}

func cliRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut strings.Builder
	code = cli(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestCLIRun(t *testing.T) {
	f := &fakeLLM{reply: "Iron Maiden on Friday."}
	h := consoleHome(t, f)
	s := h.skill("concerts", "scripts: {run: [\"echo found: Iron Maiden\", \"echo noise >&2\"]}\ncontext: [datetime]\noutput: console\n")

	code, stdout, stderr := cliRun(t, "--config", h.config, "run", s.Dir)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if stdout != "Iron Maiden on Friday.\n" {
		t.Errorf("stdout = %q", stdout)
	}
	assertContains(t, stderr, "msg=\"running script\"", "msg=\"calling llm\"", "status=ok tokens=7", "not sandboxed (sandbox: false)")
	system, _ := f.system.Load().(string)
	assertContains(t, system, "Say hi.", "Current date and time:", "<script-output command=\"echo found: Iron Maiden\">\nfound: Iron Maiden\n")

	run, ok, err := s.LatestRun()
	if !ok || err != nil {
		t.Fatalf("no run recorded: %v", err)
	}
	rec, err := run.Record()
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != skill.StatusOK || rec.Trigger != "manual" || rec.Sandbox || rec.Model != "m" || rec.Usage.TotalTokens != 7 {
		t.Errorf("run.yaml = %+v", rec)
	}
	output, _ := os.ReadFile(filepath.Join(run.Dir, "output.md"))
	if string(output) != "Iron Maiden on Friday." {
		t.Errorf("output.md = %q", output)
	}
	log, _ := os.ReadFile(run.LogPath())
	assertContains(t, string(log), "found: Iron Maiden", "noise", "Iron Maiden on Friday.")

	if _, err := os.Stat(filepath.Join(h.root, "skills")); !os.IsNotExist(err) {
		t.Error("felek run must not add the skill")
	}
}

func TestCLIRunFailures(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		scripts string
		calls   int32
		want    string
	}{
		{"llm error", http.StatusNotFound, "[]", 1, "❌ hello failed: llm: 404 Not Found: model not found"},
		{"script fails before the llm call", 0, `["echo boom >&2; exit 3"]`, 0, `❌ hello failed: script "echo boom >&2; exit 3" exited 3: boom`},
		{"empty reply", 0, "[]", 1, "❌ hello failed: the model returned an empty message"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeLLM{status: tc.status}
			h := consoleHome(t, f)
			s := h.skill("hello", "output: console\nscripts: {run: "+tc.scripts+"}\n")

			code, stdout, stderr := cliRun(t, "--config", h.config, "run", s.Dir)
			if code != 1 || !strings.Contains(stderr, "felek: run failed") {
				t.Errorf("exit %d, stderr %q; want 1 and run failed", code, stderr)
			}
			if strings.TrimSpace(stdout) != tc.want {
				t.Errorf("delivered %q, want %q", stdout, tc.want)
			}
			if got := f.calls.Load(); got != tc.calls {
				t.Errorf("llm called %d times, want %d", got, tc.calls)
			}
			run, _, _ := s.LatestRun()
			if rec, _ := run.Record(); rec.Status != skill.StatusFailed || rec.Error == "" {
				t.Errorf("run.yaml = %+v", rec)
			}
		})
	}
}

func TestCLIRunNotStarted(t *testing.T) {
	h := consoleHome(t, &fakeLLM{reply: "x"})
	invalid := h.skill("invalid", "output: email\n")
	telegram := h.skill("telegram", "") // output: telegram by default; no telegram configured
	for _, tc := range []struct {
		s    skill.Skill
		want string
	}{
		{invalid, `unknown output "email"`},
		{telegram, "needs a telegram section"},
	} {
		code, _, stderr := cliRun(t, "--config", h.config, "run", tc.s.Dir)
		if code != 1 || !strings.Contains(stderr, tc.want) {
			t.Errorf("run %s: exit %d, stderr %q; want 1 containing %q", tc.s.Name, code, stderr, tc.want)
		}
		if _, ok, _ := tc.s.LatestRun(); ok {
			t.Errorf("run %s: no run folder when the run cannot start", tc.s.Name)
		}
	}

	t.Setenv("K", "")
	os.Unsetenv("K")
	code, _, stderr := cliRun(t, "--config", h.config, "run", invalid.Dir)
	if code != 1 || !strings.Contains(stderr, "env K is not set") {
		t.Errorf("missing api key: exit %d, stderr %q", code, stderr)
	}
}

func TestCLIAddRemove(t *testing.T) {
	h := consoleHome(t, &fakeLLM{})
	s := h.skill("news", "output: console\nschedule: \"0 7 * * *\"\n")

	code, stdout, stderr := cliRun(t, "--config", h.config, "add", s.Dir)
	if code != 0 || !strings.HasPrefix(stdout, "added news: "+s.Dir+" (0 7 * * *, next ") {
		t.Fatalf("add: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	assertContains(t, stdout, "\nwarning: felek serve is not running")
	serving(t, h.config)
	if code, stdout, _ := cliRun(t, "--config", h.config, "add", s.Dir); code != 0 || strings.Contains(stdout, "warning") {
		t.Errorf("adding again must be a no-op, with serve running no warning: exit %d, stdout %q", code, stdout)
	}
	assertContains(t, line(t, ls(t, h.config), "news"), "0 7 * * *")

	clash := filepath.Join(h.root, "other", "news")
	writeFile(t, filepath.Join(clash, "SKILL.md"), "x")
	if code, _, stderr := cliRun(t, "--config", h.config, "add", clash); code != 1 || !strings.Contains(stderr, "already added") {
		t.Errorf("same name, other folder: exit %d, stderr %q", code, stderr)
	}

	// A config error warns but still adds: the user fixes it in place.
	broken := h.skill("broken", "schedule: never\n")
	code, stdout, _ = cliRun(t, "--config", h.config, "add", broken.Dir)
	if code != 0 {
		t.Errorf("add broken: exit %d", code)
	}
	assertContains(t, stdout, "warning:", `schedule "never"`, "added broken")
	assertLacks(t, stdout, "(manual)", "next")

	manual := h.skill("manual", "output: console\n")
	if _, stdout, _ = cliRun(t, "--config", h.config, "add", manual.Dir); stdout != "added manual: "+manual.Dir+" (manual)\n" {
		t.Errorf("add manual: stdout %q", stdout)
	}

	if code, _, _ := cliRun(t, "--config", h.config, "remove", "news"); code != 0 {
		t.Errorf("remove: exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "felek", "config.yaml")); err != nil {
		t.Errorf("remove must leave the skill folder untouched: %v", err)
	}
	for _, l := range ls(t, h.config) {
		if strings.HasPrefix(l, "news ") {
			t.Errorf("news still listed after remove: %q", l)
		}
	}
}
