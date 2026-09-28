// Package telegram is the Telegram Messenger: each skill gets a forum topic in a private group.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Bot is a minimal Telegram Bot API client.
type Bot struct {
	Token   string
	BaseURL string // https://api.telegram.org, overridable for tests
	HTTP    *http.Client
}

// NewBot returns a client for the public Bot API.
func NewBot(token string) *Bot {
	return &Bot{Token: token, BaseURL: "https://api.telegram.org", HTTP: &http.Client{Timeout: 90 * time.Second}}
}

// APIError is an error reported by the Bot API.
type APIError struct {
	Code        int
	Description string
	RetryAfter  int
}

func (e *APIError) Error() string { return fmt.Sprintf("telegram: %d %s", e.Code, e.Description) }

// Message is the subset of a Telegram message felek uses.
type Message struct {
	MessageID       int64    `json:"message_id"`
	MessageThreadID int64    `json:"message_thread_id"`
	IsTopicMessage  bool     `json:"is_topic_message"`
	Date            int64    `json:"date"`
	Chat            Chat     `json:"chat"`
	Text            string   `json:"text"`
	Caption         string   `json:"caption"`
	ReplyTo         *Message `json:"reply_to_message"`
}

// Chat identifies a chat.
type Chat struct {
	ID int64 `json:"id"`
}

// Update is one incoming event.
type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
}

// call invokes a Bot API method. The token never appears in returned errors.
func (b *Bot) call(ctx context.Context, method string, params, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.BaseURL+"/bot"+b.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return b.scrub(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return b.scrub(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return b.scrub(err)
	}
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("telegram %s: %s: %w", method, resp.Status, err)
	}
	if !r.OK {
		return &APIError{Code: r.ErrorCode, Description: r.Description, RetryAfter: r.Parameters.RetryAfter}
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(r.Result, result)
}

func (b *Bot) scrub(err error) error {
	if b.Token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), b.Token, "<token>"))
}

// CreateForumTopic creates a topic and returns its thread id.
func (b *Bot) CreateForumTopic(ctx context.Context, chatID int64, name string) (int64, error) {
	var r struct {
		ThreadID int64 `json:"message_thread_id"`
	}
	err := b.call(ctx, "createForumTopic", map[string]any{"chat_id": chatID, "name": name}, &r)
	return r.ThreadID, err
}

// SendMessage posts text to a topic; parseMode is "HTML" or "" for plain text. A rate limit
// is waited out once.
func (b *Bot) SendMessage(ctx context.Context, chatID, threadID int64, text, parseMode string) (int64, error) {
	params := map[string]any{
		"chat_id":              chatID,
		"message_thread_id":    threadID,
		"text":                 text,
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if parseMode != "" {
		params["parse_mode"] = parseMode
	}
	var m Message
	err := b.call(ctx, "sendMessage", params, &m)
	if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.RetryAfter > 0 {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(time.Duration(apiErr.RetryAfter) * time.Second):
		}
		err = b.call(ctx, "sendMessage", params, &m)
	}
	return m.MessageID, err
}

// GetUpdates long-polls for new messages. Passing offset confirms all earlier updates.
func (b *Bot) GetUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error) {
	var u []Update
	err := b.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         int(timeout.Seconds()),
		"allowed_updates": []string{"message"},
	}, &u)
	return u, err
}
