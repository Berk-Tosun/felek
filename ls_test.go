package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Berk-Tosun/felek/internal/lockfile"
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
	return lsWith(t, config, lsOptions{})
}

func lsWith(t *testing.T, config string, opts lsOptions) []string {
	t.Helper()
	lines, _ := lsAll(t, config, opts)
	return lines
}

// lsAll returns the lines of the table and of stderr: the errors, then the warnings.
func lsAll(t *testing.T, config string, opts lsOptions) (table, stderr []string) {
	t.Helper()
	var out, errOut strings.Builder
	if err := cmdLs(config, &out, &errOut, lsNow, opts); err != nil {
		t.Fatal(err)
	}
	split := func(s string) []string {
		if s = strings.TrimSpace(s); s == "" {
			return nil
		}
		return strings.Split(s, "\n")
	}
	return split(out.String()), split(errOut.String())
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
	lines, stderr := lsAll(t, fixture(t, "sandbox: false"), lsOptions{})
	if len(lines) != 5 || len(stderr) != 4 {
		t.Fatalf("unexpected output:\n%s\nstderr:\n%s", strings.Join(lines, "\n"), strings.Join(stderr, "\n"))
	}
	assertContains(t, lines[0], "SKILL", "SCHEDULE", "NEXT", "STATUS", "RUNS")
	assertLacks(t, lines[0], "LAST", "MATRIX", "NOTES")
	assertContains(t, lines[1], "broken", "config error")
	assertContains(t, lines[2], "concerts", "0 8 * * *", "2026-09-29 08:00", "failed", "1 runs, 0 feedback")
	assertLacks(t, lines[2], "UNSANDBOXED")
	assertContains(t, lines[3], "manual", "interrupted")
	assertContains(t, lines[4], "gone", "missing")
	// On stderr: the errors behind the statuses, then the warnings; paths in a skill relative to it.
	if stderr[0] != `error: broken: felek/config.yaml: unknown context "weather" (known: datetime)` {
		t.Errorf("stderr[0] = %q", stderr[0])
	}
	assertContains(t, stderr[1], "error: gone: no SKILL.md in ")
	if stderr[2] != "warning: concerts: not sandboxed (sandbox: false)" {
		t.Errorf("stderr[2] = %q", stderr[2])
	}
	if stderr[3] != "warning: felek serve is not running: scheduled skills won't run" {
		t.Errorf("stderr[3] = %q", stderr[3])
	}
}

func TestLsPath(t *testing.T) {
	cfg := fixture(t, "")
	root, _ := filepath.EvalSymlinks(filepath.Dir(cfg))
	t.Setenv("HOME", root)

	lines := lsWith(t, cfg, lsOptions{path: true, matrix: true})
	assertContains(t, lines[0], "MATRIX", "PATH")
	if !strings.HasSuffix(lines[0], "PATH") {
		t.Errorf("PATH is the last column: %q", lines[0])
	}
	if l := line(t, lines, "concerts"); !strings.HasSuffix(l, " ~/elsewhere/concerts") {
		t.Errorf("concerts: %q", l)
	}
	if l := line(t, lines, "gone"); !strings.HasSuffix(l, " ~/gone") {
		t.Errorf("a missing skill shows where it was: %q", l)
	}
	if l := line(t, lsWith(t, cfg, lsOptions{runs: true, path: true}), "concerts"); !strings.HasSuffix(l, " ~/elsewhere/concerts") {
		t.Errorf("--runs: %q", l)
	}
	assertLacks(t, ls(t, cfg)[0], "PATH")

	t.Setenv("HOME", t.TempDir()) // skills outside the home directory keep their full path
	assertContains(t, line(t, lsWith(t, cfg, lsOptions{path: true}), "concerts"), filepath.Join(root, "elsewhere", "concerts"))
}

func TestLsRunsWarns(t *testing.T) {
	cfg := fixture(t, "sandbox: false")
	serving(t, cfg)
	_, stderr := lsAll(t, cfg, lsOptions{runs: true})
	if len(stderr) != 1 || stderr[0] != "warning: concerts: not sandboxed (sandbox: false)" {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestLsSandboxed(t *testing.T) {
	for _, opts := range []lsOptions{{}, {runs: true}} {
		cfg := fixture(t, "")
		serving(t, cfg)
		_, stderr := lsAll(t, cfg, opts)
		assertLacks(t, strings.Join(stderr, "\n"), "warning")
	}
}

// serving holds cfg's serve.pid, as a running felek serve does, until the test ends.
func serving(t *testing.T, cfg string) {
	t.Helper()
	f, err := lockfile.Lock(filepath.Join(filepath.Dir(cfg), "serve.pid"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
}

func TestLsServeWarning(t *testing.T) {
	const warning = "felek serve is not running"
	cfg := fixture(t, "")
	for _, opts := range []lsOptions{{}, {runs: true}} {
		_, stderr := lsAll(t, cfg, opts)
		assertContains(t, strings.Join(stderr, "\n"), "warning: "+warning)
	}
	serving(t, cfg)
	_, stderr := lsAll(t, cfg, lsOptions{})
	assertLacks(t, strings.Join(stderr, "\n"), warning)

	h := newHome(t, globalConfig) // only manual skills: nothing for serve to fire
	h.add(h.skill("manual", ""))
	_, stderr = lsAll(t, h.config, lsOptions{})
	assertLacks(t, strings.Join(stderr, "\n"), warning)
}

func TestLsWritesNothing(t *testing.T) {
	h := newHome(t, globalConfig)
	s := h.skill("plain", "") // no felek/ folder yet
	os.RemoveAll(filepath.Join(s.Dir, "felek"))
	h.add(s)
	lsAll(t, h.config, lsOptions{})
	lsAll(t, h.config, lsOptions{runs: true})
	if _, err := os.Stat(filepath.Join(s.Dir, "felek")); !os.IsNotExist(err) {
		t.Errorf("ls created felek/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(h.config), "serve.pid")); !os.IsNotExist(err) {
		t.Errorf("ls created serve.pid: %v", err)
	}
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
	lines, stderr := lsAll(t, h.config, lsOptions{})
	assertContains(t, line(t, lines, "gone"), "missing")
	assertContains(t, strings.Join(stderr, "\n"), "error: gone: ", filepath.Join(h.root, "gone"))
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
	stale := h.skill("stale", "")
	h.run(stale, at, skill.Record{Status: skill.StatusRunning}) // its process died
	h.run(stale, at.Add(time.Hour), skill.Record{Status: skill.StatusOK})
	blocked := h.skill("blocked", "")
	writeFile(t, filepath.Join(blocked.Dir, "felek", "runs"), "not a folder")
	for _, s := range []skill.Skill{fresh, ok, undelivered, busy, corrupt, unparsable, stale, blocked} {
		h.add(s)
	}

	unlock, err := busy.Lock() // a run in progress, e.g. by felek serve
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	lines, stderr := lsAll(t, h.config, lsOptions{})
	// lsNow is Monday 28 Sep 12:00, so the next Monday 07:30 is a week away.
	assertContains(t, line(t, lines, "fresh"), "30 7 * * 1", "2026-10-05 07:30")
	assertContains(t, line(t, lines, "ok"), "manual")
	if f := strings.Fields(line(t, lines, "fresh")); f[len(f)-2] != "-" || f[len(f)-1] != "-" {
		t.Errorf("a skill without runs has no status or runs: %q", f)
	}
	assertContains(t, line(t, lines, "ok"), " ok ", "2 runs, 0 feedback")
	assertContains(t, line(t, lines, "undelivered"), "undelivered", "1 runs")
	assertContains(t, line(t, lines, "busy"), "running")
	assertLacks(t, line(t, lines, "busy"), "interrupted")
	assertContains(t, line(t, lines, "corrupt"), "unknown")
	assertContains(t, line(t, lines, "unparsable"), "config error")
	assertContains(t, line(t, lines, "stale"), " ok ", "2 runs, 0 feedback")
	assertContains(t, line(t, lines, "blocked"), "error")
	errs := strings.Join(stderr, "\n")
	assertContains(t, errs, "error: corrupt: 20260927-0800: run.yaml: ", "error: unparsable: ", "error: blocked: runs: ")

	// The same states, one line per run.
	lines, stderr = lsAll(t, h.config, lsOptions{runs: true})
	for run, want := range map[string]string{
		"ok 20260927-0800":          "failed no yes",
		"ok 20260927-0800-2":        "ok no yes",
		"undelivered 20260927-0800": "undelivered no yes",
		"busy 20260927-0800":        "running no yes",
		"corrupt 20260927-0800":     "unknown - -",
		"stale 20260927-0800":       "interrupted no yes",
		"stale 20260927-0900":       "ok no yes",
	} {
		if got := runLine(t, lines, run); got != want {
			t.Errorf("%s: %q, want %q", run, got, want)
		}
	}
	assertContains(t, line(t, lines, "blocked"), "error")
	errs = strings.Join(stderr, "\n")
	assertContains(t, errs, "error: corrupt 20260927-0800: run.yaml: ", "error: blocked: runs: ")
	for _, l := range lines {
		if strings.HasPrefix(l, "fresh ") {
			t.Errorf("a skill without runs has no run lines: %q", l)
		}
	}
}

func TestLsInvalidGlobalConfig(t *testing.T) {
	h := newHome(t, "llm: {model: m}\n")
	var out strings.Builder
	err := cmdLs(h.config, &out, io.Discard, lsNow, lsOptions{})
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

	r5 := h.run(funny, at.Add(5*time.Hour), skill.Record{Status: skill.StatusOK, Silent: true})
	r5.SetItems([]skill.Item{{N: 1, Keep: false}})

	lines := ls(t, h.config)
	assertLacks(t, lines[0], "MATRIX")
	assertContains(t, line(t, lines, "funny"), "5 runs, 2 feedback, 1 unseen")
	assertLacks(t, line(t, lines, "funny"), "TP", "nothing to report")
	assertContains(t, line(t, lines, "plain"), "1 runs, 0 feedback")
	assertLacks(t, line(t, lines, "plain"), "unseen")

	// r4 is silent but has Feedback, so it was seen: its unlabeled Items count as correct.
	lines = lsWith(t, h.config, lsOptions{matrix: true})
	assertContains(t, lines[0], "MATRIX")
	assertContains(t, line(t, lines, "funny"), "P 0.67 R 0.50 (TP 2 FP 1 FN 2 TN 4) unseen 1")
	assertLacks(t, line(t, lines, "plain"), "TP")

	// One line per run: SKILL RUN STATUS FEEDBACK SEEN [MATRIX] NOTES.
	lines = lsWith(t, h.config, lsOptions{runs: true})
	assertContains(t, lines[0], "RUN", "FEEDBACK", "SEEN")
	assertLacks(t, lines[0], "MATRIX")
	if len(lines) != 7 {
		t.Fatalf("want a header and 6 runs:\n%s", strings.Join(lines, "\n"))
	}
	for run, want := range map[string]string{
		"funny 20260927-0800": "ok yes yes",
		"funny 20260927-0900": "failed no yes",
		"funny 20260927-1100": "ok yes yes",
		"funny 20260927-1300": "ok no no",
		"plain 20260927-0800": "ok no yes",
	} {
		if got := runLine(t, lines, run); got != want {
			t.Errorf("%s: %q, want %q", run, got, want)
		}
	}
	lines = lsWith(t, h.config, lsOptions{runs: true, matrix: true})
	assertContains(t, line(t, lines, "funny  20260927-1100"), "P - R 0.00 (TP 0 FP 0 FN 1 TN 2)")
	assertContains(t, line(t, lines, "funny  20260927-1300"), "P - R - (TP 0 FP 0 FN 0 TN 0) unseen 1")
	if l := line(t, lines, "funny  20260927-0900"); !strings.HasSuffix(l, " -") {
		t.Errorf("a run without Items has no matrix: %q", l)
	}
}

// runLine returns STATUS FEEDBACK SEEN of a run in ls --runs, e.g. "ok yes no".
func runLine(t *testing.T, lines []string, skillRun string) string {
	t.Helper()
	for _, l := range lines {
		if f := strings.Fields(l); len(f) >= 5 && f[0]+" "+f[1] == skillRun {
			return strings.Join(f[2:5], " ")
		}
	}
	t.Fatalf("no line for %s:\n%s", skillRun, strings.Join(lines, "\n"))
	return ""
}
