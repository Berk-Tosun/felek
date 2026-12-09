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
  scripts: {network: true}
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
		"missing fields": `sandbox: true`,
		"half telegram":  strings.Replace(validGlobal, "chat_id: -100", "chat_id: 0", 1),
		"dropped field":  validGlobal + "\nskills_dir: x\n",
		"unknown field":  validGlobal + "\nsandbx: false\n",
		"bad defaults":   strings.Replace(validGlobal, "[datetime]", "[weather]", 1),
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
			Scripts: Scripts{Run: []string{}, Network: true, Env: []string{}},
			Context: []string{"datetime"},
		}
		if !equal(s, want) {
			t.Errorf("got %+v, want %+v", s, want)
		}
	})

	t.Run("skill overrides field by field", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "felek", "config.yaml"), `
schedule: "0 8 * * *"
scripts:
  run: [python scraper.py]
  network: false
  env: [SCRAPER_KEY]
context: []
`)
		s, err := g.LoadSkill(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := Skill{
			Schedule: "0 8 * * *",
			Scripts:  Scripts{Run: []string{"python scraper.py"}, Network: false, Env: []string{"SCRAPER_KEY"}},
			Context:  []string{},
		}
		if !equal(s, want) {
			t.Errorf("got %+v, want %+v", s, want)
		}
	})

	t.Run("skill scripts keep unset defaults", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "felek", "config.yaml"), "scripts: {run: [python scraper.py]}")
		s, err := g.LoadSkill(dir)
		if err != nil || !s.Scripts.Network {
			t.Errorf("got %+v, %v; want network from defaults", s.Scripts, err)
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
	g := &Global{Telegram: Telegram{TokenEnv: "TG", ChatID: -100}}
	cases := map[string]string{
		"unknown output":   `output: email`,
		"bad schedule":     `schedule: "every day"`,
		"empty script":     `scripts: {run: [" "]}`,
		"old scripts list": `scripts: [python scraper.py]`,
		"flat network":     `network: true`,
		"unknown ctx":      `context: [weather]`,
		"unknown field":    `schedul: "0 8 * * *"`,
		"bad env":          `scripts: {env: ["A=B"]}`,
		"unknown type":     `type: digest`,
		"filter no items":  `type: filter`,
		"negative output":  `scripts: {max_output_kb: -1}`,
		"negative timeout": `scripts: {timeout_seconds: -1}`,
		"bad timeout":      `scripts: {timeout_seconds: 2m}`,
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
	write(t, filepath.Join(filter, "felek", "config.yaml"), "type: filter\nscripts: {run: [python scraper.py]}")
	if s, err := g.LoadSkill(filter); err != nil || s.Type != TypeFilter || s.Scripts.MaxOutput != DefaultMaxOutputKB || s.Scripts.TimeoutSeconds != DefaultTimeoutSeconds {
		t.Errorf("filter skill: %+v, %v", s, err)
	}
	big := t.TempDir()
	write(t, filepath.Join(big, "felek", "config.yaml"), "scripts: {max_output_kb: 512}")
	if s, err := g.LoadSkill(big); err != nil || s.Scripts.MaxOutput != 512 {
		t.Errorf("max_output_kb: %+v, %v", s, err)
	}
	slow := t.TempDir()
	write(t, filepath.Join(slow, "felek", "config.yaml"), "scripts: {timeout_seconds: 300}")
	if s, err := g.LoadSkill(slow); err != nil || s.Scripts.TimeoutSeconds != 300 {
		t.Errorf("timeout_seconds: %+v, %v", s, err)
	}
}

func equal(a, b Skill) bool {
	return a.Schedule == b.Schedule && a.Scripts.Network == b.Scripts.Network &&
		slices.Equal(a.Scripts.Run, b.Scripts.Run) && slices.Equal(a.Context, b.Context) && slices.Equal(a.Scripts.Env, b.Scripts.Env)
}

func TestEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	write(t, path, validGlobal)
	write(t, filepath.Join(dir, ".env"), `# secrets
FELEK_PLAIN=a=b:c
export FELEK_EXPORTED = 2
FELEK_QUOTED="with spaces"

FELEK_SHELL=from file
`)
	t.Setenv("FELEK_SHELL", "from shell") // the environment felek runs in wins

	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	env, err := g.Env([]string{"FELEK_PLAIN", "FELEK_EXPORTED", "FELEK_QUOTED", "FELEK_SHELL"})
	want := []string{"FELEK_PLAIN=a=b:c", "FELEK_EXPORTED=2", "FELEK_QUOTED=with spaces", "FELEK_SHELL=from shell"}
	if err != nil || !slices.Equal(env, want) {
		t.Errorf("Env = %q, %v; want %q", env, err, want)
	}
	if _, err := g.Env([]string{"FELEK_UNSET_XYZ"}); err == nil || !strings.Contains(err.Error(), "env not set: FELEK_UNSET_XYZ (add it to "+filepath.Join(dir, ".env")) {
		t.Errorf("unset: err = %v", err)
	}

	write(t, filepath.Join(dir, ".env"), "OK=1\nsk-secret-value\n")
	_, err = Load(path)
	if err == nil || !strings.Contains(err.Error(), ".env:2: want NAME=value") || strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("bad line: err = %v", err)
	}
}

func TestNoEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	write(t, path, validGlobal)
	t.Setenv("FELEK_A", "1")
	g, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if env, err := g.Env([]string{"FELEK_A"}); err != nil || env[0] != "FELEK_A=1" {
		t.Errorf("Env = %q, %v", env, err)
	}
}
