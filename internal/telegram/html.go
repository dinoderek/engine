package telegram

import (
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

// MessageLimit is the most characters a message shows, as Telegram counts
// them (UTF-16 code units of the text after its tags are parsed). Telegram
// itself accepts 4096; the rest is room for an answer's status.
const MessageLimit = 4000

// section is one line or paragraph of a message: plain text inside the
// template's tags. Only text is ever escaped or cut, so a cut never leaves a
// tag open. sep comes before it (no sep for a message's first section).
// open and close are HTML from the template, any value in them escaped.
// Code text keeps its backticks; other text shows a backtick span as code.
type section struct {
	sep, open, text, close string
	code                   bool
}

func (s section) html() string {
	body := html.EscapeString(s.text)
	if !s.code {
		body = codeSpans(body)
	}
	return s.sep + s.open + body + s.close
}

// join renders sections in order.
func join(sections []section) string {
	var b strings.Builder
	for _, s := range sections {
		b.WriteString(s.html())
	}
	return b.String()
}

// codeSpans turns each pair of backticks in escaped text into a code tag;
// an unpaired backtick stays as it is.
func codeSpans(escaped string) string {
	spans := strings.Split(escaped, "`")
	if len(spans) < 3 {
		return escaped
	}
	var b strings.Builder
	for i, span := range spans {
		switch {
		case i == 0:
		case i%2 == 1 && i < len(spans)-1:
			b.WriteString("<code>")
		case i%2 == 0:
			b.WriteString("</code>")
		default:
			b.WriteString("`")
		}
		b.WriteString(span)
	}
	return b.String()
}

var tag = regexp.MustCompile(`<[^>]*>`)

// plain is what an HTML message shows, without its tags: the text sent
// instead when Telegram refuses the HTML, and what the limit counts.
func plain(text string) string { return html.UnescapeString(tag.ReplaceAllString(text, "")) }

// units counts s as Telegram does, in UTF-16 code units.
func units(s string) int { return len(utf16.Encode([]rune(s))) }

// visible is how many characters a section adds to a message.
func visible(s section) int { return units(plain(s.html())) }

// size is how many characters sections show, in order.
func size(sections []section) int {
	total := 0
	for _, s := range sections {
		total += visible(s)
	}
	return total
}

// fit keeps a message within limit characters, and reports whether it cut
// it. A message over it keeps its sections in order until one does not fit;
// that one's text is cut at a word, with an ellipsis, inside its own tags,
// and pointer follows it. A section left with no room is dropped.
func fit(sections []section, limit int, pointer section) ([]section, bool) {
	if size(sections) <= limit {
		return sections, false
	}
	budget, used := limit-visible(pointer), 0
	var kept []section
	for _, s := range sections {
		n := visible(s)
		if used+n <= budget {
			kept, used = append(kept, s), used+n
			continue
		}
		frame := s
		frame.text = ""
		if room := budget - used - visible(frame); room > 1 {
			s.text = cutUnits(s.text, room)
			kept = append(kept, s)
		}
		break
	}
	return append(kept, pointer), true
}

// cutUnits cuts s to at most room UTF-16 units, ellipsis included: at the
// last space that fits, or mid-word when there is none.
func cutUnits(s string, room int) string {
	runes := []rune(s)
	used, end := 0, 0
	for end < len(runes) {
		n := utf16.RuneLen(runes[end])
		if n < 0 {
			n = 1
		}
		if used+n > room-1 {
			break
		}
		used += n
		end++
	}
	head := string(runes[:end])
	atWord := end < len(runes) && unicode.IsSpace(runes[end])
	if i := strings.LastIndexFunc(head, unicode.IsSpace); i > 0 && !atWord {
		head = head[:i]
	}
	return strings.TrimRightFunc(head, unicode.IsSpace) + "…"
}

// icons open every template's header, so a stored delivery that starts with
// one followed by a bold tag is HTML. One stored before HTML was plain text.
var icons = []string{iconQuestion, iconHost, iconAttention, iconDone, iconInfo, iconRunning, iconStopped}

const (
	iconQuestion  = "❓"
	iconHost      = "🔌"
	iconAttention = "⚠️"
	iconDone      = "✅"
	iconInfo      = "ℹ️"
	iconRunning   = "▶️"
	iconStopped   = "🚫"
)

// stored is a stored delivery's text as HTML: as it is when it was rendered
// as HTML, escaped when it was stored as plain text.
func stored(text string) string {
	if rendered(text) {
		return text
	}
	return html.EscapeString(text)
}

// rendered reports whether a stored delivery's text was rendered as HTML.
func rendered(text string) bool {
	for _, icon := range icons {
		if strings.HasPrefix(text, icon+" <b>") {
			return true
		}
	}
	return false
}
