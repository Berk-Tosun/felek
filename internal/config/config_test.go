package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const validGlobal = `
llm: {base_url: http://x/v1, model: m, api_key_env: KEY}
telegram: {token_env: TG, chat_id: -100}
defaults:
  context: [datetime]
  network: true
`

func TestLoadGlobal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	write(t, path, validGlobal)

	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "skills"); g.SkillsDir != want {
		t.Errorf("SkillsDir = %q, want %q (next to config)", g.SkillsDir, want)
	}
	if !g.Sandbox {
		t.Error("sandbox must default to enabled")
	}
}

func TestContextDefaultsToDatetime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	write(t, path, "llm: {base_url: http://x/v1, model: m, api_key_env: KEY}\n")
	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.Defaults.Context, []string{"datetime"}) {
		t.Errorf("default context = %q, want [datetime]", g.Defaults.Context)
	}
	write(t, path, "llm: {base_url: http://x/v1, model: m, api_key_env: KEY}\ndefaults: {context: []}\n")
	if g, err = Load(path); err != nil {
		t.Fatal(err)
	}
	if len(g.Defaults.Context) != 0 {
		t.Errorf("context: [] must opt out, got %q", g.Defaults.Context)
	}
}

func TestLoadGlobalErrors(t *testing.T) {
	cases := map[string]string{
		"missing fields":           `sandbox: true`,
		"webscraper without {url}": validGlobal + "\nwebscraper: {url: https://r.example/, api_key_env: K}\n",
		"half telegram":            strings.Replace(validGlobal, "chat_id: -100", "chat_id: 0", 1),
		"dropped field":            validGlobal + "\nskills_dir: x\n",
		"unknown field":            validGlobal + "\nsandbx: false\n",
		"bad defaults":             strings.Replace(validGlobal, "[datetime]", "[weather]", 1),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			write(t, path, content)
			if _, err := Load(path); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestLoadSkillMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	write(t, path, validGlobal)
	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("no skill config uses defaults", func(t *testing.T) {
		s, err := g.LoadSkill(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		want := Skill{
			Scripts: []string{},
			Context: []string{"datetime"},
			Network: true,
			Env:     []string{},
		}
		if !equal(s, want) {
			t.Errorf("got %+v, want %+v", s, want)
		}
	})

	t.Run("skill overrides field by field", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "felek", "config.yaml"), `
schedule: "0 8 * * *"
scripts: [python scraper.py]
context: []
network: false
env: [SCRAPER_KEY]
`)
		s, err := g.LoadSkill(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := Skill{
			Schedule: "0 8 * * *",
			Scripts:  []string{"python scraper.py"},
			Context:  []string{},
			Network:  false,
			Env:      []string{"SCRAPER_KEY"},
		}
		if !equal(s, want) {
			t.Errorf("got %+v, want %+v", s, want)
		}
	})

	t.Run("skill clears a default", func(t *testing.T) {
		g := *g
		g.Defaults.Schedule = "0 8 * * *"
		dir := t.TempDir()
		write(t, filepath.Join(dir, "felek", "config.yaml"), `schedule: ""`)
		s, err := g.LoadSkill(dir)
		if err != nil {
			t.Fatal(err)
		}
		if s.Schedule != "" {
			t.Errorf("schedule = %q, want cleared", s.Schedule)
		}
		if !slices.Equal(g.Defaults.Context, []string{"datetime"}) {
			t.Error("defaults were modified")
		}
	})
}

func TestOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	write(t, path, "llm: {base_url: http://x/v1, model: m, api_key_env: KEY}\n")
	g, err := Load(path)
	if err != nil {
		t.Fatalf("telegram must be optional: %v", err)
	}
	if _, err := g.LoadSkill(t.TempDir()); err == nil || !strings.Contains(err.Error(), "output: telegram") {
		t.Errorf("default output without telegram: got %v, want error", err)
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "felek", "config.yaml"), "output: console\n")
	if s, err := g.LoadSkill(dir); err != nil || s.Output != OutputConsole {
		t.Errorf("console: got %+v, %v", s, err)
	}
	g.Telegram = Telegram{TokenEnv: "TG", ChatID: -100}
	if s, err := g.LoadSkill(t.TempDir()); err != nil || s.Output != OutputTelegram {
		t.Errorf("default: got %+v, %v; want output telegram", s, err)
	}
}

func TestLoadSkillErrors(t *testing.T) {
	g := &Global{Telegram: Telegram{TokenEnv: "TG", ChatID: -100}, Webscraper: Webscraper{URL: "https://r.example/{url}"}}
	cases := map[string]string{
		"unknown output":  `output: email`,
		"no network":      "webscraper: true",
		"webscraper typo": "webscraper: {header: {A: b}}\nnetwork: true",
		"bad schedule":    `schedule: "every day"`,
		"empty script":    `scripts: [" "]`,
		"unknown ctx":     `context: [weather]`,
		"unknown field":   `schedul: "0 8 * * *"`,
		"bad env":         `env: ["A=B"]`,
		"unknown type":    `type: digest`,
		"filter no items": `type: filter`,
		"negative output": `max_output_kb: -1`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "felek", "config.yaml"), content)
			if _, err := g.LoadSkill(dir); err == nil {
				t.Error("expected error")
			}
		})
	}

	filter := t.TempDir()
	write(t, filepath.Join(filter, "felek", "config.yaml"), "type: filter\nscripts: [python scraper.py]")
	if s, err := g.LoadSkill(filter); err != nil || s.Type != TypeFilter || s.MaxOutput != DefaultMaxOutputKB {
		t.Errorf("filter skill: %+v, %v", s, err)
	}
	big := t.TempDir()
	write(t, filepath.Join(big, "felek", "config.yaml"), "max_output_kb: 512")
	if s, err := g.LoadSkill(big); err != nil || s.MaxOutput != 512 {
		t.Errorf("max_output_kb: %+v, %v", s, err)
	}

	dir := t.TempDir()
	write(t, filepath.Join(dir, "felek", "config.yaml"), "webscraper: true\nnetwork: true")
	if _, err := g.LoadSkill(dir); err != nil {
		t.Errorf("webscraper skill: %v", err)
	}
	long := t.TempDir()
	write(t, filepath.Join(long, "felek", "config.yaml"), "webscraper: {headers: {X-Return-Format: html}}\nnetwork: true")
	if s, err := g.LoadSkill(long); err != nil || !s.Webscraper.Enabled || s.Webscraper.Headers["X-Return-Format"] != "html" {
		t.Errorf("webscraper with headers: %+v, %v", s.Webscraper, err)
	}
	g.Webscraper = Webscraper{}
	if _, err := g.LoadSkill(dir); err == nil {
		t.Error("webscraper skill without a global webscraper: expected error")
	}
}

func equal(a, b Skill) bool {
	return a.Schedule == b.Schedule && a.Network == b.Network &&
		slices.Equal(a.Scripts, b.Scripts) && slices.Equal(a.Context, b.Context) && slices.Equal(a.Env, b.Env)
}
