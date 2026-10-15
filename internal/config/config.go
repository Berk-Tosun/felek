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

// DefaultMaxOutputKB is how much stdout a script may write, unless a skill sets max_output_kb.
const DefaultMaxOutputKB = 128

// Global is ~/.config/felek/config.yaml.
type Global struct {
	SkillsDir  string     `yaml:"-"` // <config dir>/skills: one symlink per added skill, managed by felek
	LLM        LLM        `yaml:"llm"`
	Telegram   Telegram   `yaml:"telegram"`   // optional; required by skills with output: telegram
	Webscraper Webscraper `yaml:"webscraper"` // optional; required by skills with webscraper: true
	Sandbox    bool       `yaml:"sandbox"`    // true unless explicitly opted out
	Defaults   Skill      `yaml:"defaults"`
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

// Webscraper is a fetch service that scripts call instead of fetching pages directly, e.g.
// Jina Reader: url "https://r.jina.ai/{url}". {url} is left for the script to fill in with the
// page's URL; {api_key} in url or headers is filled in by felek.
type Webscraper struct {
	URL       string            `yaml:"url"`
	APIKeyEnv string            `yaml:"api_key_env"`
	Headers   map[string]string `yaml:"headers"`
}

// Enabled reports whether a webscraper section is configured.
func (w Webscraper) Enabled() bool { return w.URL != "" || w.APIKeyEnv != "" || len(w.Headers) > 0 }

// Enabled reports whether a telegram section is configured.
func (t Telegram) Enabled() bool { return t != Telegram{} }

// Skill is a skill's felek/config.yaml. Fields it sets override the global defaults; fields
// it omits keep them.
type Skill struct {
	Schedule   string          `yaml:"schedule"`
	Scripts    []string        `yaml:"scripts"`
	Type       string          `yaml:"type"`          // "" | filter
	MaxOutput  int             `yaml:"max_output_kb"` // stdout per script, in KB; more fails the run
	Context    []string        `yaml:"context"`       // default [datetime]; `context: []` opts out
	Network    bool            `yaml:"network"`
	Env        []string        `yaml:"env"`
	Webscraper SkillWebscraper `yaml:"webscraper"` // scripts get the global webscraper as FELEK_WEBSCRAPER_*
	Quiet      bool            `yaml:"quiet"`      // send nothing when there is nothing to report; failures are always sent
	Output     string          `yaml:"output"`     // telegram (default) | console
}

// SkillWebscraper is a skill's `webscraper:`, either `true` or a mapping whose headers are added
// to the global ones (an empty value drops a global header), e.g. a skill that parses HTML asks
// for HTML: `webscraper: {headers: {X-Return-Format: html}}`.
type SkillWebscraper struct {
	Enabled bool
	Headers map[string]string
}

// UnmarshalYAML accepts a bool or a mapping with only `headers`.
func (w *SkillWebscraper) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*w = SkillWebscraper{}
		return n.Decode(&w.Enabled)
	}
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		if k := n.Content[i].Value; k != "headers" {
			return fmt.Errorf("line %d: webscraper: unknown field %q (known: headers)", n.Content[i].Line, k)
		}
	}
	var m struct {
		Headers map[string]string `yaml:"headers"`
	}
	if err := n.Decode(&m); err != nil {
		return err
	}
	*w = SkillWebscraper{Enabled: true, Headers: m.Headers}
	return nil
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
	return &g, nil
}

func (g *Global) validate() error {
	var errs []error
	if g.LLM.BaseURL == "" || g.LLM.Model == "" || g.LLM.APIKeyEnv == "" {
		errs = append(errs, errors.New("llm: base_url, model and api_key_env are required"))
	}
	if g.Telegram.Enabled() && (g.Telegram.TokenEnv == "" || g.Telegram.ChatID == 0) {
		errs = append(errs, errors.New("telegram: token_env and chat_id are required"))
	}
	if g.Webscraper.Enabled() && !strings.Contains(g.Webscraper.URL, "{url}") {
		errs = append(errs, errors.New("webscraper: url is required and must contain {url}"))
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
	if s.MaxOutput == 0 {
		s.MaxOutput = DefaultMaxOutputKB
	}
	err := s.validate()
	if s.Output == OutputTelegram && !g.Telegram.Enabled() {
		err = errors.Join(err, errors.New("output: telegram needs a telegram section in the global config (or set output: console)"))
	}
	if s.Webscraper.Enabled && !g.Webscraper.Enabled() {
		err = errors.Join(err, errors.New("webscraper: true needs a webscraper section in the global config"))
	}
	if s.Type == TypeFilter && len(s.Scripts) == 0 {
		err = errors.Join(err, errors.New("type: filter needs a script that lists the items"))
	}
	if s.Webscraper.Enabled && !s.Network {
		err = errors.Join(err, errors.New("webscraper: true needs network: true"))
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
	for _, c := range s.Scripts {
		if strings.TrimSpace(c) == "" {
			errs = append(errs, errors.New("empty script"))
		}
	}
	if s.MaxOutput < 0 {
		errs = append(errs, fmt.Errorf("max_output_kb %d: must be positive", s.MaxOutput))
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
