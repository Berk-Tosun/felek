package telegram

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// ToHTML converts common Markdown to the HTML subset Telegram accepts: bold, italic,
// strikethrough, inline code, code blocks, links, blockquotes (collapsed when longer than
// expandAfter lines). Headings become bold, list markers become bullets, everything else is
// escaped text. Output is always well-formed.
func ToHTML(md string) string {
	var (
		out      []string
		quote    []string
		pre      []string
		inFence  bool
		fenceLng string
	)
	flushQuote := func() {
		switch {
		case len(quote) > expandAfter:
			out = append(out, "<blockquote expandable>"+strings.Join(quote, "\n")+"</blockquote>")
		case len(quote) > 0:
			out = append(out, "<blockquote>"+strings.Join(quote, "\n")+"</blockquote>")
		}
		quote = nil
	}
	flushPre := func() {
		body := escape(strings.Join(pre, "\n"))
		if fenceLng != "" {
			out = append(out, `<pre><code class="language-`+fenceLng+`">`+body+"</code></pre>")
		} else {
			out = append(out, "<pre>"+body+"</pre>")
		}
		pre = nil
	}

	for line := range strings.SplitSeq(md, "\n") {
		if lang, ok := fence(line); ok {
			if inFence {
				flushPre()
			} else {
				flushQuote()
				fenceLng = lang
			}
			inFence = !inFence
			continue
		}
		if inFence {
			pre = append(pre, line)
			continue
		}
		if m := quoteRe.FindStringSubmatch(line); m != nil {
			quote = append(quote, inline(m[1]))
			continue
		}
		flushQuote()
		switch {
		case ruleRe.MatchString(line):
			out = append(out, "──────────")
		case headingRe.MatchString(line):
			m := headingRe.FindStringSubmatch(line)
			out = append(out, "<b>"+inline(m[1])+"</b>")
		case bulletRe.MatchString(line):
			m := bulletRe.FindStringSubmatch(line)
			out = append(out, m[1]+"• "+inline(m[2]))
		default:
			out = append(out, inline(line))
		}
	}
	if inFence {
		flushPre()
	}
	flushQuote()
	return strings.Join(out, "\n")
}

// expandAfter is how many lines a quote shows before Telegram collapses it.
const expandAfter = 3

var (
	quoteRe   = regexp.MustCompile(`^\s{0,3}>\s?(.*)$`)
	headingRe = regexp.MustCompile(`^\s{0,3}#{1,6}\s+(.*?)(?:\s+#+)?\s*$`)
	bulletRe  = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	ruleRe    = regexp.MustCompile(`^\s{0,3}(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$`)
	langRe    = regexp.MustCompile(`^[A-Za-z0-9_+#.-]+$`)
)

// fence reports whether line opens or closes a code block, and its language if valid.
func fence(line string) (lang string, ok bool) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "```") {
		return "", false
	}
	lang = strings.TrimSpace(t[3:])
	if !langRe.MatchString(lang) {
		lang = ""
	}
	return lang, true
}

// inline converts inline Markdown within one line.
func inline(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if n, html := inlineAt(s, i); n > 0 {
			b.WriteString(html)
			i += n
			continue
		}
		b.WriteString(escape(s[i : i+1]))
		i++
	}
	return b.String()
}

// inlineAt tries to parse a construct starting at s[i], returning bytes consumed and its HTML.
func inlineAt(s string, i int) (int, string) {
	rest := s[i:]
	switch {
	case rest[0] == '`':
		if j := strings.IndexByte(rest[1:], '`'); j > 0 {
			return j + 2, "<code>" + escape(rest[1:j+1]) + "</code>"
		}
	case rest[0] == '[':
		if n, html := link(rest); n > 0 {
			return n, html
		}
	case strings.HasPrefix(rest, "**"), strings.HasPrefix(rest, "__"):
		if n, inner := delimited(s, i, rest[:2]); n > 0 {
			return n, "<b>" + inline(inner) + "</b>"
		}
	case strings.HasPrefix(rest, "~~"):
		if n, inner := delimited(s, i, "~~"); n > 0 {
			return n, "<s>" + inline(inner) + "</s>"
		}
	case rest[0] == '*', rest[0] == '_':
		if n, inner := delimited(s, i, rest[:1]); n > 0 {
			return n, "<i>" + inline(inner) + "</i>"
		}
	}
	return 0, ""
}

// delimited matches delim + inner + delim at s[i]. Inner must not start or end with a space;
// underscores must sit on word boundaries so snake_case stays literal.
func delimited(s string, i int, delim string) (int, string) {
	rest := s[i+len(delim):]
	j := strings.Index(rest, delim)
	if j <= 0 {
		return 0, ""
	}
	inner := rest[:j]
	if strings.HasPrefix(inner, " ") || strings.HasSuffix(inner, " ") {
		return 0, ""
	}
	end := i + len(delim) + j + len(delim)
	if delim[0] == '_' && (wordBefore(s, i) || wordAfter(s, end)) {
		return 0, ""
	}
	return end - i, inner
}

func link(s string) (int, string) {
	close := strings.Index(s, "](")
	if close < 1 {
		return 0, ""
	}
	end := strings.IndexByte(s[close+2:], ')')
	if end < 1 {
		return 0, ""
	}
	url := s[close+2 : close+2+end]
	if strings.ContainsAny(url, " \t") {
		return 0, ""
	}
	return close + 2 + end + 1, `<a href="` + escapeAttr(url) + `">` + inline(s[1:close]) + "</a>"
}

func wordBefore(s string, i int) bool {
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return i > 0 && isWord(r)
}

func wordAfter(s string, i int) bool {
	r, _ := utf8.DecodeRuneInString(s[i:])
	return i < len(s) && isWord(r)
}

func isWord(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= utf8.RuneSelf
}

var (
	htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

func escape(s string) string     { return htmlEscaper.Replace(s) }
func escapeAttr(s string) string { return attrEscaper.Replace(s) }

// Split cuts Markdown into chunks of at most limit bytes on line boundaries. A code block cut
// in two is closed at the end of one chunk and reopened at the start of the next.
func Split(md string, limit int) []string {
	md = strings.TrimSpace(md)
	if len(md) <= limit {
		return []string{md}
	}
	var (
		chunks []string
		cur    strings.Builder
		open   string // the fence line of an open code block
	)
	const closing = "\n```"
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		chunk := strings.TrimRight(cur.String(), "\n")
		if open != "" {
			chunk += closing
		}
		chunks = append(chunks, chunk)
		cur.Reset()
		if open != "" {
			cur.WriteString(open + "\n")
		}
	}
	for line := range strings.SplitSeq(md, "\n") {
		for _, part := range hardWrap(line, limit/2) {
			if cur.Len()+len(part)+1+len(closing) > limit {
				flush()
			}
			cur.WriteString(part + "\n")
		}
		if _, ok := fence(line); ok {
			if open == "" {
				open = strings.TrimSpace(line)
			} else {
				open = ""
			}
		}
	}
	open = ""
	flush()
	return chunks
}

// hardWrap cuts a line longer than n bytes at rune boundaries.
func hardWrap(line string, n int) []string {
	var parts []string
	for len(line) > n {
		cut := n
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		parts = append(parts, line[:cut])
		line = line[cut:]
	}
	return append(parts, line)
}
