package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChat(t *testing.T) {
	var got request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if a := r.Header.Get("Authorization"); a != "Bearer secret" {
			t.Errorf("auth = %q", a)
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{
			"choices":[{"message":{"role":"assistant","content":"Iron Maiden on Friday."}}],
			"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()

	c := New(srv.URL+"/v1/", "m1", "secret")
	msg, usage, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "Run."}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "m1" || len(got.Messages) != 1 {
		t.Errorf("request = %+v", got)
	}
	if msg != "Iron Maiden on Friday." {
		t.Errorf("message = %+v", msg)
	}
	if usage.TotalTokens != 15 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestChatRetries(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			http.Error(w, `{"error":{"message":"overloaded"}}`, http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "m", "")
	c.Backoff = []time.Duration{time.Millisecond, time.Millisecond}
	msg, _, err := c.Chat(context.Background(), nil)
	if err != nil || msg != "done" || calls != 3 {
		t.Errorf("msg=%+v err=%v calls=%d", msg, err, calls)
	}
}

func TestChatErrors(t *testing.T) {
	cases := map[string]struct {
		status    int
		body      string
		wantErr   string
		wantCalls int
	}{
		"client error not retried": {400, `{"error":{"message":"bad model"}}`, "bad model", 1},
		"server error retried":     {500, `oops`, "oops", 2},
		"no choices":               {200, `{"choices":[]}`, "no choices", 1},
		"error in 200 body":        {200, `{"error":{"message":"quota"}}`, "quota", 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := New(srv.URL, "m", "")
			c.Backoff = []time.Duration{time.Millisecond}
			_, _, err := c.Chat(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
			if calls != tc.wantCalls {
				t.Errorf("calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}
