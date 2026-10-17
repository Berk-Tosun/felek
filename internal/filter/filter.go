// Package filter is the filter Skill type: a script lists Items, the model keeps or skips
// each one, felek renders the Output, and Labels in Feedback correct single Verdicts. Kept and
// skipped Items with their Labels make each run's confusion matrix.
package filter

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Instruction replaces the usual final line of the prompt for a filter skill.
const Instruction = `Judge every item above by the instructions. Reply with only a JSON array, one object per item, in order, each reason before its decision:
[{"n": 1, "reason": "<a few words>", "keep": true}, ...]
No other text.`

// NothingKept is the Output's first line when the model keeps no Item.
const NothingKept = "Nothing kept."

// Item is one line of the last script's stdout: a JSON object with a title, an optional url
// and the text delivered if it is kept. Any other fields are for the model only.
type Item struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
	Raw   string `json:"-"` // the line as the script printed it, given to the model
}

// Parse reads one Item per non-empty line. Its handle is its position, starting at 1.
func Parse(stdout string) ([]Item, error) {
	var items []Item
	for i, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var it Item
		if err := json.Unmarshal([]byte(line), &it); err != nil {
			return nil, fmt.Errorf("line %d: not a JSON object: %w", i+1, err)
		}
		if strings.TrimSpace(it.Title) == "" {
			return nil, fmt.Errorf("line %d: item has no title", i+1)
		}
		it.Raw = line
		items = append(items, it)
	}
	return items, nil
}

// Prompt lists the Items for the model, each tagged with its handle.
func Prompt(items []Item) string {
	var b strings.Builder
	b.WriteString("<items>\n")
	for i, it := range items {
		fmt.Fprintf(&b, "<item n=\"%d\">%s</item>\n", i+1, it.Raw)
	}
	b.WriteString("</items>\n")
	return b.String()
}

// Verdict is the model's decision on one Item.
type Verdict struct {
	N      int    `json:"n" yaml:"n"`
	Keep   bool   `json:"keep" yaml:"keep"`
	Reason string `json:"reason" yaml:"reason"`
}

// ParseVerdicts reads the model's reply: a JSON array with exactly one Verdict per Item, in
// handle order. A code fence or text around the array is tolerated.
func ParseVerdicts(reply string, n int) ([]Verdict, error) {
	start, end := strings.IndexByte(reply, '['), strings.LastIndexByte(reply, ']')
	if start < 0 || end < start {
		return nil, errors.New("the model's reply has no JSON array of verdicts")
	}
	var vs []Verdict
	if err := json.Unmarshal([]byte(reply[start:end+1]), &vs); err != nil {
		return nil, fmt.Errorf("the model's verdicts are not valid JSON: %w", err)
	}
	byN := make([]*Verdict, n+1)
	for i := range vs {
		v := &vs[i]
		if v.N < 1 || v.N > n {
			return nil, fmt.Errorf("the model judged item %d; there are %d", v.N, n)
		}
		if byN[v.N] != nil {
			return nil, fmt.Errorf("the model judged item %d twice", v.N)
		}
		byN[v.N] = v
	}
	out := make([]Verdict, n)
	for i := 1; i <= n; i++ {
		if byN[i] == nil {
			return nil, fmt.Errorf("the model did not judge item %d", i)
		}
		out[i-1] = *byN[i]
		out[i-1].Reason = strings.Join(strings.Fields(out[i-1].Reason), " ")
	}
	return out, nil
}

// Render is the Output: each kept Item in full, then the skipped ones, one line each, in a
// quote (collapsed in Telegram).
func Render(items []Item, vs []Verdict) string {
	var kept, skipped []string
	for i, it := range items {
		title := oneLine(it.Title)
		if vs[i].Keep {
			block := fmt.Sprintf("#%d **%s**", i+1, title)
			if it.URL != "" {
				block += "\n" + it.URL
			}
			if t := strings.TrimSpace(it.Text); t != "" {
				block += "\n" + t
			}
			kept = append(kept, block)
		} else {
			line := fmt.Sprintf("> #%d %s", i+1, title)
			if vs[i].Reason != "" {
				line += " · " + vs[i].Reason
			}
			skipped = append(skipped, line)
		}
	}
	if len(kept) == 0 {
		kept = []string{NothingKept}
	}
	out := strings.Join(kept, "\n\n")
	if len(skipped) > 0 {
		out += "\n\n> skipped\n" + strings.Join(skipped, "\n")
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Label is the user's correction of one Item in Feedback: a line starting with +12 (should be
// kept) or -4 (should be skipped), optionally followed by a note.
type Label struct {
	N    int
	Keep bool
	Note string
}

var labelRe = regexp.MustCompile(`^\s*([+-])#?(\d+)\b[\s,:;.-]*(.*)$`)

// Labels reads the Labels in feedback.md, by handle; a later Label of an Item wins.
func Labels(feedback string) map[int]Label {
	labels := map[int]Label{}
	for line := range strings.SplitSeq(feedback, "\n") {
		m := labelRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil || n < 1 {
			continue
		}
		labels[n] = Label{N: n, Keep: m[1] == "+", Note: strings.TrimSpace(m[3])}
	}
	return labels
}

// Matrix counts Verdicts against the truth: an Item's Label, or the Verdict itself when the
// user saw it and said nothing (silence is agreement). An unlabeled Verdict of a run the user
// never saw (silent, no Feedback) is Unseen, not counted as correct.
type Matrix struct {
	TP, FP, FN, TN int
	Unseen         int
}

// Add counts one run's Verdicts and Labels; seen is false for a silent run without Feedback.
// Labels of handles the run doesn't have are ignored.
func (m *Matrix) Add(vs []Verdict, labels map[int]Label, seen bool) {
	for _, v := range vs {
		truth := v.Keep
		if l, ok := labels[v.N]; ok {
			truth = l.Keep
		} else if !seen {
			m.Unseen++
			continue
		}
		switch {
		case v.Keep && truth:
			m.TP++
		case v.Keep:
			m.FP++
		case truth:
			m.FN++
		default:
			m.TN++
		}
	}
}

// Merge adds o's counts to m.
func (m *Matrix) Merge(o Matrix) {
	m.TP, m.FP, m.FN, m.TN, m.Unseen = m.TP+o.TP, m.FP+o.FP, m.FN+o.FN, m.TN+o.TN, m.Unseen+o.Unseen
}

// String is "P 0.80 R 0.67 (TP 8 FP 2 FN 4 TN 30)", then " unseen 12" if any; a ratio
// with nothing to divide is "-".
func (m Matrix) String() string {
	s := fmt.Sprintf("P %s R %s (TP %d FP %d FN %d TN %d)", ratio(m.TP, m.TP+m.FP), ratio(m.TP, m.TP+m.FN), m.TP, m.FP, m.FN, m.TN)
	if m.Unseen > 0 {
		s += fmt.Sprintf(" unseen %d", m.Unseen)
	}
	return s
}

func ratio(a, b int) string {
	if b == 0 {
		return "-"
	}
	return strconv.FormatFloat(float64(a)/float64(b), 'f', 2, 64)
}
