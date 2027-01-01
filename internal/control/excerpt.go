package control

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// excerptLead is how much text an excerpt shows before its first match.
const excerptLead = 80 // characters

// termWords is how many words of one term an excerpt looks for, which bounds
// the time a text that repeats them takes.
const termWords = 8

// nextWord is the first word of text from byte at on, in lower case, and where
// it starts and ends; "" after the last. Words are those of the index's
// unicode61 tokenizer: runs of letters, digits and private-use characters,
// with the combining marks within them.
func nextWord(text string, at int) (word string, start, end int) {
	start = -1
	for end = at; end < len(text); {
		r, size := utf8.DecodeRuneInString(text[end:])
		in := unicode.In(r, unicode.L, unicode.N, unicode.Co)
		if start < 0 && in {
			start = end
		} else if start >= 0 && !in && (r < 0x300 || r > 0x331) {
			break
		}
		end += size
	}
	if start < 0 {
		return "", end, end
	}
	return strings.ToLower(text[start:end]), start, end
}

// wordsOf are the first words of a term, which a text holds side by side.
func wordsOf(term string) []string {
	var out []string
	for word, _, end := nextWord(term, 0); word != "" && len(out) < termWords; word, _, end = nextWord(term, end) {
		out = append(out, word)
	}
	return out
}

// follows reports whether text goes on with words from byte at.
func follows(text string, at int, words []string) bool {
	for _, want := range words {
		word, _, end := nextWord(text, at)
		if word != want {
			return false
		}
		at = end
	}
	return true
}

// densest is where the stretch of text that holds the most of terms starts, the
// first of equal ones. It reads text once, and no further than all the terms.
func densest(text string, terms []string) (at int, found bool) {
	starting := map[string][]int{} // terms by their first word
	phrases := make([][]string, len(terms))
	last := make([]int, len(terms)) // where each term was last seen
	for i, term := range terms {
		last[i] = -1
		if phrases[i] = wordsOf(term); len(phrases[i]) > 0 {
			starting[phrases[i][0]] = append(starting[phrases[i][0]], i)
		}
	}
	best := 0
	for word, start, end := nextWord(text, 0); word != "" && best < len(terms); word, start, end = nextWord(text, end) {
		for _, i := range starting[word] {
			if !follows(text, end, phrases[i][1:]) {
				continue
			}
			last[i] = start
			count, first := 0, start
			for _, seen := range last {
				if seen >= 0 && seen > start-(searchExcerpt-excerptLead) {
					count, first = count+1, min(first, seen)
				}
			}
			if count > best {
				best, at = count, first
			}
		}
	}
	return at, best > 0
}

// excerptAt is the part of text around byte at, as plain text.
func excerptAt(text string, at int) string {
	from := at
	for range excerptLead {
		_, size := utf8.DecodeLastRuneInString(text[:from])
		from -= size
	}
	lead := ""
	if from > 0 {
		lead = "…"
		if i := strings.IndexFunc(text[from:at], unicode.IsSpace); i >= 0 {
			from += i
		}
	}
	to := min(len(text), at+8*searchExcerpt) // enough to fill it, whatever the spacing
	return shorten(lead + plain(strings.ToValidUTF8(text[from:to], "")))
}

// plain is text on one line, without control characters or marks that reorder
// what a terminal shows.
func plain(text string) string {
	return strings.Join(strings.FieldsFunc(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// shorten is text of at most searchExcerpt characters.
func shorten(text string) string {
	if r := []rune(text); len(r) > searchExcerpt {
		return string(r[:searchExcerpt-1]) + "…"
	}
	return text
}
