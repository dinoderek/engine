package control

import "testing"

func TestOnlyAPickAnswersAQuestion(t *testing.T) {
	t.Parallel()
	second := 1
	question := Update{Choices: []string{"Refresh first", "Wait for main", "Really?"}, Recommended: &second}
	plain := Update{Choices: question.Choices}
	for _, tc := range []struct {
		name     string
		question Update
		text     string
		want     string // empty is chat
	}{
		{"a choice's text", question, "Refresh first", "Refresh first"},
		{"another choice's text", question, "Wait for main", "Wait for main"},
		{"case, spaces and punctuation", question, "  “refresh  FIRST”.\n", "Refresh first"},
		{"its number", question, "1", "Refresh first"},
		{"its number, punctuated", question, "(2).", "Wait for main"},
		{"the last number", question, "3", "Really?"},
		{"plus one", question, "+1", ""},
		{"minus one", question, "-1", ""},
		{"a dashed list's item", question, "- wait for main", "Wait for main"},
		{"number zero", question, "0", ""},
		{"a number past the choices", question, "4", ""},
		{"Yes", question, "Yes", "Wait for main"},
		{"go.", question, "go.", "Wait for main"},
		{"ok", question, "OK!", "Wait for main"},
		{"approved", question, "approved", "Wait for main"},
		{"a bare yes with no recommendation", plain, "yes", ""},
		{"a yes that asks", question, "yes?", ""},
		{"a number that asks", question, "1?", ""},
		{"a choice that asks", question, "Refresh first?", ""},
		{"a choice worded as a question", question, "really?", "Really?"},
		{"that choice without its mark", question, "really", "Really?"},
		{"a choice inside a longer sentence", question, "Refresh first, then tell me", ""},
		{"yes inside a longer sentence", question, "yes but wait", ""},
		{"a question back", question, "Which one is faster?", ""},
		{"tell me more", question, "tell me more", ""},
		{"a harness command", question, "/compact", ""},
		{"only punctuation", question, "...", ""},
		{"a real reply", question, "What machine?", ""},
		{"a second real reply", question, "Why do source scanning tests scan all source rather than only changes source", ""},
		{"a third real reply", question, "Tell me more. Why do we need to run every test?", ""},
		{"no choices", Update{}, "yes", ""},
		{"no choices, a number", Update{}, "1", ""},
		{"a choice that is a number", Update{Choices: []string{"2", "1"}}, "1", "1"},
		{"a choice named yes", Update{Choices: []string{"No", "Yes"}, Recommended: new(int)}, "yes", "Yes"},
		{"choices alike but for punctuation, exact", Update{Choices: []string{"Go", "Go!"}}, "Go!", "Go!"},
		{"choices alike but for punctuation, unclear", Update{Choices: []string{"Go", "Go!"}}, "go", ""},
	} {
		got, ok := picked(tc.question, tc.text)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %q picked %q (%t), want %q", tc.name, tc.text, got, ok, tc.want)
		}
	}
}

func TestAQuoteMatchesWholeWordsWhateverTheWhiteSpace(t *testing.T) {
	t.Parallel()
	const message = "Do not drop it.\n\nKeep  the column,\tgoing on as agreed ago; go"
	for quote, want := range map[string]bool{
		"Keep the column, going on": true,
		"drop it. Keep the\ncolumn": true,
		message:                     true,
		"go":                        true, // not in going or ago, but the last word
		"drop i":                    false,
		"eep the column":            false,
		"keep the column":           false, // case counts
		"Keep the old column":       false,
		".":                         false,
		"  ":                        false,
	} {
		if got := hasQuote(message, quote); got != want {
			t.Errorf("quote %q found %t, want %t", quote, got, want)
		}
	}
	for quote, want := range map[string]string{
		"go ahead":                "…go ahead…",
		"Do not go":               "Do not go…",
		"go ahead\nwith it":       "…go ahead with it",
		"Do not go ahead with it": "Do not go ahead with it",
	} {
		if got := cutEnds("Do not  go ahead with it", quote); got != want {
			t.Errorf("quote %q recorded as %q, want %q", quote, got, want)
		}
	}
	if got := cutEnds("go ahead? no, never go ahead", "go ahead"); got != "go ahead…" {
		t.Errorf("a quote at both ends is recorded as %q", got)
	}
	if hasQuote("ago", "go") || !hasQuote("ago go", "go") {
		t.Error("a quote matched inside a word, or not as one")
	}
}
