package control

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// excerptLead is how much text an excerpt shows before its first match.
const excerptLead = 80 // characters

// termWords is how many words of one term an excerpt looks for.
const termWords = 8

// foldCase is r in the one case that words are compared in: lower case, where
// letters that differ only by case, such as the two small sigmas, are one.
func foldCase(r rune) rune {
	if r >= 0x80 {
		first := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			first = min(first, next)
		}
		r = first
	}
	if r >= 'A' && r <= 'Z' {
		r += 'a' - 'A'
	}
	return r
}

// nextWord is the first word of text from byte at on, by foldCase, and where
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
	return strings.Map(foldCase, text[start:end]), start, end
}

// wordsOf are the first words of a term, which a text holds side by side.
func wordsOf(term string) []string {
	var out []string
	for word, _, end := nextWord(term, 0); word != "" && len(out) < termWords; word, _, end = nextWord(term, end) {
		out = append(out, word)
	}
	return out
}

// recentWords are the last termWords words read of a text: each the number of
// a word that the terms hold, or 0, and where it starts.
type recentWords struct {
	words [termWords]struct{ id, start int }
	read  int
}

func (r *recentWords) add(id, start int) {
	r.words[r.read%termWords].id, r.words[r.read%termWords].start = id, start
	r.read++
}

// ending is where the words of phrase start if they are the last ones, or -1.
func (r *recentWords) ending(phrase []int) int {
	first := r.read - len(phrase)
	if first < 0 {
		return -1
	}
	for i, id := range phrase {
		if r.words[(first+i)%termWords].id != id {
			return -1
		}
	}
	return r.words[first%termWords].start
}

// densest is where the stretch of text that holds the most of terms starts, the
// first of equal ones. It reads each word of text once, whatever the terms, and
// no further than all of them.
func densest(text string, terms []string) (at int, found bool) {
	ids := map[string]int{}
	endingIn := map[int][]int{} // terms by their last word
	phrases := make([][]int, len(terms))
	last := make([]int, len(terms)) // where each term was last seen
	for i, term := range terms {
		last[i] = -1
		for _, word := range wordsOf(term) {
			if ids[word] == 0 {
				ids[word] = len(ids) + 1
			}
			phrases[i] = append(phrases[i], ids[word])
		}
		if n := len(phrases[i]); n > 0 {
			endingIn[phrases[i][n-1]] = append(endingIn[phrases[i][n-1]], i)
		}
	}
	best := 0
	var recent recentWords
	for word, start, end := nextWord(text, 0); word != "" && best < len(terms); word, start, end = nextWord(text, end) {
		id := ids[word]
		recent.add(id, start)
		seen := false
		for _, i := range endingIn[id] {
			if from := recent.ending(phrases[i]); from >= 0 {
				last[i], seen = from, true
			}
		}
		if !seen {
			continue
		}
		if count, first := together(last); count > best {
			best, at = count, first
		}
	}
	return at, best > 0
}

// together counts the terms last seen within one excerpt of the latest, and is
// where the first of them starts.
func together(last []int) (count, first int) {
	latest := slices.Max(last)
	first = latest
	for _, at := range last {
		if at >= 0 && at > latest-(searchExcerpt-excerptLead) {
			count, first = count+1, min(first, at)
		}
	}
	return count, first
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
