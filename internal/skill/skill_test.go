package skill

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newSkill(t *testing.T) Skill {
	t.Helper()
	root := t.TempDir()
	s := Skill{Name: "concerts", Dir: filepath.Join(root, "concerts")}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "SKILL.md"), []byte("Find concerts."), 0o644); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAddDiscoverRemove(t *testing.T) {
	s := newSkill(t)
	reg := filepath.Join(t.TempDir(), "skills")
	notSkill := t.TempDir()

	if skills, err := Discover(reg); err != nil || len(skills) != 0 {
		t.Fatalf("empty registry: %v, %v", skills, err)
	}
	if _, err := Add(reg, notSkill); err == nil {
		t.Error("Add of a folder without SKILL.md: expected error")
	}
	for range 2 { // adding twice is a no-op
		if got, err := Add(reg, s.Dir); err != nil || got != s {
			t.Fatalf("Add = %+v, %v; want %+v", got, err, s)
		}
	}
	other := filepath.Join(t.TempDir(), "concerts")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "SKILL.md"), nil, 0o644)
	if _, err := Add(reg, other); err == nil {
		t.Error("Add of a second skill with the same name: expected error")
	}

	skills, err := Discover(reg)
	if err != nil || len(skills) != 1 || skills[0] != s {
		t.Errorf("Discover = %+v, %v; want [%+v]", skills, err, s)
	}

	os.Rename(s.Dir, s.Dir+"-moved")
	missing, err := Missing(reg)
	if err != nil || missing["concerts"] != s.Dir {
		t.Errorf("Missing = %v, %v", missing, err)
	}
	if skills, _ := Discover(reg); len(skills) != 0 {
		t.Errorf("moved skill still discovered: %+v", skills)
	}

	for _, bad := range []string{"nope", "../concerts", ""} {
		if err := Remove(reg, bad); err == nil {
			t.Errorf("Remove(%q): expected error", bad)
		}
	}
	if err := Remove(reg, "concerts"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir+"-moved", "SKILL.md")); err != nil {
		t.Error("Remove must leave the skill folder alone")
	}
	if missing, _ := Missing(reg); len(missing) != 0 {
		t.Errorf("still listed after Remove: %v", missing)
	}
}

func TestNewRunCollision(t *testing.T) {
	s := newSkill(t)
	now := time.Date(2026, 9, 1, 8, 0, 30, 0, time.Local)
	var names []string
	for range 11 {
		r, err := s.NewRun(now)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, r.Name())
	}
	if names[0] != "20260901-0800" || names[1] != "20260901-0800-2" || names[10] != "20260901-0800-11" {
		t.Errorf("unexpected names %v", names)
	}

	latest, ok, err := s.LatestRun()
	if err != nil || !ok || latest.Name() != "20260901-0800-11" {
		t.Errorf("latest = %v %v %v, want 20260901-0800-11 (numeric suffix order)", latest.Name(), ok, err)
	}
}

func TestLatestRunNone(t *testing.T) {
	_, ok, err := newSkill(t).LatestRun()
	if ok || err != nil {
		t.Errorf("got ok=%v err=%v, want no run", ok, err)
	}
}

func TestRecordAndRunByMessage(t *testing.T) {
	s := newSkill(t)
	r1, _ := s.NewRun(time.Date(2026, 9, 1, 8, 0, 0, 0, time.Local))
	r2, _ := s.NewRun(time.Date(2026, 9, 2, 8, 0, 0, 0, time.Local))
	rec := Record{Skill: s.Name, Status: StatusOK, Started: time.Now().Round(time.Second), Messages: []int64{10, 11}}
	if err := r1.SetRecord(rec); err != nil {
		t.Fatal(err)
	}
	r2.SetRecord(Record{Skill: s.Name, Status: StatusOK, Messages: []int64{20}})

	got, err := r1.Record()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Started.Equal(rec.Started) || len(got.Messages) != 2 {
		t.Errorf("round trip mismatch: %+v", got)
	}

	if r, ok, _ := s.RunByMessage(11); !ok || r != r1 {
		t.Errorf("message 11 -> %v %v, want %v", r, ok, r1)
	}
	if _, ok, _ := s.RunByMessage(99); ok {
		t.Error("message 99 must match no run")
	}
}

func TestAppendFeedback(t *testing.T) {
	s := newSkill(t)
	r, _ := s.NewRun(time.Now())
	r.AppendFeedback(time.Date(2026, 9, 1, 9, 5, 0, 0, time.Local), "I love Eminem.\n")
	r.AppendFeedback(time.Date(2026, 9, 1, 9, 6, 0, 0, time.Local), "Also Iron Maiden.")
	b, _ := os.ReadFile(filepath.Join(r.Dir, "feedback.md"))
	want := "## 2026-09-01 09:05\nI love Eminem.\n\n## 2026-09-01 09:06\nAlso Iron Maiden.\n\n"
	if string(b) != want {
		t.Errorf("got %q, want %q", b, want)
	}
}

func TestChannel(t *testing.T) {
	s := newSkill(t)
	c, err := s.Channel()
	if err != nil || c.TopicID != 0 {
		t.Fatalf("new skill: %+v %v", c, err)
	}
	s.SetChannel(Channel{TopicID: 42})
	if c, _ := s.Channel(); c.TopicID != 42 {
		t.Errorf("topic = %d, want 42", c.TopicID)
	}
}

func TestLock(t *testing.T) {
	s := newSkill(t)
	unlock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(); !errors.Is(err, ErrBusy) {
		t.Errorf("second lock: %v, want ErrBusy", err)
	}
	unlock()
	unlock2, err := s.Lock()
	if err != nil {
		t.Errorf("lock after unlock: %v", err)
	}
	unlock2()
}
