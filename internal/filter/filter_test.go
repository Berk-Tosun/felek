package filter

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	items, err := Parse(`{"title": "beşiktaş", "url": "https://x/1", "text": "preview", "body": "full"}` + "\n\n" + `{"title": "büyü"}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Title != "beşiktaş" || items[0].URL != "https://x/1" || items[0].Text != "preview" || items[1].Title != "büyü" {
		t.Errorf("items = %+v", items)
	}
	if !strings.Contains(items[0].Raw, `"body": "full"`) {
		t.Errorf("extra fields must reach the model: %q", items[0].Raw)
	}
	if items, err := Parse("\n"); err != nil || len(items) != 0 {
		t.Errorf("empty: %v, %v", items, err)
	}
	for name, in := range map[string]string{
		"not json": `{"title": "a"}` + "\nnot json",
		"no title": `{"url": "https://x"}`,
		"array":    `[{"title": "a"}]`,
	} {
		if _, err := Parse(in); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestPrompt(t *testing.T) {
	items, _ := Parse(`{"title": "a"}` + "\n" + `{"title": "b"}`)
	want := "<items>\n<item n=\"1\">{\"title\": \"a\"}</item>\n<item n=\"2\">{\"title\": \"b\"}</item>\n</items>\n"
	if got := Prompt(items); got != want {
		t.Errorf("got %q", got)
	}
}

func TestParseVerdicts(t *testing.T) {
	reply := "```json\n[{\"n\": 2, \"keep\": false, \"reason\": \"football\\n nostalgia\"}, {\"n\": 1, \"keep\": true, \"reason\": \"funny\"}]\n```"
	vs, err := ParseVerdicts(reply, 2)
	if err != nil {
		t.Fatal(err)
	}
	if vs[0] != (Verdict{1, true, "funny"}) || vs[1] != (Verdict{2, false, "football nostalgia"}) {
		t.Errorf("verdicts = %+v", vs)
	}
	for name, in := range map[string]string{
		"no array":  "All funny!",
		"bad json":  `[{"n": 1, "keep": maybe}]`,
		"missing":   `[{"n": 1, "keep": true}]`,
		"twice":     `[{"n": 1, "keep": true}, {"n": 1, "keep": false}]`,
		"too large": `[{"n": 1, "keep": true}, {"n": 2, "keep": true}, {"n": 3, "keep": true}]`,
	} {
		if _, err := ParseVerdicts(in, 2); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestRender(t *testing.T) {
	items := []Item{
		{Title: "beşiktaş", URL: "https://x/1", Text: "barcelona…"},
		{Title: "üst  komşu\n", URL: "https://x/2", Text: "  koşan çocuk\n"},
		{Title: "büyü"},
	}
	got := Render(items, []Verdict{{1, false, "football nostalgia"}, {2, true, "funny"}, {3, false, ""}})
	want := "#2 **üst komşu**\nhttps://x/2\nkoşan çocuk\n\n> skipped\n> #1 beşiktaş · football nostalgia\n> #3 büyü"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}

	got = Render(items[:1], []Verdict{{1, false, "nostalgia"}})
	if want := NothingKept + "\n\n> skipped\n> #1 beşiktaş · nostalgia"; got != want {
		t.Errorf("nothing kept: %q", got)
	}
	if got := Render(nil, nil); got != NothingKept {
		t.Errorf("no items: %q", got)
	}
}

func TestLabels(t *testing.T) {
	feedback := "## 2026-10-15 09:00\n+12, great use of words, witty!\n-4\nthe rest were fine\n- a bullet\n+#7: close call\n\n## 2026-10-15 10:00\n-12 on second thought, no\n+0 ignored\n"
	got := Labels(feedback)
	want := map[int]Label{
		12: {12, false, "on second thought, no"},
		4:  {4, false, ""},
		7:  {7, true, "close call"},
	}
	if len(got) != len(want) {
		t.Fatalf("labels = %+v", got)
	}
	for n, l := range want {
		if got[n] != l {
			t.Errorf("label %d = %+v, want %+v", n, got[n], l)
		}
	}
}

func TestMatrix(t *testing.T) {
	var m Matrix
	if got := m.String(); got != "P - R - (TP 0 FP 0 FN 0 TN 0)" {
		t.Errorf("empty: %q", got)
	}
	vs := []Verdict{{1, true, ""}, {2, true, ""}, {3, false, ""}, {4, false, ""}, {5, false, ""}}
	m.Add(vs, map[int]Label{2: {N: 2, Keep: false}, 3: {N: 3, Keep: true}, 4: {N: 4, Keep: false}, 9: {N: 9, Keep: true}}, true)
	m.Add(vs[:1], nil, true)
	if m != (Matrix{TP: 2, FP: 1, FN: 1, TN: 2}) {
		t.Errorf("matrix = %+v", m)
	}
	if got := m.String(); got != "P 0.67 R 0.67 (TP 2 FP 1 FN 1 TN 2)" {
		t.Errorf("string = %q", got)
	}

	// A silent run: only labeled Verdicts count, the rest were never seen.
	m.Add(vs[2:], map[int]Label{3: {N: 3, Keep: true}}, false)
	if m != (Matrix{TP: 2, FP: 1, FN: 2, TN: 2, Unreviewed: 2}) {
		t.Errorf("after silent run: matrix = %+v", m)
	}
	if got := m.String(); got != "P 0.67 R 0.50 (TP 2 FP 1 FN 2 TN 2) unreviewed 2" {
		t.Errorf("after silent run: string = %q", got)
	}
}
