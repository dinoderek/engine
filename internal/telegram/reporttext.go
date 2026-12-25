package telegram

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// slotColumns is the widest a preformatted row is: a phone's line.
	slotColumns = 32
	// hostRunes is the most of a host's name such a row shows.
	hostRunes = 10
	// lineRunes is the most of a title, a result or a step a report shows.
	lineRunes = 100
)

// shorten draws a report with the least detail dropped that fits a message:
// draw(0) drops none and draw(most) the most, and pointer ends one that
// dropped any.
func shorten(most int, pointer section, draw func(drop int) []section) []section {
	for drop := 0; ; drop++ {
		drawn := draw(drop)
		if drop > 0 {
			drawn = append(drawn, pointer)
		}
		if size(drawn) <= MessageLimit {
			return drawn
		}
		if drop == most {
			kept, _ := fit(drawn[:len(drawn)-1], MessageLimit, pointer)
			return kept
		}
	}
}

// shortened ends a report that dropped detail: where it is whole.
func shortened(link, command string) section {
	if link == "" {
		return section{sep: "\n\n", text: "Shortened. The whole report: `" + command + "`"}
	}
	return section{sep: "\n\n", open: "Shortened. The whole report: ", text: link, code: true}
}

// line is a line of a report, and heading a bold one after a blank line.
func line(text string) section { return section{sep: "\n", text: text} }

func heading(text string) section {
	return section{sep: "\n\n", open: "<b>", text: text, close: "</b>"}
}

// preformatted are rows in a fixed-width face, each cut to slotColumns.
func preformatted(rows []string) []section {
	if len(rows) == 0 {
		return nil
	}
	cut := make([]string, len(rows))
	for i, row := range rows {
		cut[i] = clip(strings.TrimRight(row, " "), slotColumns)
	}
	return []section{{sep: "\n", open: "<pre>", text: strings.Join(cut, "\n"), close: "</pre>", code: true}}
}

// brief is text on one line, cut to lineRunes.
func brief(text string) string { return clip(oneLine(text), lineRunes) }

// dotted joins the parts that say something.
func dotted(parts ...string) string { return joined(" · ", parts...) }

func joined(sep string, parts ...string) string {
	var said []string
	for _, p := range parts {
		if p != "" {
			said = append(said, p)
		}
	}
	return strings.Join(said, sep)
}

// widest is the length of the longest of names.
func widest(names []string) int {
	n := 0
	for _, name := range names {
		n = max(n, utf8.RuneCountInString(name))
	}
	return n
}

// lasted is d to the minute, or to the hour from two days on.
func lasted(d time.Duration) string {
	d = d.Round(time.Minute)
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case d < time.Minute:
		return "under 1 min"
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case h >= 48 && h%24 == 0:
		return fmt.Sprintf("%d days", h/24)
	case h >= 48:
		return fmt.Sprintf("%d days %d h", h/24, h%24)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}
