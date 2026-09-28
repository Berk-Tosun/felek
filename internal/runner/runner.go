// Package runner is the Run pipeline shared by `felek run` and `felek serve`: create the run
// folder, run the agent, record everything, and deliver exactly one message.
package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Berk-Tosun/felek/internal/agent"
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

const deliveryTimeout = 2 * time.Minute

// Messenger carries an Output to the skill's Channel.
type Messenger interface {
	Deliver(ctx context.Context, s skill.Skill, text string) ([]int64, error)
}

// Runner runs skills.
type Runner struct {
	Global    *config.Global
	LLM       agent.Chatter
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
		Sandbox: r.Global.SandboxEnabled(),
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

	text, usage, runErr := "", agent.Usage{}, envErr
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

func (r *Runner) execute(ctx context.Context, s skill.Skill, cfg config.Skill, env []string, now time.Time, redact func(string) string, log io.Writer) (string, agent.Usage, error) {
	instructions, err := s.Instructions()
	if err != nil {
		return "", agent.Usage{}, err
	}
	var tools []agent.Tool
	for _, name := range cfg.Tools {
		switch name {
		case "read_file":
			tools = append(tools, agent.ReadFile(s.Dir))
		case "exec":
			if r.Global.SandboxEnabled() {
				if err := sandbox.Available(); err != nil {
					return "", agent.Usage{}, err
				}
			}
			tools = append(tools, agent.Exec(sandbox.Spec{
				Dir:     s.Dir,
				Enabled: r.Global.SandboxEnabled(),
				Network: cfg.Network,
				Env:     env,
			}))
		}
	}
	// Tool results reach the model with secrets already redacted.
	for i := range tools {
		call := tools[i].Call
		tools[i].Call = func(ctx context.Context, args json.RawMessage) string { return redact(call(ctx, args)) }
	}
	budget := agent.Budget{MaxCalls: cfg.Budget.MaxCalls, MaxTokens: cfg.Budget.MaxTokens}
	return agent.Run(ctx, r.LLM, Prompt(instructions, cfg.Context, now), tools, budget, log)
}

// Prompt is the system prompt: SKILL.md, the declared Context, and the fixed final line.
func Prompt(instructions string, contexts []string, now time.Time) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(instructions))
	b.WriteString("\n\n---\n")
	for _, c := range contexts {
		switch c {
		case "datetime":
			fmt.Fprintf(&b, "Current date and time: %s\n", now.Format("Monday, 2 January 2006, 15:04 MST (UTC-07:00)"))
		}
	}
	b.WriteString(FinalLine + "\n")
	return b.String()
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

// redactWriter redacts each write; the agent writes whole sections at once.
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
