package telegram

import (
	"strings"
	"testing"
)

func TestToHTML(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"plain escaped":     {"a < b & c > d", "a &lt; b &amp; c &gt; d"},
		"bold":              {"**Iron Maiden** live", "<b>Iron Maiden</b> live"},
		"bold underscores":  {"__big__", "<b>big</b>"},
		"italic star":       {"on *Friday*", "on <i>Friday</i>"},
		"italic underscore": {"on _Friday_.", "on <i>Friday</i>."},
		"snake_case kept":   {"my_var_name and a_b", "my_var_name and a_b"},
		"lone star":         {"5 * 3 = 15", "5 * 3 = 15"},
		"spaced stars":      {"a * b * c", "a * b * c"},
		"strike":            {"~~sold out~~", "<s>sold out</s>"},
		"code":              {"run `a<b && c`", "run <code>a&lt;b &amp;&amp; c</code>"},
		"code no markup":    {"`**x**`", "<code>**x**</code>"},
		"link":              {"[tickets](https://x.com/?a=1&b=\"2\")", `<a href="https://x.com/?a=1&amp;b=&quot;2&quot;">tickets</a>`},
		"link bold text":    {"[**go**](http://g)", `<a href="http://g"><b>go</b></a>`},
		"not a link":        {"[x] (y) [a](b c)", "[x] (y) [a](b c)"},
		"nested":            {"**bold _it_**", "<b>bold <i>it</i></b>"},
		"unclosed":          {"**open and `tick", "**open and `tick"},
		"heading":           {"## Concerts ##", "<b>Concerts</b>"},
		"bullets":           {"- one\n  * two\n+ three", "• one\n  • two\n• three"},
		"rule":              {"a\n---\nb", "a\n──────────\nb"},
		"quote":             {"> said\n> twice\nafter", "<blockquote>said\ntwice</blockquote>\nafter"},
		"long quote":        {"> a\n> b\n> c\n> d", "<blockquote expandable>a\nb\nc\nd</blockquote>"},
		"unicode":           {"**Çok güzel** ✓ _şarkı_", "<b>Çok güzel</b> ✓ <i>şarkı</i>"},
		"fence":             {"```go\nif a < b {\n**x**\n```\nafter", "<pre><code class=\"language-go\">if a &lt; b {\n**x**</code></pre>\nafter"},
		"fence no lang":     {"```\nx\n```", "<pre>x</pre>"},
		"fence bad lang":    {"```a\"b\nx\n```", "<pre>x</pre>"},
		"unclosed fence":    {"```\nx", "<pre>x</pre>"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := ToHTML(tc.in); got != tc.want {
				t.Errorf("ToHTML(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSplit(t *testing.T) {
	if got := Split("  short\n", 100); len(got) != 1 || got[0] != "short" {
		t.Errorf("short: %q", got)
	}

	lines := make([]string, 50)
	for i := range lines {
		lines[i] = strings.Repeat("x", 19)
	}
	md := strings.Join(lines, "\n")
	chunks := Split(md, 100)
	if strings.Join(chunks, "\n") != md {
		t.Error("split must not lose or alter text")
	}
	for _, c := range chunks {
		if len(c) > 100 {
			t.Errorf("chunk of %d bytes exceeds limit", len(c))
		}
	}

	t.Run("fence reopened", func(t *testing.T) {
		md := "intro\n```py\n" + strings.Repeat("print(1)\n", 30) + "```\nafter"
		chunks := Split(md, 100)
		if len(chunks) < 2 {
			t.Fatalf("expected several chunks, got %d", len(chunks))
		}
		for i, c := range chunks {
			if len(c) > 100 {
				t.Errorf("chunk %d: %d bytes", i, len(c))
			}
			if strings.Count(c, "```")%2 != 0 {
				t.Errorf("chunk %d has unbalanced fences:\n%s", i, c)
			}
		}
		if !strings.HasPrefix(chunks[1], "```py\n") {
			t.Errorf("second chunk should reopen the fence: %q", chunks[1])
		}
	})

	t.Run("long line cut at rune boundary", func(t *testing.T) {
		md := strings.Repeat("ş", 200) // 400 bytes
		chunks := Split(md, 100)
		for _, c := range chunks {
			if len(c) > 100 || !strings.HasPrefix(c, "ş") {
				t.Errorf("bad chunk %q", c)
			}
		}
		if strings.Join(chunks, "") != md {
			t.Error("text lost")
		}
	})
}
