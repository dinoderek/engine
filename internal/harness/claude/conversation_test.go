package claude

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

const otherSession = "7c1d2e3f-0a1b-4c2d-9e3f-4a5b6c7d8e9f"

func TestConversationArguments(t *testing.T) {
	t.Parallel()
	l := New(harness.Env{Home: "/h", Getenv: func(string) string { return "" }}).Session("n1.session")
	for want, c := range map[string]harness.Conversation{
		"":                               {},
		" --session-id " + claudeSession: {ID: claudeSession},
		" --resume " + claudeSession:     {ID: claudeSession, Resume: true},
		" --resume " + otherSession + " --fork-session --session-id " + claudeSession: {ID: claudeSession, From: otherSession},
	} {
		got := l.Args(harness.Launch{Conversation: c, Reads: []string{"/w/tree"}})
		if !strings.HasPrefix(got, want+" --add-dir ") || !strings.Contains(got, "'Read(//w/tree/**)' --settings ") || strings.Contains(got, " -- ") {
			t.Errorf("%+v: arguments %q, want them to start %q", c, got, want)
		}
	}
	names, _ := New(harness.Env{}).Conversations()
	for _, bad := range []string{strings.ToUpper(claudeSession), claudeSession[1:], "$(id)"} {
		if names.CheckID(bad) == nil {
			t.Errorf("took the ID %q", bad)
		}
	}
}

// The banner and the notice as Claude Code prints them, by their addresses.
func banner(url string) string {
	return "\x1b]8;id=1a2b;" + url + "?from=cli\x07\x1b[38;5;114m/rc\x1b]8;;\x07 active"
}

func notice(url string) string {
	return "/remote-control is active · Continue here, on your phone, or at\r\n  \x1b]8;id=9z;" + url + "\x07" + url + "\x1b]8;;\x07"
}

func TestAddressIsWhatClaudeDraws(t *testing.T) {
	t.Parallel()
	names, _ := New(harness.Env{}).Conversations()
	const one, two = "https://claude.ai/code/session_01AbC", "https://claude.ai/code/session_02XyZ"
	for name, tc := range map[string]struct{ log, want string }{
		"missing":         {"Claude Code\r\n❯ \r\n", ""},
		"banner":          {"x" + banner(one) + "y", one},
		"notice":          {notice(one), one},
		"changed":         {banner(one) + "\r\n" + notice(two), two},
		"changed back":    {notice(two) + banner(one), one},
		"in conversation": {banner(one) + "\r\nClaude-Session: " + two + "\r\n\x1b]8;;" + two + "\x07the session\x1b]8;;\x07", one},
		"another site":    {strings.ReplaceAll(banner(one), "claude.ai", "claude.example"), ""},
	} {
		if got := names.Address([]byte(tc.log)); got != tc.want {
			t.Errorf("%s: address %q, want %q", name, got, tc.want)
		}
	}
}

func TestCompactingIsReadFromTheStatusLine(t *testing.T) {
	t.Parallel()
	names, _ := New(harness.Env{}).Conversations()
	box := "\n────\n❯ \n────\n"
	for screen, want := range map[string]bool{
		"✢ Compacting conversation… (0s · ↓ 3 tokens)" + box:                        true,
		"\x1b[38;5;174m✻\x1b[39m \x1b[1mCompacting conversation…\x1b[0m (4s)" + box: true,
		"❯ /compact\n  ⎿  Compaction canceled." + box:                               false,
		"● Compacting conversation… is what it says" + box:                          false,
		"  Compacting conversation…" + box:                                          false,
	} {
		if got := names.Compacting(screen); got != want {
			t.Errorf("compacting %v, want %v:\n%s", got, want, screen)
		}
	}
}

func TestClearIsReadFromTheEventsThatItCauses(t *testing.T) {
	t.Parallel()
	h := New(harness.Env{}).Hooks()
	for raw, want := range map[string]bool{
		claudeEvent("SessionEnd", `,"reason":"clear"`):       true,
		claudeEvent("SessionStart", `,"source":"clear"`):     true,
		claudeEvent("SessionEnd", `,"reason":"other"`):       false,
		claudeEvent("SessionStart", `,"source":"startup"`):   false,
		claudeEvent("SessionStart", `,"source":"compact"`):   false,
		claudeEvent("PermissionDenied", `,"reason":"clear"`): false,
	} {
		if ev, err := h.Event([]byte(raw)); err != nil || ev.Cleared != want {
			t.Errorf("%s: cleared %v, %v", raw, ev.Cleared, err)
		}
	}
}

// A run that names its conversation is that conversation's session, not one
// of its name or folder, such as the original of a copy.
func TestProbeFollowsTheNamedConversation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := session.OpenConversation(dir, Name, claudeSession); err != nil {
		t.Fatal(err)
	}
	r := session.Run{Dir: dir, Record: session.Record{Worktree: "/w"}}
	original := Agent{Name: "n1.session", CWD: "/w", SessionID: otherSession, Status: AgentBusy}
	own := Agent{CWD: "/w", SessionID: claudeSession, Status: AgentWaiting, WaitingFor: "permission prompt"}
	if st, ok := probe("n1.session", r, []Agent{original, own}, true); !ok || st.State != session.StateWaiting || st.WaitingFor != own.WaitingFor {
		t.Errorf("listed: %+v, %v", st, ok)
	}
	if st, ok := probe("n1.session", r, []Agent{original}, true); !ok || !st.Dialog {
		t.Errorf("not listed, never started: %+v, %v", st, ok)
	}
	if err := session.UpdateConversation(dir, func(c *session.Conversation) { c.Start(claudeSession) }); err != nil {
		t.Fatal(err)
	}
	if st, ok := probe("n1.session", r, []Agent{original}, true); ok {
		t.Errorf("not listed, once started: %+v", st)
	}
}

// A child process's usage stop is not the window's.
func TestTheLimitIsTheNamedConversations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := session.OpenConversation(dir, Name, claudeSession); err != nil {
		t.Fatal(err)
	}
	stop := claudeEvent("StopFailure", `,"error":"rate_limit"`)
	if err := recordLimit(strings.NewReader(strings.ReplaceAll(stop, claudeSession, otherSession)), dir, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadLimit(dir); ok {
		t.Error("a child's limit was recorded")
	}
	if err := recordLimit(strings.NewReader(stop), dir, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadLimit(dir); !ok {
		t.Error("the window's limit was not recorded")
	}
}
