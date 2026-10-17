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

// home is a fake felek setup in a temp dir: a global config and skill folders kept
// elsewhere, the way a user keeps them.
type home struct {
	t      *testing.T
	root   string
	config string
}

func newHome(t *testing.T, global string) *home {
	t.Helper()
	h := &home{t: t, root: t.TempDir()}
	h.config = filepath.Join(h.root, "config.yaml")
	writeFile(t, h.config, global)
	return h
}

// skill writes a skill folder with SKILL.md and, if config is non-empty, felek/config.yaml.
func (h *home) skill(name, config string) skill.Skill {
	h.t.Helper()
	dir := filepath.Join(h.root, "elsewhere", name)
	writeFile(h.t, filepath.Join(dir, "SKILL.md"), "Say hi.\n")
	if config != "" {
		writeFile(h.t, filepath.Join(dir, "felek", "config.yaml"), config)
	}
	return skill.Skill{Name: name, Dir: dir}
}

// add links a skill into the registry, like `felek add`.
func (h *home) add(s skill.Skill) {
	h.t.Helper()
	if _, err := skill.Add(filepath.Join(h.root, "skills"), s.Dir); err != nil {
		h.t.Fatal(err)
	}
}

// run writes a run folder with the given run.yaml record.
func (h *home) run(s skill.Skill, at time.Time, rec skill.Record) skill.Run {
	h.t.Helper()
	r, err := s.NewRun(at)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := r.SetRecord(rec); err != nil {
		h.t.Fatal(err)
	}
	return r
}

const globalConfig = `
llm: {base_url: http://x/v1, model: m, api_key_env: K}
telegram: {token_env: T, chat_id: -100}
`

func fixture(t *testing.T, sandbox string) string {
	t.Helper()
	h := newHome(t, globalConfig+sandbox)
	concerts := h.skill("concerts", "schedule: \"0 8 * * *\"\nscripts: {run: [python scraper.py]}\n")
	h.run(concerts, time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local), skill.Record{Status: skill.StatusFailed})
	broken := h.skill("broken", "context: [weather]\n")
	manual := h.skill("manual", "")
	h.run(manual, time.Date(2026, 9, 27, 9, 0, 0, 0, time.Local), skill.Record{Status: skill.StatusRunning})
	for _, s := range []skill.Skill{concerts, broken, manual} {
		h.add(s)
	}
	os.Symlink(filepath.Join(h.root, "gone"), filepath.Join(h.root, "skills", "gone"))
	return h.config
}

var lsNow = time.Date(2026, 9, 28, 12, 0, 0, 0, time.Local)

func ls(t *testing.T, config string) []string {
	t.Helper()
	var out strings.Builder
	if err := cmdLs(config, &out, lsNow); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

// line returns the ls line of the named skill.
func line(t *testing.T, lines []string, name string) string {
	t.Helper()
	for _, l := range lines {
		if strings.HasPrefix(l, name+" ") {
			return l
		}
	}
	t.Fatalf("no line for %s:\n%s", name, strings.Join(lines, "\n"))
	return ""
}

func assertContains(t *testing.T, s string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("%q lacks %q", s, w)
		}
	}
}

func assertLacks(t *testing.T, s string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(s, u) {
			t.Errorf("%q has %q", s, u)
		}
	}
}

func TestLs(t *testing.T) {
	lines := ls(t, fixture(t, "sandbox: false"))
	if len(lines) != 6 || !strings.HasPrefix(lines[0], "WARNING: sandbox disabled") {
		t.Fatalf("unexpected output:\n%s", strings.Join(lines, "\n"))
	}
	assertContains(t, lines[1], "SKILL", "SCHEDULE", "NEXT", "LAST", "STATUS", "NOTES")
	assertContains(t, lines[2], "broken", "CONFIG ERROR", `unknown context "weather"`)
	assertContains(t, lines[3], "concerts", "0 8 * * *", "2026-09-29 08:00", "20260927-0800", "failed", "UNSANDBOXED scripts")
	assertContains(t, lines[4], "manual", "20260927-0900", "interrupted", "manual only")
	assertContains(t, lines[5], "gone", "MISSING")
}

func TestLsSandboxed(t *testing.T) {
	lines := ls(t, fixture(t, ""))
	if strings.HasPrefix(lines[0], "WARNING") {
		t.Errorf("sandbox is on by default, got %q", lines[0])
	}
	assertLacks(t, line(t, lines, "concerts"), "UNSANDBOXED")
}

func TestLsEmpty(t *testing.T) {
	h := newHome(t, globalConfig)
	lines := ls(t, h.config)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "no skills added") {
		t.Errorf("unexpected output: %q", lines)
	}

	// Only a dangling link: still listed, so the user sees it is gone.
	os.MkdirAll(filepath.Join(h.root, "skills"), 0o755)
	os.Symlink(filepath.Join(h.root, "gone"), filepath.Join(h.root, "skills", "gone"))
	assertContains(t, line(t, ls(t, h.config), "gone"), "MISSING", filepath.Join(h.root, "gone"))
}

func TestLsRunStatus(t *testing.T) {
	h := newHome(t, globalConfig)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local)

	fresh := h.skill("fresh", "schedule: \"30 7 * * 1\"\n")
	ok := h.skill("ok", "output: console\n")
	h.run(ok, at, skill.Record{Status: skill.StatusFailed})
	h.run(ok, at, skill.Record{Status: skill.StatusOK}) // same minute: -2 is the latest
	undelivered := h.skill("undelivered", "")
	h.run(undelivered, at, skill.Record{Status: skill.StatusOK, DeliveryError: "telegram: 403"})
	busy := h.skill("busy", "")
	h.run(busy, at, skill.Record{Status: skill.StatusRunning})
	corrupt := h.skill("corrupt", "")
	r := h.run(corrupt, at, skill.Record{})
	writeFile(t, filepath.Join(r.Dir, "run.yaml"), "status: [\n")
	unparsable := h.skill("unparsable", "schedule: [\n")
	for _, s := range []skill.Skill{fresh, ok, undelivered, busy, corrupt, unparsable} {
		h.add(s)
	}

	unlock, err := busy.Lock() // a run in progress, e.g. by felek serve
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	lines := ls(t, h.config)
	// lsNow is Monday 28 Sep 12:00, so the next Monday 07:30 is a week away.
	assertContains(t, line(t, lines, "fresh"), "30 7 * * 1", "2026-10-05 07:30")
	assertLacks(t, line(t, lines, "fresh"), "manual only")
	if f := strings.Fields(line(t, lines, "fresh")); f[len(f)-2] != "-" || f[len(f)-1] != "-" {
		t.Errorf("a skill without runs has no last run or status: %q", f)
	}
	assertContains(t, line(t, lines, "ok"), "20260927-0800-2", " ok ", "console output", "manual only")
	assertContains(t, line(t, lines, "undelivered"), "delivery failed")
	assertContains(t, line(t, lines, "busy"), "running")
	assertLacks(t, line(t, lines, "busy"), "interrupted")
	assertContains(t, line(t, lines, "corrupt"), "unknown")
	assertContains(t, line(t, lines, "unparsable"), "CONFIG ERROR")
}

func TestLsInvalidGlobalConfig(t *testing.T) {
	h := newHome(t, "llm: {model: m}\n")
	var out strings.Builder
	err := cmdLs(h.config, &out, lsNow)
	if err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Errorf("err = %v, want a base_url error", err)
	}
	if out.Len() != 0 {
		t.Errorf("nothing listed on an invalid config, got %q", out.String())
	}
}

func TestLsMatrix(t *testing.T) {
	h := newHome(t, globalConfig)
	at := time.Date(2026, 9, 27, 8, 0, 0, 0, time.Local)
	funny := h.skill("funny", "type: filter\nscripts: {run: [python scraper.py]}\n")
	r1 := h.run(funny, at, skill.Record{Status: skill.StatusOK})
	r1.SetItems([]skill.Item{{N: 1, Keep: true}, {N: 2, Keep: true}, {N: 3, Keep: false}, {N: 4, Keep: false}})
	r1.AppendFeedback(at, "-2 not funny\n+3, great use of words, witty!")
	h.run(funny, at.Add(time.Hour), skill.Record{Status: skill.StatusFailed}) // no items.yaml
	r3 := h.run(funny, at.Add(2*time.Hour), skill.Record{Status: skill.StatusOK})
	r3.SetItems([]skill.Item{{N: 1, Keep: true}, {N: 2, Keep: false}})
	r4 := h.run(funny, at.Add(3*time.Hour), skill.Record{Status: skill.StatusOK, Silent: true})
	r4.SetItems([]skill.Item{{N: 1, Keep: false}, {N: 2, Keep: false}, {N: 3, Keep: false}})
	r4.AppendFeedback(at.Add(4*time.Hour), "+2")
	plain := h.skill("plain", "")
	h.run(plain, at, skill.Record{Status: skill.StatusOK})
	h.add(funny)
	h.add(plain)

	lines := ls(t, h.config)
	assertContains(t, lines[0], "MATRIX")
	assertContains(t, line(t, lines, "funny"), "P 0.67 R 0.50 (TP 2 FP 1 FN 2 TN 2) unreviewed 2")
	assertLacks(t, line(t, lines, "plain"), "TP")
}
