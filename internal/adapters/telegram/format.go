package telegram

import (
	"html"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// textMax leaves headroom below Telegram's 4096-character message limit.
	// Telegram counts the text after entity parsing, so tags and escapes
	// cost nothing; the margin only absorbs rounding at chunk boundaries.
	textMax = 4096 - 64
	// defaultTopicName is used when a label is empty after trimming.
	defaultTopicName = "agent"
)

// chunk splits text into pieces of at most max UTF-16 code units, which is
// how Telegram measures message length (an emoji outside the BMP costs
// two). It prefers to cut at the last newline in the second half of a
// piece so lines stay whole; a newline that becomes a cut point is dropped
// rather than carried over. Runes are never split.
func chunk(text string, max int) []string {
	if text == "" {
		return nil
	}
	if max <= 0 {
		return []string{text}
	}
	var out []string
	rest := []rune(text)
	for {
		n := fitUTF16(rest, max)
		if n == len(rest) {
			return append(out, string(rest))
		}
		cut := n
		if nl := lastIndexRune(rest[:n], '\n'); nl > n/2 {
			cut = nl
		}
		out = append(out, string(rest[:cut]))
		rest = rest[cut:]
		if len(rest) > 0 && rest[0] == '\n' {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			return out
		}
	}
}

// fitUTF16 returns how many leading runes of rs fit into max UTF-16 code
// units, always at least one so a caller can make progress.
func fitUTF16(rs []rune, max int) int {
	units := 0
	for i, r := range rs {
		u := utf16.RuneLen(r)
		if u < 0 {
			u = 1
		}
		if units+u > max && i > 0 {
			return i
		}
		units += u
	}
	return len(rs)
}

func lastIndexRune(rs []rune, r rune) int {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == r {
			return i
		}
	}
	return -1
}

// renderPlain escapes a chunk for parse_mode HTML.
func renderPlain(part string) string {
	return html.EscapeString(part)
}

// renderCode wraps an escaped chunk in <pre> for terminal output.
func renderCode(part string) string {
	return "<pre>" + html.EscapeString(part) + "</pre>"
}

// truncateName trims a topic name to max UTF-16 code units (Telegram's
// unit for the 128-character topic limit) and substitutes defaultTopicName
// for an empty one.
func truncateName(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		s = defaultTopicName
	}
	r := []rune(s)
	if n := fitUTF16(r, max); n < len(r) {
		return string(r[:n])
	}
	return s
}

type htmlOpenTag struct {
	name string
	open string
}

// parseHTMLTag parses an HTML tag starting at s[0] == '<'. It returns the
// byte length of the tag, the lowercase tag name, whether it is a closing
// tag, and whether it is a valid tag token.
func parseHTMLTag(s string) (size int, name string, closing bool, ok bool) {
	end := strings.IndexByte(s, '>')
	if end < 2 {
		return 0, "", false, false
	}
	inner := s[1:end]
	if strings.HasPrefix(inner, "/") {
		closing = true
		inner = inner[1:]
	}
	fields := strings.Fields(inner)
	if len(fields) == 0 {
		return 0, "", false, false
	}
	name = strings.ToLower(strings.TrimSuffix(fields[0], "/"))
	if name == "" {
		return 0, "", false, false
	}
	return end + 1, name, closing, true
}

// parseHTMLEntity returns the byte length of an HTML entity starting at
// s[0] == '&' (e.g. "&amp;", "&#39;"), or 0 if it is not a valid entity.
func parseHTMLEntity(s string) int {
	end := strings.IndexByte(s, ';')
	if end < 2 || end > 16 {
		return 0
	}
	for i := 1; i < end; i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '#') {
			return 0
		}
	}
	return end + 1
}

func updateHTMLStack(stack []htmlOpenTag, raw, name string, closing bool) []htmlOpenTag {
	if !closing {
		return append(stack, htmlOpenTag{name: name, open: raw})
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].name == name {
			return append(stack[:i], stack[i+1:]...)
		}
	}
	return stack
}

func closeHTMLStack(b *strings.Builder, stack []htmlOpenTag) {
	for i := len(stack) - 1; i >= 0; i-- {
		b.WriteString("</")
		b.WriteString(stack[i].name)
		b.WriteByte('>')
	}
}

// truncateHTML trims Telegram HTML to at most max visible UTF-16 code units
// without cutting inside a tag or entity, and closes any tags left open.
func truncateHTML(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf16Len(s) <= max {
		return s
	}
	var b strings.Builder
	var stack []htmlOpenTag
	units := 0
	limit := max - 1 // reserve 1 unit for "…"
	truncated := false
	for i := 0; i < len(s); {
		if s[i] == '<' {
			if n, name, closing, ok := parseHTMLTag(s[i:]); ok {
				raw := s[i : i+n]
				b.WriteString(raw)
				stack = updateHTMLStack(stack, raw, name, closing)
				i += n
				continue
			}
		}
		if s[i] == '&' {
			if n := parseHTMLEntity(s[i:]); n > 0 {
				if units+1 > limit {
					truncated = true
					break
				}
				b.WriteString(s[i : i+n])
				units++
				i += n
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		u := utf16.RuneLen(r)
		if u < 0 {
			u = 1
		}
		if units+u > limit {
			truncated = true
			break
		}
		b.WriteString(s[i : i+size])
		units += u
		i += size
	}
	if !truncated {
		return s
	}
	b.WriteRune('…')
	closeHTMLStack(&b, stack)
	return b.String()
}

// chunkHTML splits Telegram HTML into parts of at most max visible UTF-16
// code units, closing any open tags at each seam and reopening them in the
// next part so no tag or entity is ever split across messages.
func chunkHTML(s string, max int) []string {
	if s == "" {
		return nil
	}
	if max <= 0 || utf16Len(s) <= max {
		return []string{s}
	}
	var parts []string
	var cur strings.Builder
	var stack []htmlOpenTag
	units := 0
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		closeHTMLStack(&cur, stack)
		parts = append(parts, cur.String())
		cur.Reset()
		for _, t := range stack {
			cur.WriteString(t.open)
		}
		units = 0
	}
	for i := 0; i < len(s); {
		if s[i] == '<' {
			if n, name, closing, ok := parseHTMLTag(s[i:]); ok {
				raw := s[i : i+n]
				cur.WriteString(raw)
				stack = updateHTMLStack(stack, raw, name, closing)
				i += n
				continue
			}
		}
		if s[i] == '&' {
			if n := parseHTMLEntity(s[i:]); n > 0 {
				if units+1 > max && units > 0 {
					flush()
				}
				cur.WriteString(s[i : i+n])
				units++
				i += n
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		u := utf16.RuneLen(r)
		if u < 0 {
			u = 1
		}
		if units+u > max && units > 0 {
			flush()
		}
		cur.WriteString(s[i : i+size])
		units += u
		i += size
	}
	if cur.Len() > 0 {
		closeHTMLStack(&cur, stack)
		parts = append(parts, cur.String())
	}
	return parts
}
