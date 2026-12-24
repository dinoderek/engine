package control

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// assents are the bare words that pick a question's recommended choice.
var assents = []string{"yes", "go", "ok", "approved"}

// picked is the choice of question that text typed in a pane picks, by fixed
// rules, or false: any other text is chat and answers nothing. A pick is a
// choice's text, its number counted from 1, or a bare assent, which picks the
// recommended choice when there is one. Case, white space and surrounding
// punctuation do not count, but text ending in a question mark asks something
// back, so it picks only a choice worded that way.
func picked(question Update, text string) (string, bool) {
	if c, ok := pickedText(question, text); ok {
		return c, true
	}
	word := bare(text)
	if word == "" || asksBack(text) {
		return "", false
	}
	if n, err := strconv.Atoi(word); err == nil && n >= 1 && n <= len(question.Choices) {
		return question.Choices[n-1], true
	}
	if rec := question.Recommended; rec != nil && *rec >= 0 && *rec < len(question.Choices) && slices.Contains(assents, word) {
		return question.Choices[*rec], true
	}
	return "", false
}

// pickedText is the choice whose text text is. Choices that differ only in
// what does not count are told apart by their exact wording alone.
func pickedText(question Update, text string) (string, bool) {
	if c := strings.TrimSpace(text); slices.Contains(question.Choices, c) {
		return c, true
	}
	word, found := bare(text), []string{}
	for _, c := range question.Choices {
		if word != "" && bare(c) == word && (asksBack(c) || !asksBack(text)) {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return found[0], true
}

// bare is text in lower case on one line, without surrounding punctuation.
func bare(text string) string {
	text = strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// asksBack reports whether text's closing punctuation holds a question mark.
func asksBack(text string) bool {
	end := strings.TrimRightFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
	return strings.ContainsAny(text[len(end):], "?？")
}
