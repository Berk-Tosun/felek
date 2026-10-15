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
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/filter"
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

// QuietLine follows FinalLine for a quiet skill without a type.
const QuietLine = "If there is nothing worth telling the user, reply with an empty message: then nothing is sent."

// UserMessage is the only user turn of a Run.
const UserMessage = "Run."

// ScriptTimeout is how long each script may run.
const ScriptTimeout = 2 * time.Minute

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

// Console prints Outputs; there is no Channel, so no Feedback comes back.
type Console struct {
	W io.Writer
}

// Deliver writes text to the console.
func (c Console) Deliver(_ context.Context, _ skill.Skill, text string) ([]int64, error) {
	_, err := fmt.Fprintln(c.W, text)
	return nil, err
}

// Runner runs skills.
type Runner struct {
	Global     *config.Global
	LLM        Chatter
	Messengers map[string]Messenger // by output name; a skill's config picks one
	Now        func() time.Time     // defaults to time.Now
	Log        *slog.Logger         // progress between steps; nil logs nothing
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
	log := r.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	log = log.With("skill", s.Name)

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
	log = log.With("run", run.Name())
	log.Info("run started", "trigger", trigger, "dir", run.Dir)

	env, envErr := sandbox.HostEnv(cfg.Env)
	redact := redactor(env)
	if envErr == nil && cfg.Webscraper.Enabled {
		var ws []string
		var key string
		ws, key, envErr = WebscraperEnv(r.Global.Webscraper, cfg.Webscraper.Headers)
		redact = redactor(append(env, key))
		env = append(env, ws...)
	}

	logFile, err := os.Create(run.LogPath())
	if err != nil {
		return run, rec, err
	}
	defer logFile.Close()
	runLog := &redactWriter{w: logFile, redact: redact}

	text, silent, usage, runErr := "", false, llm.Usage{}, envErr
	if envErr == nil {
		text, silent, usage, runErr = r.execute(ctx, s, run, cfg, env, started, redact, runLog, log)
	}
	rec.Usage = skill.Usage(usage)

	if runErr != nil {
		reason := runErr.Error()
		if ctx.Err() != nil {
			reason = "interrupted (felek stopped)"
		}
		reason = redact(reason)
		fmt.Fprintf(runLog, "\n=== failed ===\n%s\n", reason)
		rec.Status, rec.Error = skill.StatusFailed, reason
		text, silent = fmt.Sprintf("❌ %s failed: %s", s.Name, reason), false
	} else {
		rec.Status = skill.StatusOK
	}
	text = redact(text)
	if err := run.WriteOutput(text); err != nil {
		fmt.Fprintf(runLog, "\nwriting output.md: %v\n", err)
	}

	if silent {
		rec.Silent = true
		log.Info("nothing to report; quiet, so nothing sent")
	} else {
		log.Info("delivering", "output", cfg.Output)
		// Deliver even when ctx is cancelled, so a stopped run still reports it failed.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deliveryTimeout)
		defer cancel()
		ids, derr := r.Messengers[cfg.Output].Deliver(dctx, s, text)
		rec.Messages = ids
		if derr != nil {
			rec.DeliveryError = redact(derr.Error())
		}
	}
	rec.Finished = now().Truncate(time.Second)
	attrs := []any{"status", rec.Status, "tokens", rec.Usage.TotalTokens, "took", now().Sub(started).Round(time.Millisecond)}
	if rec.Silent {
		attrs = append(attrs, "silent", true)
	}
	if rec.Error != "" {
		attrs = append(attrs, "err", rec.Error)
	}
	if rec.DeliveryError != "" {
		attrs = append(attrs, "delivery_error", rec.DeliveryError)
	}
	log.Info("run finished", attrs...)
	return run, rec, run.SetRecord(rec)
}

// execute runs the scripts and the LLM call and returns the Output. silent means a quiet
// skill had nothing to report: the Output is still recorded, but not sent.
func (r *Runner) execute(ctx context.Context, s skill.Skill, run skill.Run, cfg config.Skill, env []string, now time.Time, redact func(string) string, runLog io.Writer, log *slog.Logger) (text string, silent bool, usage llm.Usage, err error) {
	instructions, err := s.Instructions()
	if err != nil {
		return "", false, usage, err
	}
	scripts, err := r.runScripts(ctx, s, cfg, env, redact, runLog, log)
	if err != nil {
		return "", false, usage, err
	}
	if cfg.Type == config.TypeFilter {
		text, kept, usage, err := r.filter(ctx, run, instructions, cfg, now, scripts, redact, runLog, log)
		return text, cfg.Quiet && kept == 0, usage, err
	}

	system := Prompt(instructions, cfg.Context, now, scripts)
	if cfg.Quiet {
		system += QuietLine + "\n"
	}
	reply, usage, err := r.chat(ctx, system, runLog, log)
	if err != nil {
		return "", false, usage, err
	}
	out := strings.TrimSpace(reply)
	if out == "" && !cfg.Quiet {
		return "", false, usage, errors.New("the model returned an empty message")
	}
	return out, out == "", usage, nil
}

// filter runs a filter skill: the last script's stdout lists the Items, the model judges each
// one, the Verdicts go to items.yaml and felek renders the Output. kept counts kept Items.
func (r *Runner) filter(ctx context.Context, run skill.Run, instructions string, cfg config.Skill, now time.Time, scripts []Script, redact func(string) string, runLog io.Writer, log *slog.Logger) (text string, kept int, usage llm.Usage, err error) {
	last := scripts[len(scripts)-1] // config validation guarantees a script
	items, err := filter.Parse(last.Stdout)
	if err != nil {
		return "", 0, usage, fmt.Errorf("script %q: %w", last.Command, err)
	}
	log.Info("items listed", "count", len(items))
	var verdicts []filter.Verdict
	if len(items) > 0 {
		var reply string
		reply, usage, err = r.chat(ctx, FilterPrompt(instructions, cfg.Context, now, scripts[:len(scripts)-1], items), runLog, log)
		if err != nil {
			return "", 0, usage, err
		}
		if verdicts, err = filter.ParseVerdicts(reply, len(items)); err != nil {
			return "", 0, usage, err
		}
	}
	records := make([]skill.Item, len(items))
	for i, it := range items {
		v := verdicts[i]
		records[i] = skill.Item{N: v.N, Title: it.Title, URL: it.URL, Keep: v.Keep, Reason: redact(v.Reason)}
		if v.Keep {
			kept++
		}
	}
	if err := run.SetItems(records); err != nil {
		return "", 0, usage, err
	}
	log.Info("items judged", "kept", kept, "skipped", len(items)-kept)
	return filter.Render(items, verdicts), kept, usage, nil
}

// chat makes the Run's one LLM call, logging the prompt and the reply to run.log.
func (r *Runner) chat(ctx context.Context, system string, runLog io.Writer, log *slog.Logger) (string, llm.Usage, error) {
	section(runLog, "system", system)
	section(runLog, "user", UserMessage)
	log.Info("calling llm", "model", r.Global.LLM.Model, "prompt_bytes", len(system))
	start := time.Now()
	reply, usage, err := r.LLM.Chat(ctx, []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: UserMessage}})
	if err != nil {
		return "", usage, err
	}
	log.Info("llm replied", "tokens", usage.TotalTokens, "took", time.Since(start).Round(time.Millisecond))
	section(runLog, fmt.Sprintf("assistant · %d tokens", usage.TotalTokens), reply)
	return reply, usage, nil
}

// runScripts runs the skill's scripts in order and returns their stdout, redacted. Any script
// that fails, times out or writes too much fails the run before the LLM is called.
func (r *Runner) runScripts(ctx context.Context, s skill.Skill, cfg config.Skill, env []string, redact func(string) string, runLog io.Writer, log *slog.Logger) ([]Script, error) {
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
	for i, c := range cfg.Scripts {
		log.Info("running script", "n", fmt.Sprintf("%d/%d", i+1, len(cfg.Scripts)), "command", c)
		start := time.Now()
		res, err := sandbox.Run(ctx, spec, c, ScriptTimeout, cfg.MaxOutput<<10)
		if err != nil {
			return nil, fmt.Errorf("script %q: %w", c, err)
		}
		log.Info("script done", "command", c, "exit", res.ExitCode, "stdout_bytes", len(res.Stdout), "took", time.Since(start).Round(time.Millisecond))
		stdout, stderr := redact(res.Stdout), redact(res.Stderr)
		section(runLog, fmt.Sprintf("script %s · exit %d", c, res.ExitCode), stdout)
		if stderr != "" {
			section(runLog, "stderr", stderr)
		}
		switch {
		case res.TimedOut:
			return nil, fmt.Errorf("script %q timed out after %s", c, ScriptTimeout)
		case res.ExitCode != 0:
			return nil, fmt.Errorf("script %q exited %d%s", c, res.ExitCode, lastLine(stderr))
		case res.Truncated:
			return nil, fmt.Errorf("script %q wrote more than %d KB (max_output_kb)", c, cfg.MaxOutput)
		}
		scripts = append(scripts, Script{Command: c, Stdout: stdout})
	}
	return scripts, nil
}

// WebscraperEnv is what scripts get for the webscraper: FELEK_WEBSCRAPER_URL, the url template
// with {url} left in, and FELEK_WEBSCRAPER_HEADERS, one "Name: value" per line, sorted: the
// global headers with the skill's on top, empty values dropped. {api_key} is filled in from
// api_key_env, which is returned as NAME=value for redaction.
func WebscraperEnv(w config.Webscraper, skillHeaders map[string]string) (env []string, key string, err error) {
	value := ""
	if w.APIKeyEnv != "" {
		v, ok := os.LookupEnv(w.APIKeyEnv)
		if !ok {
			return nil, "", fmt.Errorf("webscraper: env %s is not set", w.APIKeyEnv)
		}
		value, key = v, w.APIKeyEnv+"="+v
	}
	fill := strings.NewReplacer("{api_key}", value).Replace
	merged := maps.Clone(w.Headers)
	if merged == nil {
		merged = map[string]string{}
	}
	maps.Copy(merged, skillHeaders)
	var headers []string
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		if merged[name] != "" {
			headers = append(headers, name+": "+fill(merged[name]))
		}
	}
	return []string{
		"FELEK_WEBSCRAPER_URL=" + fill(w.URL),
		"FELEK_WEBSCRAPER_HEADERS=" + strings.Join(headers, "\n"),
	}, key, nil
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
	return prompt(instructions, contexts, now, scripts, FinalLine+"\n")
}

// FilterPrompt is a filter skill's system prompt: SKILL.md, the declared Context, the output
// of every script but the last, the Items it listed and the instruction to judge each one.
func FilterPrompt(instructions string, contexts []string, now time.Time, scripts []Script, items []filter.Item) string {
	return prompt(instructions, contexts, now, scripts, filter.Prompt(items)+filter.Instruction+"\n")
}

func prompt(instructions string, contexts []string, now time.Time, scripts []Script, tail string) string {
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
	b.WriteString(tail)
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

// New builds a Runner from the global config, reading secrets from the environment. Console
// Outputs go to console; progress goes to log. The bot is nil when no telegram section is
// configured.
func New(g *config.Global, console io.Writer, log *slog.Logger) (*Runner, *telegram.Bot, error) {
	apiKey, ok := os.LookupEnv(g.LLM.APIKeyEnv)
	if !ok {
		return nil, nil, fmt.Errorf("llm: env %s is not set", g.LLM.APIKeyEnv)
	}
	r := &Runner{
		Global:     g,
		LLM:        llm.New(g.LLM.BaseURL, g.LLM.Model, apiKey),
		Messengers: map[string]Messenger{config.OutputConsole: Console{W: console}},
		Log:        log,
	}
	if !g.Telegram.Enabled() {
		return r, nil, nil
	}
	token := os.Getenv(g.Telegram.TokenEnv)
	if token == "" {
		return nil, nil, fmt.Errorf("telegram: env %s is not set", g.Telegram.TokenEnv)
	}
	bot := telegram.NewBot(token)
	r.Messengers[config.OutputTelegram] = &telegram.Messenger{Bot: bot, ChatID: g.Telegram.ChatID}
	return r, bot, nil
}
