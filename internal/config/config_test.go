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
skills_dir: skills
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
		t.Errorf("skills_dir = %q, want %q (relative to config)", g.SkillsDir, want)
	}
	if !g.Sandbox {
		t.Error("sandbox must default to enabled")
	}
}

func TestLoadGlobalErrors(t *testing.T) {
	cases := map[string]string{
		"missing fields": `skills_dir: x`,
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

func TestLoadSkillErrors(t *testing.T) {
	g := &Global{}
	cases := map[string]string{
		"bad schedule":  `schedule: "every day"`,
		"empty script":  `scripts: [" "]`,
		"unknown ctx":   `context: [weather]`,
		"unknown field": `schedul: "0 8 * * *"`,
		"bad env":       `env: ["A=B"]`,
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
}

func equal(a, b Skill) bool {
	return a.Schedule == b.Schedule && a.Network == b.Network &&
		slices.Equal(a.Scripts, b.Scripts) && slices.Equal(a.Context, b.Context) && slices.Equal(a.Env, b.Env)
}
