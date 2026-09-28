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
  budget: {max_tokens: 5000}
  tools: [read_file]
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
	if !g.SandboxEnabled() {
		t.Error("sandbox must default to enabled")
	}
}

func TestLoadGlobalErrors(t *testing.T) {
	cases := map[string]string{
		"missing fields": `skills_dir: x`,
		"unknown field":  validGlobal + "\nsandbx: false\n",
		"bad defaults":   strings.Replace(validGlobal, "[read_file]", "[write_file]", 1),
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
			Budget:  Budget{MaxCalls: DefaultMaxCalls, MaxTokens: 5000},
			Tools:   []string{"read_file"},
			Context: []string{},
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
budget: { max_calls: 5 }
tools: [exec]
context: [datetime]
network: false
env: [SCRAPER_KEY]
`)
		s, err := g.LoadSkill(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := Skill{
			Schedule: "0 8 * * *",
			Budget:   Budget{MaxCalls: 5, MaxTokens: 5000},
			Tools:    []string{"exec"},
			Context:  []string{"datetime"},
			Network:  false,
			Env:      []string{"SCRAPER_KEY"},
		}
		if !equal(s, want) {
			t.Errorf("got %+v, want %+v", s, want)
		}
	})

	t.Run("empty list clears default", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "felek", "config.yaml"), "tools: []\n")
		s, err := g.LoadSkill(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Tools) != 0 {
			t.Errorf("tools = %v, want none", s.Tools)
		}
	})
}

func TestLoadSkillErrors(t *testing.T) {
	g := &Global{}
	cases := map[string]string{
		"bad schedule":  `schedule: "every day"`,
		"unknown tool":  `tools: [browser]`,
		"unknown ctx":   `context: [weather]`,
		"unknown field": `schedul: "0 8 * * *"`,
		"bad env":       `env: ["A=B"]`,
		"negative":      `budget: {max_calls: -1}`,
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
	return a.Schedule == b.Schedule && a.Budget == b.Budget && a.Network == b.Network &&
		slices.Equal(a.Tools, b.Tools) && slices.Equal(a.Context, b.Context) && slices.Equal(a.Env, b.Env)
}
