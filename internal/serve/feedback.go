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

// poll long-polls the Messenger and appends Feedback. Telegram keeps unconfirmed updates for
// 24 hours, so felek needs no stored offset: whatever arrived in the last 24 hours while it was
// down is delivered on start; older replies are lost.
func (s *Server) poll(ctx context.Context) {
	var offset int64
	backoff := time.Second
	for ctx.Err() == nil {
		err := s.pollOnce(ctx, &offset)
		if err == nil {
			backoff = time.Second
			continue
		}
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
	}
}

func (s *Server) pollOnce(ctx context.Context, offset *int64) error {
	g, _, bot, err := load(s.configPath, s.console, s.log)
	if err != nil {
		return err
	}
	if bot == nil { // no telegram configured: nothing to poll; check the config again later
		select {
		case <-ctx.Done():
		case <-time.After(pollTimeout):
		}
		return nil
	}
	updates, err := bot.GetUpdates(ctx, *offset, pollTimeout)
	if err != nil || len(updates) == 0 {
		return err
	}
	skills, err := skill.Discover(g.SkillsDir)
	if err != nil {
		return err // updates stay unconfirmed and come again
	}
	for _, u := range updates {
		*offset = u.UpdateID + 1
		if u.Message == nil {
			continue
		}
		if err := Record(g.Telegram.ChatID, skills, u.Message); err != nil {
			s.log.Warn("feedback not recorded", "message", u.Message.MessageID, "err", err)
		}
	}
	return nil
}

// Record appends a message to the matching run's feedback.md: the run that delivered the
// replied-to message, else the skill's latest run.
func Record(chatID int64, skills []skill.Skill, m *telegram.Message) error {
	// Sender is not checked: the group is private, bots never see their own messages, and an
	// anonymous admin posts as a bot.
	if m.Chat.ID != chatID || !m.IsTopicMessage {
		return nil // another chat, or the General topic
	}
	text := m.Text
	if text == "" {
		text = m.Caption
	}
	if text == "" {
		return errors.New("only text messages are recorded")
	}

	sk, ok := skillByTopic(skills, m.MessageThreadID)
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
