package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func openedConversation(t *testing.T, id string) string {
	t.Helper()
	dir := t.TempDir()
	if err := OpenConversation(dir, "h", id); err != nil {
		t.Fatal(err)
	}
	return dir
}

func change(t *testing.T, dir string, f func(*Conversation)) Conversation {
	t.Helper()
	if err := UpdateConversation(dir, f); err != nil {
		t.Fatal(err)
	}
	c, _, err := ReadConversation(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOnlyAClearOfTheMainConversationMovesIt(t *testing.T) {
	t.Parallel()
	dir := openedConversation(t, "a")
	c := change(t, dir, func(c *Conversation) { c.Start("child"); c.Follow("b") })
	if c.Main() != "a" || c.Started {
		t.Errorf("a start of another conversation: %+v", c)
	}
	c = change(t, dir, func(c *Conversation) { c.Start("a"); c.Cleared("child"); c.Follow("b") })
	if c.Main() != "a" || !c.Started || c.Clearing {
		t.Errorf("a clear of another conversation: %+v", c)
	}
	c = change(t, dir, func(c *Conversation) { c.Compacted("a", promptAt, false); c.Cleared("a"); c.Follow("a"); c.Follow("b") })
	if !slices.Equal(c.IDs, []string{"a", "b"}) || c.Clearing || c.Compacting() || !c.Has("a") || !c.Started {
		t.Errorf("a clear: %+v", c)
	}
	if !ForeignConversation(dir, "a") || ForeignConversation(dir, "b") {
		t.Error("the cleared conversation is still the window's")
	}
	// A new window starts over, on a conversation it had before too.
	if err := OpenConversation(dir, "h", "a"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ = ReadConversation(dir); !slices.Equal(c.IDs, []string{"b", "a"}) || c.Started {
		t.Errorf("opened again: %+v", c)
	}
}

func TestACompactionIsTheMainConversations(t *testing.T) {
	t.Parallel()
	dir := openedConversation(t, "a")
	if c := change(t, dir, func(c *Conversation) { c.Compacted("child", promptAt, false) }); c.Compacting() {
		t.Errorf("a child's: %+v", c)
	}
	if c := change(t, dir, func(c *Conversation) { c.Compacted("a", promptAt, false) }); !c.Compacting() {
		t.Errorf("begun: %+v", c)
	}
	c := change(t, dir, func(c *Conversation) { c.Compacted("a", promptAt.Add(time.Minute), true) })
	if c.Compacting() || !c.CompactionEnded.Equal(promptAt.Add(time.Minute)) {
		t.Errorf("ended: %+v", c)
	}
}

// A run that names no conversation, as a task's, keeps to its first
// prompt's; one that names it, to that.
func TestAPromptIsForeignToTheNamedConversation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := UpdateConversation(dir, func(c *Conversation) { c.Start("a") }); err != nil {
		t.Fatal(err)
	}
	if _, named, err := ReadConversation(dir); named || err != nil || ForeignConversation(dir, "any") {
		t.Errorf("a run that names none: %v, %v", named, err)
	}
	dir = openedConversation(t, "a")
	record := func(id string, want bool) {
		t.Helper()
		if p, err := RecordPrompt(dir, id, "hello", promptAt); err != nil || p.Operator() != want {
			t.Errorf("prompt in %s: %+v, %v; want the operator's %v", id, p, err, want)
		}
	}
	record("child", false)
	record("a", true)
	change(t, dir, func(c *Conversation) { c.Cleared("a"); c.Follow("b") })
	record("a", false)
	record("b", true)
	if err := os.WriteFile(filepath.Join(dir, ConversationFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordPrompt(dir, "b", "hello", promptAt); err == nil || !ForeignConversation(dir, "b") {
		t.Error("a prompt was taken with an unreadable conversation")
	}
	if err := UpdateConversation(dir, func(*Conversation) {}); err == nil {
		t.Error("changed an unreadable conversation")
	}
}

func TestInputText(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		screen, text string
		found        bool
	}{
		"empty":       {"out\n────\n❯ \n────\n  status\n", "", true},
		"one line":    {"────\n❯ hi\n────\n", "hi", true},
		"second line": {"────\n❯ \n  more\n────\n  status\n", "more", true},
		"boxed":       {"╭────╮\n│ > a │\n│   b │\n╰────╯\nstatus\n", "a\nb", true},
		"unclosed":    {"────\n❯ hi\n", "", false},
		"a box in the conversation above a dialog": {"  ────\n  ❯ \n  ────\n────\n Bash command\n ❯ 1. Yes\n   2. No\n", "", false},
		"the same, with no rule":                   {"  ────\n  ❯ \n  ────\n Proceed?\n ❯ 1. Yes\n   2. No\n", "", false},
		"the same, with an option unnumbered":      {"● Type:\n  ────\n  ❯ go\n────\n Trust it?\n ❯ Accept\n", "", false},
		"a box in the conversation above the real": {"  ────\n  ❯ fake\n  ────\n──── title ─\n❯ real\n────\n  ⏵⏵ auto\n", "real", true},
		"a dialog":     {"────\n Pick\n\n ❯ 1. Tea\n   2. Coffee\n", "", false},
		"a shell mode": {"────\n! ls\n────\n", "", false},
	} {
		if text, found := InputText(tc.screen); text != tc.text || found != tc.found {
			t.Errorf("%s: %q, %v; want %q, %v", name, text, found, tc.text, tc.found)
		}
	}
}
