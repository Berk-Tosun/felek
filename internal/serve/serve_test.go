package serve

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
