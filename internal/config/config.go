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

// Global is ~/.config/felek/config.yaml.
type Global struct {
	SkillsDir string   `yaml:"skills_dir"`
	LLM       LLM      `yaml:"llm"`
	Telegram  Telegram `yaml:"telegram"`
	Sandbox   bool     `yaml:"sandbox"` // true unless explicitly opted out
	Defaults  Skill    `yaml:"defaults"`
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

// Skill is a skill's felek/config.yaml. Fields it sets override the global defaults; fields
// it omits keep them.
type Skill struct {
	Schedule string   `yaml:"schedule"`
	Scripts  []string `yaml:"scripts"`
	Context  []string `yaml:"context"`
	Network  bool     `yaml:"network"`
	Env      []string `yaml:"env"`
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
	g := Global{Sandbox: true}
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

// LoadSkill reads <skillDir>/felek/config.yaml, if present, over the global defaults.
func (g *Global) LoadSkill(skillDir string) (Skill, error) {
	s := g.Defaults // decoding replaces slices, it never appends to the defaults'
	path := filepath.Join(skillDir, "felek", "config.yaml")
	if err := decodeFile(path, &s); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Skill{}, err
	}
	if err := s.validate(); err != nil {
		return Skill{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s Skill) validate() error {
	var errs []error
	if s.Schedule != "" {
		if _, err := ParseSchedule(s.Schedule); err != nil {
			errs = append(errs, fmt.Errorf("schedule %q: %w", s.Schedule, err))
		}
	}
	for _, c := range s.Scripts {
		if strings.TrimSpace(c) == "" {
			errs = append(errs, errors.New("empty script"))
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
