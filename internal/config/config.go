// Package config loads felek's global config and per-skill settings.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/robfig/cron/v3"
	"go.yaml.in/yaml/v3"
)

// Contexts are the known context names.
var Contexts = []string{"datetime"}

// Outputs: where a skill's Output is delivered.
const (
	OutputTelegram = "telegram" // the skill's Channel; the default
	OutputConsole  = "console"  // stdout of `felek run` or `felek serve`; no Feedback
)

// Types: what a skill does with its scripts' output. Without one, SKILL.md controls the whole
// Output.
const (
	TypeFilter = "filter" // the last script lists Items, the model keeps or skips each one
)

// DefaultMaxOutputKB is how much stdout a script may write, unless scripts.max_output_kb is set.
const DefaultMaxOutputKB = 128

// DefaultTimeoutSeconds is how long each script may run, unless scripts.timeout_seconds is set.
const DefaultTimeoutSeconds = 120

// Global is ~/.config/felek/config.yaml.
type Global struct {
	SkillsDir string            `yaml:"-"` // <config dir>/skills: one symlink per added skill, managed by felek
	ServePID  string            `yaml:"-"` // <config dir>/serve.pid: the pid of felek serve, locked while it runs
	EnvFile   string            `yaml:"-"` // <config dir>/.env: secrets as NAME=value lines, read with the config
	LLM       LLM               `yaml:"llm"`
	Telegram  Telegram          `yaml:"telegram"` // optional; required by skills with output: telegram
	Sandbox   bool              `yaml:"sandbox"`  // true unless explicitly opted out
	Defaults  Skill             `yaml:"defaults"`
	env       map[string]string // EnvFile's variables
}

// LLM points at an OpenAI-compatible Chat Completions endpoint.
type LLM struct {
	BaseURL   string `yaml:"base_url"`
	Model     string `yaml:"model"`
	APIKeyEnv string `yaml:"api_key_env"`
}

// Telegram is the Messenger: a private forum group the bot administers.
type Telegram struct {
	TokenEnv string `yaml:"token_env"`
	ChatID   int64  `yaml:"chat_id"`
}

// Enabled reports whether a telegram section is configured.
func (t Telegram) Enabled() bool { return t != Telegram{} }

// Skill is a skill's felek/config.yaml. Fields it sets override the global defaults; fields
// it omits keep them.
type Skill struct {
	Schedule string   `yaml:"schedule"`
	Scripts  Scripts  `yaml:"scripts"`
	Type     string   `yaml:"type"`    // "" | filter
	Context  []string `yaml:"context"` // default [datetime]; `context: []` opts out
	Quiet    bool     `yaml:"quiet"`   // send nothing when there is nothing to report; failures are always sent
	Output   string   `yaml:"output"`  // telegram (default) | console
}

// Scripts is a skill's `scripts:`: the commands run before the LLM call and how they run. Fields
// it sets override the global defaults' one by one.
type Scripts struct {
	Run            []string `yaml:"run"`             // in order, `sh -c` in the skill dir
	MaxOutput      int      `yaml:"max_output_kb"`   // stdout per script, in KB; more fails the run
	TimeoutSeconds int      `yaml:"timeout_seconds"` // per script; longer fails the run
	Network        bool     `yaml:"network"`
	Env            []string `yaml:"env"`
}

// DefaultPath is ~/.config/felek/config.yaml (honouring XDG_CONFIG_HOME).
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "felek", "config.yaml"), nil
}

// Load reads and validates the global config.
func Load(path string) (*Global, error) {
	g := Global{Sandbox: true, Defaults: Skill{Context: []string{"datetime"}}}
	if err := decodeFile(path, &g); err != nil {
		return nil, err
	}
	if err := g.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	g.SkillsDir = filepath.Join(filepath.Dir(path), "skills")
	g.ServePID = filepath.Join(filepath.Dir(path), "serve.pid")
	g.EnvFile = filepath.Join(filepath.Dir(path), ".env")
	env, err := readEnvFile(g.EnvFile)
	if err != nil {
		return nil, err
	}
	g.env = env
	return &g, nil
}

// LookupEnv returns the named variable from the environment felek was started in, else from
// .env. .env is read with the config, so `felek serve` sees an edit on its next tick.
func (g *Global) LookupEnv(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	v, ok := g.env[name]
	return v, ok
}

// Env returns NAME=value for each named variable, failing on any that is unset.
func (g *Global) Env(names []string) ([]string, error) {
	var env, missing []string
	for _, n := range names {
		v, ok := g.LookupEnv(n)
		if !ok {
			missing = append(missing, n)
			continue
		}
		env = append(env, n+"="+v)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("env not set: %s (add it to %s)", strings.Join(missing, ", "), g.EnvFile)
	}
	return env, nil
}

// readEnvFile parses NAME=value lines. Blank lines and # comments are skipped; an `export `
// prefix and quotes around the value are allowed. A missing file holds no variables. Errors
// name the line, never its value.
func readEnvFile(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			return nil, fmt.Errorf("%s:%d: want NAME=value", path, i+1)
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		env[name] = value
	}
	return env, nil
}

func (g *Global) validate() error {
	var errs []error
	if g.LLM.BaseURL == "" || g.LLM.Model == "" || g.LLM.APIKeyEnv == "" {
		errs = append(errs, errors.New("llm: base_url, model and api_key_env are required"))
	}
	if g.Telegram.Enabled() && (g.Telegram.TokenEnv == "" || g.Telegram.ChatID == 0) {
		errs = append(errs, errors.New("telegram: token_env and chat_id are required"))
	}
	if err := g.Defaults.validate(); err != nil {
		errs = append(errs, fmt.Errorf("defaults: %w", err))
	}
	return errors.Join(errs...)
}

// LoadSkill reads <skillDir>/felek/config.yaml, if present, over the global defaults.
func (g *Global) LoadSkill(skillDir string) (Skill, error) {
	s := g.Defaults // decoding replaces slices, it never appends to the defaults'
	path := filepath.Join(skillDir, "felek", "config.yaml")
	if err := decodeFile(path, &s); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Skill{}, err
	}
	if s.Output == "" {
		s.Output = OutputTelegram
	}
	if s.Scripts.MaxOutput == 0 {
		s.Scripts.MaxOutput = DefaultMaxOutputKB
	}
	if s.Scripts.TimeoutSeconds == 0 {
		s.Scripts.TimeoutSeconds = DefaultTimeoutSeconds
	}
	err := s.validate()
	if s.Output == OutputTelegram && !g.Telegram.Enabled() {
		err = errors.Join(err, errors.New("output: telegram needs a telegram section in the global config (or set output: console)"))
	}
	if s.Type == TypeFilter && len(s.Scripts.Run) == 0 {
		err = errors.Join(err, errors.New("type: filter needs a script that lists the items"))
	}
	if err != nil {
		return Skill{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s Skill) validate() error {
	var errs []error
	if s.Type != "" && s.Type != TypeFilter {
		errs = append(errs, fmt.Errorf("unknown type %q (known: %s)", s.Type, TypeFilter))
	}
	if s.Schedule != "" {
		if _, err := ParseSchedule(s.Schedule); err != nil {
			errs = append(errs, fmt.Errorf("schedule %q: %w", s.Schedule, err))
		}
	}
	for _, c := range s.Scripts.Run {
		if strings.TrimSpace(c) == "" {
			errs = append(errs, errors.New("empty script"))
		}
	}
	if s.Scripts.MaxOutput < 0 {
		errs = append(errs, fmt.Errorf("scripts.max_output_kb %d: must be positive", s.Scripts.MaxOutput))
	}
	if s.Scripts.TimeoutSeconds < 0 {
		errs = append(errs, fmt.Errorf("scripts.timeout_seconds %d: must be positive", s.Scripts.TimeoutSeconds))
	}
	for _, c := range s.Context {
		if !slices.Contains(Contexts, c) {
			errs = append(errs, fmt.Errorf("unknown context %q (known: %s)", c, strings.Join(Contexts, ", ")))
		}
	}
	for _, e := range s.Scripts.Env {
		if e == "" || strings.ContainsAny(e, "= ") {
			errs = append(errs, fmt.Errorf("invalid env var name %q", e))
		}
	}
	if s.Output != "" && s.Output != OutputTelegram && s.Output != OutputConsole {
		errs = append(errs, fmt.Errorf("unknown output %q (known: %s, %s)", s.Output, OutputTelegram, OutputConsole))
	}
	return errors.Join(errs...)
}

// ParseSchedule parses a standard 5-field cron expression (or @daily etc.), in local time.
func ParseSchedule(expr string) (cron.Schedule, error) {
	return cron.ParseStandard(expr)
}

// decodeFile strictly decodes YAML, so typos surface as config errors.
func decodeFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
