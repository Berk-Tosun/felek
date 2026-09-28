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

// Known tool and context names.
var (
	Tools    = []string{"read_file", "exec"}
	Contexts = []string{"datetime"}
)

// Built-in defaults, used when neither the global defaults nor the skill set a value.
const (
	DefaultMaxCalls  = 10
	DefaultMaxTokens = 100_000
)

// Global is ~/.config/felek/config.yaml.
type Global struct {
	SkillsDir string   `yaml:"skills_dir"`
	LLM       LLM      `yaml:"llm"`
	Telegram  Telegram `yaml:"telegram"`
	Sandbox   *bool    `yaml:"sandbox"` // nil means true
	Defaults  Settings `yaml:"defaults"`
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

// Budget bounds a Run. Zero means unset.
type Budget struct {
	MaxCalls  int `yaml:"max_calls"`
	MaxTokens int `yaml:"max_tokens"`
}

// Settings is what a skill's felek/config.yaml may set, and what global defaults may preset.
type Settings struct {
	Schedule string   `yaml:"schedule"`
	Budget   Budget   `yaml:"budget"`
	Tools    []string `yaml:"tools"`
	Context  []string `yaml:"context"`
	Network  *bool    `yaml:"network"`
	Env      []string `yaml:"env"`
}

// Skill is a skill's effective settings: its own config over global defaults over built-ins.
type Skill struct {
	Schedule string
	Budget   Budget
	Tools    []string
	Context  []string
	Network  bool
	Env      []string
}

// SandboxEnabled reports whether runs are sandboxed; true unless explicitly opted out.
func (g *Global) SandboxEnabled() bool { return g.Sandbox == nil || *g.Sandbox }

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
	var g Global
	if err := decodeFile(path, &g); err != nil {
		return nil, err
	}
	if err := g.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	g.SkillsDir = expandHome(g.SkillsDir)
	if !filepath.IsAbs(g.SkillsDir) {
		g.SkillsDir = filepath.Join(filepath.Dir(path), g.SkillsDir)
	}
	return &g, nil
}

func (g *Global) validate() error {
	var errs []error
	if g.SkillsDir == "" {
		errs = append(errs, errors.New("skills_dir is required"))
	}
	if g.LLM.BaseURL == "" || g.LLM.Model == "" || g.LLM.APIKeyEnv == "" {
		errs = append(errs, errors.New("llm: base_url, model and api_key_env are required"))
	}
	if g.Telegram.TokenEnv == "" || g.Telegram.ChatID == 0 {
		errs = append(errs, errors.New("telegram: token_env and chat_id are required"))
	}
	if err := g.Defaults.validate(); err != nil {
		errs = append(errs, fmt.Errorf("defaults: %w", err))
	}
	return errors.Join(errs...)
}

// LoadSkill reads <skillDir>/felek/config.yaml, if present, and merges it over the global defaults.
func (g *Global) LoadSkill(skillDir string) (Skill, error) {
	var s Settings
	path := filepath.Join(skillDir, "felek", "config.yaml")
	if err := decodeFile(path, &s); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Skill{}, err
	}
	if err := s.validate(); err != nil {
		return Skill{}, fmt.Errorf("%s: %w", path, err)
	}
	return merge(g.Defaults, s), nil
}

func merge(d, s Settings) Skill {
	return Skill{
		Schedule: pick(s.Schedule, d.Schedule, ""),
		Budget: Budget{
			MaxCalls:  pick(s.Budget.MaxCalls, d.Budget.MaxCalls, DefaultMaxCalls),
			MaxTokens: pick(s.Budget.MaxTokens, d.Budget.MaxTokens, DefaultMaxTokens),
		},
		Tools:   pickSlice(s.Tools, d.Tools),
		Context: pickSlice(s.Context, d.Context),
		Network: *pickPtr(s.Network, d.Network, new(false)),
		Env:     pickSlice(s.Env, d.Env),
	}
}

func (s Settings) validate() error {
	var errs []error
	if s.Schedule != "" {
		if _, err := ParseSchedule(s.Schedule); err != nil {
			errs = append(errs, fmt.Errorf("schedule %q: %w", s.Schedule, err))
		}
	}
	if s.Budget.MaxCalls < 0 || s.Budget.MaxTokens < 0 {
		errs = append(errs, errors.New("budget values must be positive"))
	}
	for _, t := range s.Tools {
		if !slices.Contains(Tools, t) {
			errs = append(errs, fmt.Errorf("unknown tool %q (known: %s)", t, strings.Join(Tools, ", ")))
		}
	}
	for _, c := range s.Context {
		if !slices.Contains(Contexts, c) {
			errs = append(errs, fmt.Errorf("unknown context %q (known: %s)", c, strings.Join(Contexts, ", ")))
		}
	}
	for _, e := range s.Env {
		if e == "" || strings.ContainsAny(e, "= ") {
			errs = append(errs, fmt.Errorf("invalid env var name %q", e))
		}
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

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func pick[T comparable](vals ...T) T {
	var zero T
	for _, v := range vals {
		if v != zero {
			return v
		}
	}
	return zero
}

func pickPtr[T any](vals ...*T) *T {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// pickSlice returns the first non-nil slice, so an explicit `tools: []` overrides defaults.
func pickSlice(vals ...[]string) []string {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return []string{}
}
