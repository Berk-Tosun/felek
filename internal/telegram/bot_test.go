package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Berk-Tosun/felek/internal/skill"
)

// fakeAPI is a scripted Bot API server.
type fakeAPI struct {
	mu        sync.Mutex
	calls     []call
	nextTopic int64
	nextMsg   int64
	// reject decides whether to fail a sendMessage call with a description.
	reject func(params map[string]any) string
}

type call struct {
	Method string
	Params map[string]any
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var params map[string]any
	json.NewDecoder(r.Body).Decode(&params)
	f.calls = append(f.calls, call{method, params})

	switch method {
	case "createForumTopic":
		f.nextTopic++
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_thread_id": 100 + f.nextTopic}})
	case "sendMessage":
		if f.reject != nil {
			if desc := f.reject(params); desc != "" {
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": desc})
				return
			}
		}
		f.nextMsg++
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": f.nextMsg}})
	case "getUpdates":
		w.Write([]byte(`{"ok":true,"result":[{"update_id":7,"message":{"message_id":3,"message_thread_id":101,"chat":{"id":-100},"text":"hi","reply_to_message":{"message_id":1}}}]}`))
	default:
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 404, "description": "Not Found"})
	}
}

func (f *fakeAPI) methods() []string {
	var m []string
	for _, c := range f.calls {
		m = append(m, c.Method)
	}
	return m
}

func setup(t *testing.T) (*fakeAPI, *Messenger, skill.Skill) {
	t.Helper()
	api := &fakeAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	bot := NewBot("123:SECRET")
	bot.BaseURL = srv.URL
	dir := filepath.Join(t.TempDir(), "concerts")
	os.MkdirAll(dir, 0o755)
	return api, &Messenger{Bot: bot, ChatID: -100}, skill.Skill{Name: "concerts", Dir: dir}
}

func TestDeliverCreatesTopicOnce(t *testing.T) {
	api, m, s := setup(t)
	ctx := context.Background()

	ids, err := m.Deliver(ctx, s, "**hello**")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != 1 {
		t.Errorf("ids = %v", ids)
	}
	if c, _ := s.Channel(); c.TopicID != 101 {
		t.Errorf("channel.yaml topic = %d, want 101", c.TopicID)
	}
	send := api.calls[1].Params
	if send["text"] != "<b>hello</b>" || send["parse_mode"] != "HTML" || send["message_thread_id"] != float64(101) {
		t.Errorf("send params = %v", send)
	}

	m.Deliver(ctx, s, "again")
	if got := strings.Join(api.methods(), ","); got != "createForumTopic,sendMessage,sendMessage" {
		t.Errorf("calls = %s", got)
	}
}

func TestDeliverFallsBackToPlain(t *testing.T) {
	api, m, s := setup(t)
	api.reject = func(p map[string]any) string {
		if p["parse_mode"] == "HTML" {
			return "Bad Request: can't parse entities"
		}
		return ""
	}
	ids, err := m.Deliver(context.Background(), s, "**hello**")
	if err != nil || len(ids) != 1 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	last := api.calls[len(api.calls)-1].Params
	if last["text"] != "**hello**" || last["parse_mode"] != nil {
		t.Errorf("fallback params = %v", last)
	}
}

func TestDeliverRecreatesDeletedTopic(t *testing.T) {
	api, m, s := setup(t)
	s.SetChannel(skill.Channel{TopicID: 55})
	api.reject = func(p map[string]any) string {
		if p["message_thread_id"] == float64(55) {
			return "Bad Request: message thread not found"
		}
		return ""
	}
	if _, err := m.Deliver(context.Background(), s, "hi"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Channel(); c.TopicID != 101 {
		t.Errorf("topic = %d, want recreated 101", c.TopicID)
	}
}

func TestDeliverSplitsLongText(t *testing.T) {
	_, m, s := setup(t)
	text := strings.Repeat("line of text that is reasonably long\n", 300)
	ids, err := m.Deliver(context.Background(), s, text)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) < 3 {
		t.Errorf("expected several messages, got %v", ids)
	}
}

func TestErrorsHideToken(t *testing.T) {
	bot := NewBot("123:SECRET")
	bot.BaseURL = "http://127.0.0.1:1"
	bot.HTTP.Timeout = time.Second
	_, err := bot.SendMessage(context.Background(), 1, 1, "x", "")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("err = %v", err)
	}
}

func TestGetUpdates(t *testing.T) {
	api, m, _ := setup(t)
	u, err := m.Bot.GetUpdates(context.Background(), 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(u) != 1 || u[0].Message.Text != "hi" || u[0].Message.ReplyTo.MessageID != 1 {
		t.Errorf("updates = %+v", u)
	}
	if api.calls[0].Params["offset"] != float64(5) {
		t.Errorf("params = %v", api.calls[0].Params)
	}
}
