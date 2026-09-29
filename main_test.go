package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Berk-Tosun/felek/internal/skill"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, sandbox string) string {
	t.Helper()
	root := t.TempDir()
	cfg := filepath.Join(root, "config.yaml")
	writeFile(t, cfg, `
skills_dir: skills
llm: {base_url: http://x/v1, model: m, api_key_env: K}
telegram: {token_env: T, chat_id: -100}
`+sandbox)
	skills := filepath.Join(root, "skills")

	writeFile(t, filepath.Join(skills, "concerts", "SKILL.md"), "x")
	writeFile(t, filepath.Join(skills, "concerts", "felek", "config.yaml"), "schedule: \"0 8 * * *\"\nscripts: [python scraper.py]\n")
	s := skill.Skill{Name: "concerts", Dir: filepath.Join(skills, "concerts")}
	run, _ := s.NewRun(time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local))
	run.SetRecord(skill.Record{Status: skill.StatusFailed})

	writeFile(t, filepath.Join(skills, "broken", "SKILL.md"), "x")
	writeFile(t, filepath.Join(skills, "broken", "felek", "config.yaml"), "context: [weather]\n")

	writeFile(t, filepath.Join(skills, "manual", "SKILL.md"), "x")
	m := skill.Skill{Name: "manual", Dir: filepath.Join(skills, "manual")}
	crashed, _ := m.NewRun(time.Date(2026, 9, 27, 9, 0, 0, 0, time.Local))
	crashed.SetRecord(skill.Record{Status: skill.StatusRunning})
	return cfg
}

func TestLs(t *testing.T) {
	cfg := fixture(t, "sandbox: false")
	var out strings.Builder
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.Local)
	if err := cmdLs(cfg, &out, now); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "WARNING: sandbox disabled") {
		t.Fatalf("unexpected output:\n%s", got)
	}
	checks := map[int][]string{
		2: {"broken", "CONFIG ERROR", `unknown context "weather"`},
		3: {"concerts", "0 8 * * *", "2026-09-29 08:00", "20260927-0800", "failed", "UNSANDBOXED scripts"},
		4: {"manual", "20260927-0900", "interrupted", "manual only"},
	}
	for i, wants := range checks {
		for _, w := range wants {
			if !strings.Contains(lines[i], w) {
				t.Errorf("line %d lacks %q: %s", i, w, lines[i])
			}
		}
	}
}

func TestCLIUsage(t *testing.T) {
	cfg := fixture(t, "")
	cases := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--help"}, 0, "Commands:"},
		{[]string{"--version"}, 0, "felek "},
		{[]string{}, 2, "Usage:"},
		{[]string{"--config", cfg, "run"}, 2, "Usage:"},
		{[]string{"--config", cfg, "bogus"}, 2, "Usage:"},
		{[]string{"--config", cfg, "run", "nope"}, 1, "no SKILL.md"},
		{[]string{"--config", filepath.Join(t.TempDir(), "missing.yaml"), "ls"}, 1, "no such file"},
	}
	t.Setenv("K", "k")
	t.Setenv("T", "t")
	for _, tc := range cases {
		var stdout, stderr strings.Builder
		code := cli(tc.args, &stdout, &stderr)
		if code != tc.code || !strings.Contains(stderr.String()+stdout.String(), tc.want) {
			t.Errorf("cli(%v) = %d, %q; want %d containing %q", tc.args, code, stderr.String(), tc.code, tc.want)
		}
	}
}
