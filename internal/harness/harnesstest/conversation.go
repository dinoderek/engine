package harnesstest

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// checkConversations: an adapter that holds named conversations opens each
// kind on its ID, before the kickoff if there is one, refuses an ID an option
// parser or a shell could read otherwise, and finds no compaction in
// nothing. One that does not leaves its arguments as they are.
func checkConversations(t *testing.T, build New) {
	a := build(env(t, failing))
	const id, from = "0b6f3a52-94f0-4c0e-8a55-6b0c7a3f1d10", "7c1d2e3f-0a1b-4c2d-9e3f-4a5b6c7d8e9f"
	args := func(c harness.Conversation, kickoff string) string {
		return a.Session("n1").Args(harness.Launch{Line: "harness", Dir: "/w", RunDir: "/r", Kickoff: kickoff, Conversation: c})
	}
	names, ok := a.Conversations()
	if !ok {
		if got, want := args(harness.Conversation{ID: id}, "go"), args(harness.Conversation{}, "go"); got != want {
			t.Errorf("no named conversations, yet the arguments change: %q, want %q", got, want)
		}
		return
	}
	seen := map[string]bool{}
	for name, c := range map[string]harness.Conversation{"start": {ID: id}, "resume": {ID: id, Resume: true}, "copy": {ID: id, From: from}} {
		for _, kickoff := range []string{"", "it's on"} {
			got := args(c, kickoff)
			options, _, _ := strings.Cut(got, " -- ")
			if strings.Count(options, id) != 1 || strings.Contains(options, from) != (c.From != "") {
				t.Errorf("%s: arguments %q", name, got)
			}
			if kickoff != "" && !strings.HasSuffix(got, " -- "+hosts.ShellWord(kickoff)) {
				t.Errorf("%s: arguments %q do not end in the kickoff", name, got)
			}
			if seen[got] {
				t.Errorf("%s: the same arguments as another: %q", name, got)
			}
			seen[got] = true
		}
	}
	if err := names.CheckID(id); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", "--help", "a b", "../x", id + "\n"} {
		if names.CheckID(bad) == nil {
			t.Errorf("took the conversation ID %q", bad)
		}
	}
	if got := names.Calling(); got != "" {
		t.Errorf("the calling conversation is %q, outside any", got)
	}
	if dir, err := names.Dir(id); err == nil {
		t.Errorf("a conversation this host never had is in %q", dir)
	}
	if names.Compacting("") {
		t.Error("a compaction, from nothing")
	}
	checkKeeping(t, names)
}

// checkKeeping: an adapter that holds named conversations has a line that
// compacts one, and takes no document from anywhere.
func checkKeeping(t *testing.T, names harness.Conversations) {
	if line := names.Compact(); line == "" || strings.ContainsFunc(line, unicode.IsControl) {
		t.Errorf("compacts with the line %q", line)
	}
	for _, bad := range []string{"", "x", "http://example.test/doc", "https://example.test/doc", "javascript:alert(1)"} {
		if names.CheckDocument(bad) == nil {
			t.Errorf("took the document's address %q", bad)
		}
	}
}

// checkClear: an adapter whose harness can clear a conversation has a line
// that does, and events that move a window's main conversation to the one that
// follows; no other event does.
func checkClear(t *testing.T, build New, fx Fixtures) {
	a := build(env(t, failing))
	names, ok := a.Conversations()
	if !ok || names.Clear() == "" {
		return
	}
	if line := names.Clear(); line == names.Compact() || strings.ContainsFunc(line, unicode.IsControl) {
		t.Errorf("clears with the line %q", line)
	}
	// The fixtures share one session ID, so each stands for its own here.
	c, plain := session.Conversation{Harness: a.Name(), IDs: []string{"before"}}, 0
	for _, f := range fx.Events {
		ev, err := a.Hooks().Event([]byte(f.Raw))
		switch {
		case err != nil || ev.Kind != harness.SessionEnded && ev.Kind != harness.SessionStarted:
		case !ev.Cleared:
			plain++
		case ev.Kind == harness.SessionEnded:
			c.Cleared("before")
		default:
			c.Follow("after")
		}
	}
	if c.Main() != "after" || plain == 0 {
		t.Errorf("after a clear's events the main conversation is %q; %d other starts and ends are told from them", c.Main(), plain)
	}
}

// fakeConversations are a Fake's when Named: an ID is letters, digits and
// dashes, a screen that holds "COMPACTING" shows a compaction, "/compact"
// starts one, "/clear" a new conversation, and documents are on https://docs.example/. Current is the
// calling one, and Dirs says where each was started.
type fakeConversations struct{ f *Fake }

func (f *Fake) Conversations() (harness.Conversations, bool) { return fakeConversations{f}, f.Named }

func (c fakeConversations) Calling() string { return c.f.Current }

func (c fakeConversations) Dir(id string) (string, error) {
	if dir, ok := c.f.Dirs[id]; ok {
		return dir, nil
	}
	return "", errors.New("no such fake conversation")
}

var fakeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func (fakeConversations) CheckID(id string) error {
	if !fakeID.MatchString(id) || strings.HasSuffix(id, "\n") {
		return errors.New("not a fake conversation ID")
	}
	return nil
}

func (fakeConversations) Compacting(screen string) bool {
	return strings.Contains(screen, "COMPACTING")
}

func (fakeConversations) Compact() string { return "/compact" }

func (fakeConversations) Clear() string { return "/clear" }

func (fakeConversations) CheckDocument(address string) error {
	if !strings.HasPrefix(address, "https://docs.example/") {
		return errors.New("not a fake document")
	}
	return nil
}

// fakeConversationArgs are " start <id>", " resume <id>" or
// " copy <from> <id>".
func fakeConversationArgs(c harness.Conversation) string {
	switch {
	case c.ID == "":
		return ""
	case c.Resume:
		return " resume " + hosts.ShellWord(c.ID)
	case c.From != "":
		return " copy " + hosts.ShellWord(c.From) + " " + hosts.ShellWord(c.ID)
	}
	return " start " + hosts.ShellWord(c.ID)
}

// RunLimit is what Marked says of the run's usage limit marker.
func (f *Fake) RunLimit(dir string) (int64, bool) {
	if f.Marked == nil {
		return 0, false
	}
	return f.Marked(dir)
}
