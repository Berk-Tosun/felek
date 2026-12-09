package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/skill"
	"github.com/Berk-Tosun/felek/internal/telegram"
)

func mustSchedule(t *testing.T, expr string) cron.Schedule {
	t.Helper()
	s, err := config.ParseSchedule(expr)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDue(t *testing.T) {
	at := func(h, m, s int) time.Time { return time.Date(2026, 9, 25, h, m, s, 0, time.Local) }
	scheds := map[string]cron.Schedule{
		"daily8":  mustSchedule(t, "0 8 * * *"),
		"every5":  mustSchedule(t, "*/5 * * * *"),
		"weekend": mustSchedule(t, "0 8 * * 6,0"), // 25 Sep 2026 is a Friday
	}
	cases := []struct {
		name      string
		last, now time.Time
		want      []string
	}{
		{"on time", at(7, 59, 0), at(8, 0, 0), []string{"daily8", "every5"}},
		{"slightly late tick", at(7, 59, 1), at(8, 0, 40), []string{"daily8", "every5"}},
		{"between activations", at(8, 0, 1), at(8, 1, 0), nil},
		{"already fired last tick", at(8, 0, 0), at(8, 1, 0), nil},
		{"machine asleep: missed runs skipped", at(7, 0, 0), at(8, 32, 0), nil},
		{"asleep but latest activation recent", at(7, 0, 0), at(8, 5, 30), []string{"every5"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for name, sched := range scheds {
				if Due(sched, tc.last, tc.now) {
					got = append(got, name)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Due = %v, want %v", got, tc.want)
			}
		})
	}
}

func feedbackState(t *testing.T) ([]skill.Skill, []skill.Run) {
	t.Helper()
	root := t.TempDir()
	var skills []skill.Skill
	for i, name := range []string{"concerts", "news"} {
		dir := filepath.Join(root, name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "SKILL.md"), nil, 0o644)
		s := skill.Skill{Name: name, Dir: dir}
		s.SetChannel(skill.Channel{TopicID: int64(100 + i)})
		skills = append(skills, s)
	}
	s := skills[0]
	r1, _ := s.NewRun(time.Date(2026, 9, 1, 8, 0, 0, 0, time.Local))
	r1.SetRecord(skill.Record{Messages: []int64{10, 11}})
	r2, _ := s.NewRun(time.Date(2026, 9, 2, 8, 0, 0, 0, time.Local))
	r2.SetRecord(skill.Record{Messages: []int64{20}})
	return skills, []skill.Run{r1, r2}
}

func msg(thread, replyTo int64, text string) *telegram.Message {
	m := &telegram.Message{
		MessageID: 99, MessageThreadID: thread, IsTopicMessage: true,
		Date: time.Date(2026, 9, 2, 9, 30, 0, 0, time.Local).Unix(),
		Chat: telegram.Chat{ID: -100}, Text: text,
	}
	if replyTo != 0 {
		m.ReplyTo = &telegram.Message{MessageID: replyTo}
	}
	return m
}

func feedback(t *testing.T, r skill.Run) string {
	b, _ := os.ReadFile(filepath.Join(r.Dir, "feedback.md"))
	return string(b)
}

func TestRecordFeedback(t *testing.T) {
	t.Run("reply attaches to that run", func(t *testing.T) {
		skills, runs := feedbackState(t)
		if err := Record(-100, skills, msg(100, 11, "I love Eminem.")); err != nil {
			t.Fatal(err)
		}
		if got := feedback(t, runs[0]); got != "## 2026-09-02 09:30\nI love Eminem.\n\n" {
			t.Errorf("run 1 feedback = %q", got)
		}
		if feedback(t, runs[1]) != "" {
			t.Error("run 2 must be untouched")
		}
	})

	t.Run("plain message attaches to latest run", func(t *testing.T) {
		skills, runs := feedbackState(t)
		// A plain topic message replies to the topic's creation message (id == thread id).
		Record(-100, skills, msg(100, 100, "plain"))
		Record(-100, skills, msg(100, 0, "no reply field"))
		Record(-100, skills, msg(100, 5555, "reply to something else"))
		got := feedback(t, runs[1])
		for _, want := range []string{"plain", "no reply field", "reply to something else"} {
			if !strings.Contains(got, want) {
				t.Errorf("latest run feedback lacks %q: %q", want, got)
			}
		}
	})

	t.Run("ignored messages", func(t *testing.T) {
		skills, runs := feedbackState(t)
		other := msg(100, 0, "x")
		other.Chat.ID = -999
		general := msg(0, 0, "x")
		general.IsTopicMessage = false
		for _, m := range []*telegram.Message{other, general} {
			if err := Record(-100, skills, m); err != nil {
				t.Errorf("unexpected error %v", err)
			}
		}
		if feedback(t, runs[1]) != "" {
			t.Error("ignored messages were recorded")
		}
	})

	t.Run("errors", func(t *testing.T) {
		skills, _ := feedbackState(t)
		if err := Record(-100, skills, msg(100, 0, "")); err == nil {
			t.Error("non-text message must report an error")
		}
		if err := Record(-100, skills, msg(777, 0, "x")); err == nil {
			t.Error("unknown topic must report an error")
		}
		if err := Record(-100, skills, msg(101, 0, "x")); err == nil {
			t.Error("skill without runs must report an error")
		}
	})
}

// daemon is a Server over a fake setup in a temp dir: console skills, no sandbox, and an LLM
// that always replies "hello".
func daemon(t *testing.T) (srv *Server, root string, logs *bytes.Buffer, console *bytes.Buffer) {
	t.Helper()
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "hello"}}},
		})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("K", "k")
	root = t.TempDir()
	cfg := filepath.Join(root, "config.yaml")
	os.WriteFile(cfg, []byte("llm: {base_url: "+llm.URL+", model: m, api_key_env: K}\nsandbox: false\n"), 0o644)
	logs, console = &bytes.Buffer{}, &bytes.Buffer{}
	srv, err := New(cfg, slog.New(slog.NewTextHandler(logs, nil)), console)
	if err != nil {
		t.Fatal(err)
	}
	return srv, root, logs, console
}

// addSkill writes a skill folder with the given felek/config.yaml and adds it.
func addSkill(t *testing.T, root, name, config string) skill.Skill {
	t.Helper()
	dir := filepath.Join(root, "elsewhere", name)
	os.MkdirAll(filepath.Join(dir, "felek"), 0o755)
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Say hi."), 0o644)
	os.WriteFile(filepath.Join(dir, "felek", "config.yaml"), []byte(config), 0o644)
	s, err := skill.Add(filepath.Join(root, "skills"), dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func runs(t *testing.T, s skill.Skill) []skill.Run {
	t.Helper()
	r, err := s.Runs()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTick(t *testing.T) {
	srv, root, logs, console := daemon(t)
	due := addSkill(t, root, "due", "schedule: \"0 8 * * *\"\noutput: console\n")
	later := addSkill(t, root, "later", "schedule: \"0 9 * * *\"\noutput: console\n")
	manual := addSkill(t, root, "manual", "output: console\n")
	broken := addSkill(t, root, "broken", "schedule: \"0 8 * * *\"\noutput: email\n")
	busy := addSkill(t, root, "busy", "schedule: \"0 8 * * *\"\noutput: console\n")
	unlock, err := busy.Lock() // e.g. a `felek run` of it still going
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	at := func(h, m int) time.Time { return time.Date(2026, 9, 25, h, m, 0, 0, time.Local) }
	srv.tick(context.Background(), at(7, 59), at(8, 0))
	srv.tick(context.Background(), at(8, 0), at(8, 1)) // same config error: logged once
	srv.runs.Wait()

	if got := runs(t, due); len(got) != 1 {
		t.Fatalf("due skill: %d runs, want 1", len(got))
	}
	rec, _ := runs(t, due)[0].Record()
	if rec.Trigger != "schedule" || rec.Status != skill.StatusOK {
		t.Errorf("run.yaml = %+v", rec)
	}
	for _, s := range []skill.Skill{later, manual, broken, busy} {
		if got := runs(t, s); len(got) != 0 {
			t.Errorf("%s: %d runs, want none", s.Name, len(got))
		}
	}
	if console.String() != "hello\n" {
		t.Errorf("console = %q, want exactly one delivery", console.String())
	}
	log := logs.String()
	if n := strings.Count(log, "config invalid"); n != 1 {
		t.Errorf("config error logged %d times, want once:\n%s", n, log)
	}
	for _, want := range []string{"source=broken", `unknown output \"email\"`, "previous run still in progress", "skill=busy", "run finished", "skill=due"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	// Fixing the config on disk applies on the next tick, without a reload or a run.
	os.WriteFile(filepath.Join(broken.Dir, "felek", "config.yaml"), []byte("schedule: \"0 8 * * *\"\noutput: console\n"), 0o644)
	srv.tick(context.Background(), at(8, 1), at(8, 2))
	srv.runs.Wait()
	if !strings.Contains(logs.String(), "config valid again") {
		t.Errorf("fix not logged:\n%s", logs.String())
	}
	if got := runs(t, broken); len(got) != 0 {
		t.Error("a config edit must never trigger a run")
	}
	srv.tick(context.Background(), at(7, 59).AddDate(0, 0, 1), at(8, 0).AddDate(0, 0, 1))
	srv.runs.Wait()
	if got := runs(t, broken); len(got) != 1 {
		t.Errorf("fixed skill: %d runs next day, want 1", len(got))
	}
}

func TestTickInvalidGlobalConfig(t *testing.T) {
	srv, root, logs, _ := daemon(t)
	s := addSkill(t, root, "due", "schedule: \"0 8 * * *\"\noutput: console\n")
	os.WriteFile(srv.configPath, []byte("llm: {}\n"), 0o644) // broken after start
	srv.tick(context.Background(), time.Date(2026, 9, 25, 7, 59, 0, 0, time.Local), time.Date(2026, 9, 25, 8, 0, 0, 0, time.Local))
	srv.runs.Wait()
	if len(runs(t, s)) != 0 {
		t.Error("nothing runs on an invalid global config")
	}
	if !strings.Contains(logs.String(), "source=config") {
		t.Errorf("global config error not logged:\n%s", logs.String())
	}
}

func TestNew(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "config.yaml")
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))

	os.WriteFile(cfg, []byte("llm: {model: m}\n"), 0o644)
	if _, err := New(cfg, log, nil); err == nil {
		t.Error("New must fail fast on an invalid global config")
	}

	os.WriteFile(cfg, []byte("llm: {base_url: http://x, model: m, api_key_env: FELEK_TEST_UNSET}\n"), 0o644)
	if _, err := New(cfg, log, nil); err == nil || !strings.Contains(err.Error(), "FELEK_TEST_UNSET") {
		t.Errorf("New with unset api key: err = %v", err)
	}

	t.Setenv("K", "k")
	os.WriteFile(cfg, []byte("llm: {base_url: http://x, model: m, api_key_env: K}\nsandbox: false\n"), 0o644)
	if _, err := New(cfg, log, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "not sandboxed (sandbox: false)") {
		t.Errorf("sandbox: false not warned:\n%s", logs.String())
	}
}

func TestNewOnlyOnce(t *testing.T) {
	srv, root, _, _ := daemon(t)
	cfg := filepath.Join(root, "config.yaml")
	pidFile := filepath.Join(root, "serve.pid")
	if b, _ := os.ReadFile(pidFile); strings.TrimSpace(string(b)) != strconv.Itoa(os.Getpid()) {
		t.Errorf("serve.pid = %q, want %d", b, os.Getpid())
	}
	_, err := New(cfg, slog.New(slog.DiscardHandler), nil)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("serve is already running (pid %d", os.Getpid())) {
		t.Errorf("second New: err = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := srv.Serve(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, slog.New(slog.DiscardHandler), nil); err != nil {
		t.Errorf("New after the first serve stopped: %v", err)
	}
}

func TestServeStops(t *testing.T) {
	srv, _, logs, _ := daemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- srv.Serve(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop on cancel")
	}
	if !strings.Contains(logs.String(), "felek serve started") {
		t.Errorf("start not logged:\n%s", logs.String())
	}
}

// sent records what a Messenger was asked to deliver.
type sent struct {
	mu    sync.Mutex
	texts []string
}

func (m *sent) Deliver(_ context.Context, s skill.Skill, text string) ([]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.texts = append(m.texts, s.Name+": "+text)
	return []int64{1}, nil
}

func TestNotifyConfigError(t *testing.T) {
	srv, root, _, _ := daemon(t)
	broken := addSkill(t, root, "broken", "schedule: [\n")
	noTopic := addSkill(t, root, "notopic", "schedule: [\n")
	if err := broken.SetChannel(skill.Channel{TopicID: 7}); err != nil {
		t.Fatal(err)
	}
	m := &sent{}
	g, err := config.Load(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, sk := range []skill.Skill{broken, noTopic} {
		_, err := g.LoadSkill(sk.Dir)
		srv.notify(context.Background(), m, sk, err)
		srv.notify(context.Background(), nil, sk, err) // no telegram: nothing to send with
	}
	srv.runs.Wait()
	if len(m.texts) != 1 || !strings.HasPrefix(m.texts[0], "broken: ⚠️ broken is not scheduled until its config is fixed: felek/config.yaml: ") {
		t.Errorf("sent = %q", m.texts)
	}
}
