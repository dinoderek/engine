package control

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAnExcerptShowsTheDensestPlainText(t *testing.T) {
	t.Parallel()
	far := strings.Repeat("padding text ", 200)
	for name, c := range map[string]struct {
		text, holds string
		terms       []string
		found       bool
	}{
		"the start":                   {"Alpha beta", "Alpha beta", []string{"beta"}, true},
		"far away":                    {far + "the needle lies " + far, "the needle lies", []string{"needle"}, true},
		"all terms before one":        {"one alone " + far + "one and two", "one and two", []string{"one", "two"}, true},
		"most of the terms":           {"one " + far + "one two", "one two", []string{"one", "two", "absent"}, true},
		"an identifier":               {far + "foo bar, " + far + " foo_bar(x)", "foo bar,", []string{"foo-bar"}, true},
		"a term of many words":        {far + "a-b-c-d-e-f-g-h-i-j", "a-b-c-d-e-f-g-h-i-j", []string{"a.b.c.d.e.f.g.h.i.j"}, true},
		"not its words apart":         {"foo then bar " + far + "foo.bar", "foo.bar", []string{"foo.bar"}, true},
		"another case":                {far + "ÉCLAIR Größe", "ÉCLAIR Größe", []string{"éclair", "größe"}, true},
		"a combining mark":            {far + "cafe\u0301 noir", "cafe\u0301 noir", []string{"cafe\u0301"}, true},
		"no match":                    {"Alpha\n\n  beta", "Alpha beta", []string{"gamma"}, false},
		"no word":                     {"Alpha", "Alpha", []string{"++"}, false},
		"nothing":                     {"", "", []string{"alpha"}, false},
		"terminal controls":           {"a\x1b[31mred\x07\u202etxt\u2066 \u2028next", "a [31mred txt next", []string{"next"}, true},
		"a word longer than it shows": {strings.Repeat("x", 5000) + " end", "xxx", []string{strings.Repeat("x", 5000)}, true},
	} {
		at, found := densest(c.text, c.terms)
		got := excerptAt(c.text, at)
		if found != c.found || !strings.Contains(got, c.holds) {
			t.Errorf("%s: found %v, %q, want %q", name, found, got, c.holds)
		}
		if n := utf8.RuneCountInString(got); n > searchExcerpt || !utf8.ValidString(got) {
			t.Errorf("%s: %d characters, %q", name, n, got)
		}
	}
	// Cut on both sides, and never inside a character.
	text := strings.Repeat("é", 300) + "needle" + strings.Repeat("é", 3000)
	if got := excerptAt(text, strings.Index(text, "needle")); !strings.HasPrefix(got, "…é") || !strings.HasSuffix(got, "é…") || !strings.Contains(got, "needle") || !utf8.ValidString(got) {
		t.Errorf("one long word: %q", got)
	}
}
