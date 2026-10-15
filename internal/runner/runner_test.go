package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Berk-Tosun/felek/internal/config"
	"github.com/Berk-Tosun/felek/internal/filter"
	"github.com/Berk-Tosun/felek/internal/llm"
	"github.com/Berk-Tosun/felek/internal/skill"
)

type fakeLLM struct {
	reply  string
	err    error
	calls  int
	system string
}

func (f *fakeLLM) Chat(_ context.Context, msgs []llm.Message) (string, llm.Usage, error) {
	f.calls++
	f.system = msgs[0].Content
	if f.err != nil {
		return "", llm.Usage{}, f.err
	}
	return f.reply, llm.Usage{PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10}, nil
}

type fakeMessenger struct {
	sent []string
	err  error
}

func (f *fakeMessenger) Deliver(_ context.Context, _ skill.Skill, text string) ([]int64, error) {
	f.sent = append(f.sent, text)
	if f.err != nil {
		return nil, f.err
	}
	return []int64{int64(len(f.sent))}, nil
}

func setup(t *testing.T, skillConfig string) (*Runner, *fakeLLM, *fakeMessenger, skill.Skill) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "concerts")
	os.MkdirAll(filepath.Join(dir, "felek"), 0o755)
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Find rock concerts.\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "felek", "config.yaml"), []byte(skillConfig), 0o644)
	llmFake, msg := &fakeLLM{}, &fakeMessenger{}
	r := &Runner{
		Global:     &config.Global{LLM: config.LLM{Model: "test-model"}, Telegram: config.Telegram{TokenEnv: "T", ChatID: -100}},
		LLM:        llmFake,
		Messengers: map[string]Messenger{config.OutputTelegram: msg},
		Now:        func() time.Time { return time.Date(2026, 9, 25, 8, 0, 0, 0, time.UTC) },
	}
	return r, llmFake, msg, skill.Skill{Name: "concerts", Dir: dir}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunOK(t *testing.T) {
	r, l, m, s := setup(t, "scripts: [\"echo key=$FELEK_TEST_KEY\", \"echo noise >&2\", \"true\"]\ncontext: [datetime]\nenv: [FELEK_TEST_KEY]\n")
	t.Setenv("FELEK_TEST_KEY", "sk-supersecret")
	l.reply = "Iron Maiden on Friday. Your key is sk-supersecret"

	run, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if run.Name() != "20260925-0800" {
		t.Errorf("run = %s", run.Name())
	}

	want := "Iron Maiden on Friday. Your key is [REDACTED:FELEK_TEST_KEY]"
	if got := read(t, filepath.Join(run.Dir, "output.md")); got != want {
		t.Errorf("output.md = %q", got)
	}
	if len(m.sent) != 1 || m.sent[0] != want {
		t.Errorf("delivered = %q", m.sent)
	}

	for _, s := range []string{
		`<script-output command="echo key=$FELEK_TEST_KEY">` + "\nkey=[REDACTED:FELEK_TEST_KEY]\n</script-output>",
		`<script-output command="echo noise >&2">` + "\n(no output)\n</script-output>",
	} {
		if !strings.Contains(l.system, s) {
			t.Errorf("prompt lacks %q:\n%s", s, l.system)
		}
	}
	if strings.Contains(l.system, "\nnoise\n") {
		t.Error("stderr must not reach the prompt")
	}

	log := read(t, run.LogPath())
	if strings.Contains(log, "sk-supersecret") {
		t.Error("run.log leaks the secret")
	}
	for _, s := range []string{"Find rock concerts.", "Current date and time: Friday, 25 September 2026, 08:00 UTC", FinalLine, "key=[REDACTED:FELEK_TEST_KEY]", "=== stderr ===\nnoise"} {
		if !strings.Contains(log, s) {
			t.Errorf("run.log lacks %q", s)
		}
	}

	onDisk, _ := run.Record()
	for _, r := range []skill.Record{rec, onDisk} {
		if r.Status != skill.StatusOK || r.Trigger != TriggerManual || r.Model != "test-model" || r.Sandbox ||
			r.Usage.TotalTokens != 10 || len(r.Messages) != 1 || r.Finished.IsZero() {
			t.Errorf("record = %+v", r)
		}
	}
}

func TestRunFailures(t *testing.T) {
	cases := map[string]struct {
		config  string
		llmErr  error
		env     bool
		noCall  bool
		wantErr string
	}{
		"llm error":       {config: "{}", llmErr: errors.New("llm: 401 Unauthorized"), wantErr: "401 Unauthorized"},
		"missing env":     {config: "env: [FELEK_UNSET_VAR_X]", noCall: true, wantErr: "env not set: FELEK_UNSET_VAR_X"},
		"empty reply":     {config: "{}", wantErr: "empty message"},
		"secret in error": {config: "env: [FELEK_TEST_KEY]", env: true, llmErr: errors.New("bad key sk-abc"), wantErr: "bad key [REDACTED:FELEK_TEST_KEY]"},
		"script exits":    {config: `scripts: ["echo ok", "echo site down >&2; exit 3"]`, noCall: true, wantErr: `script "echo site down >&2; exit 3" exited 3: site down`},
		"script too big":  {config: `scripts: ["head -c 140000 /dev/zero"]`, noCall: true, wantErr: "wrote more than 128 KB"},
		"own max output":  {config: "max_output_kb: 1\nscripts: [\"head -c 2000 /dev/zero\"]", noCall: true, wantErr: "wrote more than 1 KB"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, l, m, s := setup(t, tc.config)
			if tc.env {
				t.Setenv("FELEK_TEST_KEY", "sk-abc")
			}
			l.err, l.reply = tc.llmErr, " "
			run, rec, err := r.Run(context.Background(), s, TriggerSchedule)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Status != skill.StatusFailed || !strings.Contains(rec.Error, tc.wantErr) {
				t.Errorf("record = %+v, want error containing %q", rec, tc.wantErr)
			}
			msg := "❌ concerts failed: "
			if len(m.sent) != 1 || !strings.HasPrefix(m.sent[0], msg) || !strings.Contains(m.sent[0], tc.wantErr) {
				t.Errorf("delivered = %q", m.sent)
			}
			if got := read(t, filepath.Join(run.Dir, "output.md")); got != m.sent[0] {
				t.Errorf("output.md %q differs from delivered %q", got, m.sent[0])
			}
			if tc.noCall && l.calls != 0 {
				t.Error("the LLM must not be called")
			}
		})
	}
}

func TestRunDeliveryError(t *testing.T) {
	r, l, m, s := setup(t, "{}")
	l.reply = "hi"
	m.err = errors.New("network down")
	run, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != skill.StatusOK || rec.DeliveryError != "network down" {
		t.Errorf("record = %+v", rec)
	}
	if read(t, filepath.Join(run.Dir, "output.md")) != "hi" {
		t.Error("output.md must still hold the output")
	}
}

func TestRunRefusesInvalidConfigAndConcurrentRun(t *testing.T) {
	r, _, m, s := setup(t, "context: [weather]")
	if _, _, err := r.Run(context.Background(), s, TriggerManual); err == nil {
		t.Error("invalid config must refuse to start")
	}

	r, _, m, s = setup(t, "{}")
	unlock, _ := s.Lock()
	defer unlock()
	if _, _, err := r.Run(context.Background(), s, TriggerManual); !errors.Is(err, skill.ErrBusy) {
		t.Errorf("err = %v, want ErrBusy", err)
	}
	if len(m.sent) != 0 {
		t.Error("a refused run must not deliver")
	}
	if runs, _ := s.Runs(); len(runs) != 0 {
		t.Error("a refused run must not create a folder")
	}
}

func TestRunInterrupted(t *testing.T) {
	r, l, m, s := setup(t, "{}")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.err = context.Canceled
	_, rec, _ := r.Run(ctx, s, TriggerSchedule)
	if rec.Error != "interrupted (felek stopped)" || len(m.sent) != 1 {
		t.Errorf("record=%+v sent=%q", rec, m.sent)
	}
}

func TestPrompt(t *testing.T) {
	now := time.Date(2026, 9, 25, 8, 0, 0, 0, time.FixedZone("CEST", 2*3600))
	got := Prompt("  Do it.\n", []string{"datetime"}, now, []Script{{Command: "python scraper.py", Stdout: "Iron Maiden, Paris\n"}})
	want := "Do it.\n\n---\nCurrent date and time: Friday, 25 September 2026, 08:00 CEST (UTC+02:00)\n" +
		"<script-output command=\"python scraper.py\">\nIron Maiden, Paris\n</script-output>\n" + FinalLine + "\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if got := Prompt("Do it.", nil, now, nil); got != "Do it.\n\n---\n"+FinalLine+"\n" {
		t.Errorf("no context: %q", got)
	}
}

func TestRunFilter(t *testing.T) {
	r, l, m, s := setup(t, "type: filter\nscripts: [\"echo context line\", \"cat items.jsonl\"]\n")
	os.WriteFile(filepath.Join(s.Dir, "items.jsonl"), []byte(`{"title": "Iron Maiden", "url": "https://x/1", "text": "Friday, Paris", "genre": "metal"}
{"title": "Celine Dion", "url": "https://x/2"}
`), 0o644)
	l.reply = "```json\n[{\"n\": 1, \"keep\": true, \"reason\": \"rock\"}, {\"n\": 2, \"keep\": false, \"reason\": \"pop\"}]\n```"

	run, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil || rec.Status != skill.StatusOK {
		t.Fatalf("got %+v, %v", rec, err)
	}
	want := "#1 **Iron Maiden**\nhttps://x/1\nFriday, Paris\n\n> skipped\n> #2 Celine Dion · pop"
	if len(m.sent) != 1 || m.sent[0] != want {
		t.Errorf("delivered = %q", m.sent)
	}
	for _, s := range []string{`<script-output command="echo context line">`, `<item n="1">{"title": "Iron Maiden", "url": "https://x/1", "text": "Friday, Paris", "genre": "metal"}</item>`, filter.Instruction} {
		if !strings.Contains(l.system, s) {
			t.Errorf("prompt lacks %q:\n%s", s, l.system)
		}
	}
	if strings.Contains(l.system, "cat items.jsonl") || strings.Contains(l.system, FinalLine) {
		t.Errorf("the items script is given as items, without the usual final line:\n%s", l.system)
	}
	items, ok, err := run.Items()
	if !ok || err != nil || len(items) != 2 || items[0] != (skill.Item{N: 1, Title: "Iron Maiden", URL: "https://x/1", Keep: true, Reason: "rock"}) || items[1].Keep {
		t.Errorf("items.yaml = %+v, %v, %v", items, ok, err)
	}
}

func TestRunFilterFailures(t *testing.T) {
	cases := map[string]struct {
		items, reply, wantErr string
	}{
		"bad item":     {items: "not json", wantErr: `script "cat items.jsonl": line 1: not a JSON object`},
		"no verdicts":  {items: `{"title": "a"}`, reply: "All good!", wantErr: "no JSON array"},
		"item missing": {items: "{\"title\": \"a\"}\n{\"title\": \"b\"}", reply: `[{"n": 1, "keep": true}]`, wantErr: "did not judge item 2"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, l, m, s := setup(t, "type: filter\nscripts: [cat items.jsonl]\n")
			os.WriteFile(filepath.Join(s.Dir, "items.jsonl"), []byte(tc.items), 0o644)
			l.reply = tc.reply
			run, rec, err := r.Run(context.Background(), s, TriggerManual)
			if err != nil || rec.Status != skill.StatusFailed || !strings.Contains(rec.Error, tc.wantErr) || len(m.sent) != 1 {
				t.Errorf("got %+v, %v, sent %q; want error containing %q", rec, err, m.sent, tc.wantErr)
			}
			if _, ok, _ := run.Items(); ok {
				t.Error("a failed run must not write items.yaml")
			}
		})
	}
}

func TestRunFilterNoItems(t *testing.T) {
	r, l, m, s := setup(t, "type: filter\nscripts: [true]\n")
	_, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil || rec.Status != skill.StatusOK || l.calls != 0 || len(m.sent) != 1 || m.sent[0] != filter.NothingKept {
		t.Errorf("got %+v, %v, %d calls, sent %q", rec, err, l.calls, m.sent)
	}
}

func TestRunQuiet(t *testing.T) {
	r, l, m, s := setup(t, "quiet: true\n")
	l.reply = "  \n"
	run, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil || rec.Status != skill.StatusOK || !rec.Silent || len(m.sent) != 0 || rec.Messages != nil {
		t.Errorf("empty reply: got %+v, %v, sent %q", rec, err, m.sent)
	}
	if !strings.Contains(l.system, FinalLine+"\n"+QuietLine+"\n") {
		t.Errorf("prompt lacks the quiet line:\n%s", l.system)
	}
	if onDisk, _ := run.Record(); !onDisk.Silent {
		t.Error("run.yaml must record silent")
	}

	l.reply = "Iron Maiden on Friday."
	_, rec, _ = r.Run(context.Background(), s, TriggerManual)
	if rec.Silent || len(m.sent) != 1 {
		t.Errorf("a reply is sent: %+v, sent %q", rec, m.sent)
	}

	l.err = errors.New("llm: 500")
	_, rec, _ = r.Run(context.Background(), s, TriggerManual)
	if rec.Silent || len(m.sent) != 2 || !strings.HasPrefix(m.sent[1], "❌") {
		t.Errorf("a failure is always sent: %+v, sent %q", rec, m.sent)
	}
}

func TestRunFilterQuiet(t *testing.T) {
	r, l, m, s := setup(t, "type: filter\nquiet: true\nscripts: [cat items.jsonl]\n")
	os.WriteFile(filepath.Join(s.Dir, "items.jsonl"), []byte(`{"title": "Celine Dion"}`), 0o644)
	l.reply = `[{"n": 1, "keep": false, "reason": "pop"}]`
	run, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil || !rec.Silent || len(m.sent) != 0 {
		t.Errorf("nothing kept: got %+v, %v, sent %q", rec, err, m.sent)
	}
	if got := read(t, filepath.Join(run.Dir, "output.md")); !strings.Contains(got, "#1 Celine Dion · pop") {
		t.Errorf("output.md must keep the skipped list for labels: %q", got)
	}

	l.reply = `[{"n": 1, "keep": true, "reason": "covers AC/DC"}]`
	if _, rec, _ = r.Run(context.Background(), s, TriggerManual); rec.Silent || len(m.sent) != 1 {
		t.Errorf("kept: got %+v, sent %q", rec, m.sent)
	}
}

func TestConsoleOutput(t *testing.T) {
	r, llmFake, msg, s := setup(t, "output: console\n")
	llmFake.reply = "Two concerts."
	var out strings.Builder
	r.Messengers[config.OutputConsole] = Console{W: &out}
	_, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "Two concerts.\n" || len(msg.sent) != 0 || rec.Status != skill.StatusOK || rec.Messages != nil {
		t.Errorf("console got %q, telegram got %v, record %+v", out.String(), msg.sent, rec)
	}
}

func TestWebscraper(t *testing.T) {
	r, llmFake, _, s := setup(t, "webscraper: {headers: {X-Format: html, X-Drop: ''}}\nnetwork: true\nscripts: ['printf \"%s|%s\" \"$FELEK_WEBSCRAPER_URL\" \"$FELEK_WEBSCRAPER_HEADERS\"']\n")
	r.Global.Webscraper = config.Webscraper{
		URL:       "https://r.example/{url}?key={api_key}",
		APIKeyEnv: "FELEK_TEST_SCRAPER_KEY",
		Headers:   map[string]string{"X-Format": "markdown", "X-Drop": "x", "Authorization": "Bearer {api_key}"},
	}
	llmFake.reply = "ok"

	_, rec, err := r.Run(context.Background(), s, TriggerManual)
	if err != nil || rec.Status != skill.StatusFailed || !strings.Contains(rec.Error, "FELEK_TEST_SCRAPER_KEY is not set") {
		t.Fatalf("missing key: %+v, %v", rec, err)
	}

	t.Setenv("FELEK_TEST_SCRAPER_KEY", "sk-scrape")
	_, rec, err = r.Run(context.Background(), s, TriggerManual)
	if err != nil || rec.Status != skill.StatusOK {
		t.Fatalf("got %+v, %v", rec, err)
	}
	want := "https://r.example/{url}?key=[REDACTED:FELEK_TEST_SCRAPER_KEY]|Authorization: Bearer [REDACTED:FELEK_TEST_SCRAPER_KEY]\nX-Format: html"
	if !strings.Contains(llmFake.system, want) {
		t.Errorf("prompt lacks %q:\n%s", want, llmFake.system)
	}
}
