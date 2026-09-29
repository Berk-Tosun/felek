// Package runner is the Run pipeline shared by `felek run` and `felek serve`: create the run
// folder, run the skill's scripts, make one LLM call, record everything, and deliver exactly
// one message.
package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/llm"
	"github.com/Berk-Tosun/felek/internal/sandbox"
	"github.com/Berk-Tosun/felek/internal/skill"
	"github.com/Berk-Tosun/felek/internal/telegram"
)

// Triggers recorded in run.yaml.
const (
	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
)

// FinalLine is appended to every prompt.
const FinalLine = "Your final message is delivered to the user as-is."

// UserMessage is the only user turn of a Run.
const UserMessage = "Run."

// Script limits.
const (
	ScriptTimeout   = 2 * time.Minute
	MaxScriptOutput = 64 << 10
)

const deliveryTimeout = 2 * time.Minute

// Chatter is the LLM.
type Chatter interface {
	Chat(ctx context.Context, msgs []llm.Message) (string, llm.Usage, error)
}

// Script is one script's command and stdout, as given to the model.
type Script struct {
	Command string
	Stdout  string
}

// Messenger carries an Output to the skill's Channel.
type Messenger interface {
	Deliver(ctx context.Context, s skill.Skill, text string) ([]int64, error)
}

// Runner runs skills.
type Runner struct {
	Global    *config.Global
	LLM       Chatter
	Messenger Messenger
	Now       func() time.Time // defaults to time.Now
}

// Run executes one Run of s. It returns an error only when no run could be started (invalid
// config, another run in progress, unwritable folder); failures during the run are recorded in
// run.yaml and delivered as `❌ <skill> failed: <reason>`.
func (r *Runner) Run(ctx context.Context, s skill.Skill, trigger string) (skill.Run, skill.Record, error) {
	cfg, err := r.Global.LoadSkill(s.Dir)
	if err != nil {
		return skill.Run{}, skill.Record{}, err
	}
	unlock, err := s.Lock()
	if err != nil {
		return skill.Run{}, skill.Record{}, fmt.Errorf("%s: %w", s.Name, err)
	}
	defer unlock()

	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	started := now()
	run, err := s.NewRun(started)
	if err != nil {
		return skill.Run{}, skill.Record{}, err
	}
	rec := skill.Record{
		Skill:   s.Name,
		Trigger: trigger,
		Status:  skill.StatusRunning,
		Started: started.Truncate(time.Second),
		Model:   r.Global.LLM.Model,
		Sandbox: r.Global.Sandbox,
	}
	if err := run.SetRecord(rec); err != nil {
		return run, rec, err
	}

	env, envErr := sandbox.HostEnv(cfg.Env)
	redact := redactor(env)

	logFile, err := os.Create(run.LogPath())
	if err != nil {
		return run, rec, err
	}
	defer logFile.Close()
	log := &redactWriter{w: logFile, redact: redact}

	text, usage, runErr := "", llm.Usage{}, envErr
	if envErr == nil {
		text, usage, runErr = r.execute(ctx, s, cfg, env, started, redact, log)
	}
	rec.Usage = skill.Usage(usage)

	if runErr != nil {
		reason := runErr.Error()
		if ctx.Err() != nil {
			reason = "interrupted (felek stopped)"
		}
		reason = redact(reason)
		fmt.Fprintf(log, "\n=== failed ===\n%s\n", reason)
		rec.Status, rec.Error = skill.StatusFailed, reason
		text = fmt.Sprintf("❌ %s failed: %s", s.Name, reason)
	} else {
		rec.Status = skill.StatusOK
	}
	text = redact(text)
	if err := run.WriteOutput(text); err != nil {
		fmt.Fprintf(log, "\nwriting output.md: %v\n", err)
	}

	// Deliver even when ctx is cancelled, so a stopped run still reports it failed.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deliveryTimeout)
	defer cancel()
	ids, derr := r.Messenger.Deliver(dctx, s, text)
	rec.Messages = ids
	if derr != nil {
		rec.DeliveryError = redact(derr.Error())
	}
	rec.Finished = now().Truncate(time.Second)
	return run, rec, run.SetRecord(rec)
}

func (r *Runner) execute(ctx context.Context, s skill.Skill, cfg config.Skill, env []string, now time.Time, redact func(string) string, log io.Writer) (string, llm.Usage, error) {
	instructions, err := s.Instructions()
	if err != nil {
		return "", llm.Usage{}, err
	}
	scripts, err := r.runScripts(ctx, s, cfg, env, redact, log)
	if err != nil {
		return "", llm.Usage{}, err
	}

	system := Prompt(instructions, cfg.Context, now, scripts)
	section(log, "system", system)
	section(log, "user", UserMessage)
	reply, usage, err := r.LLM.Chat(ctx, []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: UserMessage}})
	if err != nil {
		return "", usage, err
	}
	section(log, fmt.Sprintf("assistant · %d tokens", usage.TotalTokens), reply)
	out := strings.TrimSpace(reply)
	if out == "" {
		return "", usage, errors.New("the model returned an empty message")
	}
	return out, usage, nil
}

// runScripts runs the skill's scripts in order and returns their stdout, redacted. Any script
// that fails, times out or writes too much fails the run before the LLM is called.
func (r *Runner) runScripts(ctx context.Context, s skill.Skill, cfg config.Skill, env []string, redact func(string) string, log io.Writer) ([]Script, error) {
	if len(cfg.Scripts) == 0 {
		return nil, nil
	}
	spec := sandbox.Spec{Dir: s.Dir, Enabled: r.Global.Sandbox, Network: cfg.Network, Env: env}
	if spec.Enabled {
		if err := sandbox.Available(); err != nil {
			return nil, err
		}
	}
	var scripts []Script
	for _, c := range cfg.Scripts {
		res, err := sandbox.Run(ctx, spec, c, ScriptTimeout, MaxScriptOutput)
		if err != nil {
			return nil, fmt.Errorf("script %q: %w", c, err)
		}
		stdout, stderr := redact(res.Stdout), redact(res.Stderr)
		section(log, fmt.Sprintf("script %s · exit %d", c, res.ExitCode), stdout)
		if stderr != "" {
			section(log, "stderr", stderr)
		}
		switch {
		case res.TimedOut:
			return nil, fmt.Errorf("script %q timed out after %s", c, ScriptTimeout)
		case res.ExitCode != 0:
			return nil, fmt.Errorf("script %q exited %d%s", c, res.ExitCode, lastLine(stderr))
		case res.Truncated:
			return nil, fmt.Errorf("script %q wrote more than %d KB", c, MaxScriptOutput>>10)
		}
		scripts = append(scripts, Script{Command: c, Stdout: stdout})
	}
	return scripts, nil
}

// lastLine is ": <last non-empty line>" of stderr, or "" when there is none.
func lastLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return ""
	}
	if len(last) > 200 {
		last = last[:200] + "…"
	}
	return ": " + last
}

// Prompt is the system prompt: SKILL.md, the declared Context, the scripts' output and the
// fixed final line.
func Prompt(instructions string, contexts []string, now time.Time, scripts []Script) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(instructions))
	b.WriteString("\n\n---\n")
	for _, c := range contexts {
		switch c {
		case "datetime":
			fmt.Fprintf(&b, "Current date and time: %s\n", now.Format("Monday, 2 January 2006, 15:04 MST (UTC-07:00)"))
		}
	}
	for _, sc := range scripts {
		out := strings.TrimRight(sc.Stdout, "\n")
		if strings.TrimSpace(out) == "" {
			out = "(no output)"
		}
		fmt.Fprintf(&b, "<script-output command=%q>\n%s\n</script-output>\n", sc.Command, out)
	}
	b.WriteString(FinalLine + "\n")
	return b.String()
}

func section(w io.Writer, title, body string) {
	fmt.Fprintf(w, "\n=== %s ===\n%s\n", title, strings.TrimRight(body, "\n"))
}

// redactor replaces each env value with [REDACTED:NAME], longest values first.
func redactor(env []string) func(string) string {
	type pair struct{ name, value string }
	var pairs []pair
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if value != "" {
			pairs = append(pairs, pair{name, value})
		}
	}
	if len(pairs) == 0 {
		return func(s string) string { return s }
	}
	slices.SortFunc(pairs, func(a, b pair) int { return cmp.Compare(len(b.value), len(a.value)) })
	var args []string
	for _, p := range pairs {
		args = append(args, p.value, "[REDACTED:"+p.name+"]")
	}
	return strings.NewReplacer(args...).Replace
}

// redactWriter redacts each write; the runner writes whole sections at once.
type redactWriter struct {
	w      io.Writer
	redact func(string) string
}

func (rw *redactWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(rw.w, rw.redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// New builds a Runner from the global config, reading secrets from the environment.
func New(g *config.Global) (*Runner, *telegram.Bot, error) {
	apiKey, ok := os.LookupEnv(g.LLM.APIKeyEnv)
	if !ok {
		return nil, nil, fmt.Errorf("llm: env %s is not set", g.LLM.APIKeyEnv)
	}
	token := os.Getenv(g.Telegram.TokenEnv)
	if token == "" {
		return nil, nil, fmt.Errorf("telegram: env %s is not set", g.Telegram.TokenEnv)
	}
	bot := telegram.NewBot(token)
	return &Runner{
		Global:    g,
		LLM:       llm.New(g.LLM.BaseURL, g.LLM.Model, apiKey),
		Messenger: &telegram.Messenger{Bot: bot, ChatID: g.Telegram.ChatID},
	}, bot, nil
}
