// Package llm is a minimal client for OpenAI-compatible Chat Completions.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Message is one chat message.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is the model asking to call a tool.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool declares a function the model may call.
type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

// Function is a tool's name, description and JSON Schema parameters.
type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Usage is the token count of one call.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Client calls <BaseURL>/chat/completions.
type Client struct {
	BaseURL string
	Model   string
	APIKey  string
	HTTP    *http.Client
	// Backoff between attempts on 429/5xx and network errors; len(Backoff)+1 attempts in total.
	Backoff []time.Duration
}

// New returns a client with sensible timeouts and retries.
func New(baseURL, model, apiKey string) *Client {
	return &Client{
		BaseURL: strings.TrimSuffix(baseURL, "/"),
		Model:   model,
		APIKey:  apiKey,
		HTTP:    &http.Client{Timeout: 5 * time.Minute},
		Backoff: []time.Duration{2 * time.Second, 10 * time.Second},
	}
}

type request struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Tools    []Tool    `json:"tools,omitempty"`
}

type response struct {
	Choices []struct {
		Message Message `json:"message"`
	} `json:"choices"`
	Usage Usage     `json:"usage"`
	Error *apiError `json:"error"`
}

type apiError struct {
	Message string `json:"message"`
}

// Chat sends the conversation and returns the model's reply.
func (c *Client) Chat(ctx context.Context, msgs []Message, tools []Tool) (Message, Usage, error) {
	body, err := json.Marshal(request{Model: c.Model, Messages: msgs, Tools: tools})
	if err != nil {
		return Message{}, Usage{}, err
	}
	for attempt := 0; ; attempt++ {
		msg, usage, retry, err := c.do(ctx, body)
		if err == nil || !retry || attempt >= len(c.Backoff) {
			return msg, usage, err
		}
		select {
		case <-ctx.Done():
			return Message{}, Usage{}, ctx.Err()
		case <-time.After(c.Backoff[attempt]):
		}
	}
}

func (c *Client) do(ctx context.Context, body []byte) (msg Message, usage Usage, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Message{}, Usage{}, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Message{}, Usage{}, ctx.Err() == nil, fmt.Errorf("llm: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return Message{}, Usage{}, true, fmt.Errorf("llm: reading response: %w", err)
	}

	var r response
	jsonErr := json.Unmarshal(raw, &r)
	if resp.StatusCode != http.StatusOK {
		detail := strings.TrimSpace(string(raw))
		if jsonErr == nil && r.Error != nil {
			detail = r.Error.Message
		}
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return Message{}, Usage{}, retry, fmt.Errorf("llm: %s: %s", resp.Status, truncate(detail, 500))
	}
	if jsonErr != nil {
		return Message{}, Usage{}, false, fmt.Errorf("llm: decoding response: %w", jsonErr)
	}
	if r.Error != nil {
		return Message{}, Usage{}, false, fmt.Errorf("llm: %s", r.Error.Message)
	}
	if len(r.Choices) == 0 {
		return Message{}, Usage{}, false, fmt.Errorf("llm: response has no choices")
	}
	return r.Choices[0].Message, r.Usage, false, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
