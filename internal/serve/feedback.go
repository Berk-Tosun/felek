package serve

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Berk-Tosun/felek/internal/skill"
	"github.com/Berk-Tosun/felek/internal/telegram"
)

const pollTimeout = 30 * time.Second

// poll long-polls the Messenger and appends Feedback. Telegram keeps unconfirmed updates, so
// felek needs no stored offset: whatever arrived while it was down is delivered on start.
func (s *Server) poll(ctx context.Context) {
	var offset int64
	backoff := time.Second
	for ctx.Err() == nil {
		st := s.current()
		updates, err := st.Bot.GetUpdates(ctx, offset, pollTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.log.Error("polling telegram", "err", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		backoff = time.Second
		for _, u := range updates {
			offset = u.UpdateID + 1
			if u.Message == nil {
				continue
			}
			if err := Record(st, u.Message); err != nil {
				s.log.Warn("feedback not recorded", "message", u.Message.MessageID, "err", err)
			}
		}
	}
}

// Record appends a message to the matching run's feedback.md: the run that delivered the
// replied-to message, else the skill's latest run.
func Record(st *State, m *telegram.Message) error {
	// Sender is not checked: the group is private, bots never see their own messages, and an
	// anonymous admin posts as a bot.
	if m.Chat.ID != st.Global.Telegram.ChatID || !m.IsTopicMessage {
		return nil // another chat, or the General topic
	}
	text := m.Text
	if text == "" {
		text = m.Caption
	}
	if text == "" {
		return errors.New("only text messages are recorded")
	}

	sk, ok := skillByTopic(st.Skills, m.MessageThreadID)
	if !ok {
		return fmt.Errorf("no skill owns topic %d", m.MessageThreadID)
	}
	run, found, err := runFor(sk, m)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("skill %s has no runs yet", sk.Name)
	}
	return run.AppendFeedback(time.Unix(m.Date, 0), text)
}

func skillByTopic(skills []skill.Skill, topic int64) (skill.Skill, bool) {
	for _, s := range skills {
		if c, err := s.Channel(); err == nil && c.TopicID == topic {
			return s, true
		}
	}
	return skill.Skill{}, false
}

func runFor(s skill.Skill, m *telegram.Message) (skill.Run, bool, error) {
	// In forum topics, a plain message "replies" to the topic's creation message.
	if m.ReplyTo != nil && m.ReplyTo.MessageID != m.MessageThreadID {
		run, ok, err := s.RunByMessage(m.ReplyTo.MessageID)
		if err != nil || ok {
			return run, ok, err
		}
	}
	return s.LatestRun()
}
