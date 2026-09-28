package telegram

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Berk-Tosun/felek/internal/skill"
)

const (
	maxMessage = 4096 // Telegram's limit per message
	chunkLimit = 3500 // Markdown per message, leaving room for HTML tags
)

// Messenger delivers Outputs into each skill's own forum topic in one group.
type Messenger struct {
	Bot    *Bot
	ChatID int64
}

// Deliver sends text to the skill's topic, creating the topic on first delivery (or if it was
// deleted). Long text is split over several messages; all their ids are returned.
func (m *Messenger) Deliver(ctx context.Context, s skill.Skill, text string) ([]int64, error) {
	topic, err := m.topic(ctx, s, false)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for i, chunk := range Split(text, chunkLimit) {
		id, err := m.send(ctx, topic, chunk)
		if i == 0 && isThreadNotFound(err) {
			if topic, err = m.topic(ctx, s, true); err == nil {
				id, err = m.send(ctx, topic, chunk)
			}
		}
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// send tries Telegram HTML first and falls back to plain text if Telegram rejects it.
func (m *Messenger) send(ctx context.Context, topic int64, chunk string) (int64, error) {
	if html := ToHTML(chunk); len(html) <= maxMessage {
		id, err := m.Bot.SendMessage(ctx, m.ChatID, topic, html, "HTML")
		if apiErr, ok := errors.AsType[*APIError](err); !ok || apiErr.Code != 400 {
			return id, err
		}
	}
	return m.Bot.SendMessage(ctx, m.ChatID, topic, chunk, "")
}

func (m *Messenger) topic(ctx context.Context, s skill.Skill, recreate bool) (int64, error) {
	c, err := s.Channel()
	if err != nil {
		return 0, err
	}
	if c.TopicID != 0 && !recreate {
		return c.TopicID, nil
	}
	id, err := m.Bot.CreateForumTopic(ctx, m.ChatID, s.Name)
	if err != nil {
		return 0, fmt.Errorf("creating topic %q (is the group a forum and the bot an admin with 'Manage Topics'?): %w", s.Name, err)
	}
	return id, s.SetChannel(skill.Channel{TopicID: id})
}

func isThreadNotFound(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && strings.Contains(strings.ToLower(apiErr.Description), "thread not found")
}
