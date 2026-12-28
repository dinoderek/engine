package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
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

// The address is the one Claude Code keeps for the process on the main
// conversation, whatever the window shows.
func TestAddressIsTheRemoteSessionOfTheConversation(t *testing.T) {
	t.Parallel()
	home, dir := t.TempDir(), t.TempDir()
	if err := session.OpenConversation(dir, Name, claudeSession); err != nil {
		t.Fatal(err)
	}
	list := `[{"pid":7,"sessionId":"` + otherSession + `","status":"idle"},{"pid":8,"sessionId":"` + claudeSession + `","status":"idle"}]`
	host := hosts.Host{Name: "h", Harnesses: []string{Name}, Bin: map[string]string{Name: "/bin/claude"}}
	a := New(harness.Env{Home: home, Getenv: func(string) string { return "" }, Now: func() time.Time { return time.Unix(9, 0) },
		Exec: func(_ string, args ...string) (string, error) {
			if args[0] == "agents" {
				return list, nil
			}
			return "{}", nil
		}})
	keep := func(pid, id, remote string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(home, ".claude/sessions"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".claude/sessions", pid+".json"), []byte(`{"sessionId":"`+id+`","bridgeSessionId":"`+remote+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, want string) {
		t.Helper()
		snap := a.Observe(t.Context(), host, map[string]session.Run{"n1.session": {Dir: dir}, "r-7": {Dir: t.TempDir(), Record: session.Record{Worktree: "/w"}}})
		if got := snap.Sessions["n1.session"]; got.State != session.StateWaiting || got.Address != want || snap.Sessions["r-7"].Address != "" {
			t.Errorf("%s: %+v, want address %q", what, snap, want)
		}
	}
	check("missing", "")
	keep("7", otherSession, "session_01Other")
	keep("8", claudeSession, "session_01AbC")
	check("found", "https://claude.ai/code/session_01AbC")
	keep("8", claudeSession, "session_02XyZ")
	check("changed", "https://claude.ai/code/session_02XyZ")
	keep("8", claudeSession, "session_1/../../x")
	check("not an ID", "")
	keep("8", otherSession, "session_03")
	check("another conversation's", "")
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
		"  ✻ Compacting conversation… (3s)" + box:                                   false,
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
	// A window opened since, on the same conversation, is not limited by it.
	idle := []Agent{{SessionID: claudeSession, Status: AgentIdle}}
	for spawned, want := range map[int64]string{0: session.StateLimited, 1: session.StateLimited, 2: session.StateWaiting} {
		r := session.Run{Dir: dir, Record: session.Record{Spawned: time.Unix(spawned, 0)}}
		if st, _ := probe("n1.session", r, idle, true); st.State != want {
			t.Errorf("a window opened at %d is %s, want %s", spawned, st.State, want)
		}
	}
}

// A conversation's directory is the one its transcript is filed under,
// wherever the session, or the command, went since.
func TestDirIsWhereTheConversationWasStarted(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	names, _ := New(harness.Env{Home: home, Getenv: func(n string) string { return map[string]string{"CLAUDE_CODE_SESSION_ID": claudeSession}[n] }}).Conversations()
	if names.Calling() != claudeSession {
		t.Errorf("the calling conversation is %q", names.Calling())
	}
	keep := func(folder, id string, lines ...string) string {
		t.Helper()
		dir := filepath.Join(home, ".claude", "projects", folder)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, id+".jsonl")
		if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	keep("-work-my-app", claudeSession, `{"type":"mode"}`, `not JSON`, `{"cwd":"/work/my.app/docs"}`, `{"cwd":"/work/my.app"}`)
	if dir, err := names.Dir(claudeSession); err != nil || dir != "/work/my.app" {
		t.Errorf("the directory is %q, %v", dir, err)
	}
	long := "/" + strings.Repeat("d", 220)
	keep("-"+strings.Repeat("d", 199)+"-1a2b3c", otherSession, `{"cwd":"`+long+`"}`)
	if dir, err := names.Dir(otherSession); err != nil || dir != long {
		t.Errorf("the long directory is %q, %v", dir, err)
	}
	second := keep("-elsewhere", claudeSession, `{"cwd":"/elsewhere"}`)
	refused := func(what, id, want string) {
		t.Helper()
		if dir, err := names.Dir(id); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q, %v", what, dir, err)
		}
	}
	refused("two transcripts", claudeSession, "several transcripts")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	keep("-work-my-app", claudeSession, `{"cwd":"/somewhere/else"}`)
	refused("no record of the directory", claudeSession, "does not say")
	refused("a pattern", "*", "")
	refused("another", "00000000-0000-4000-8000-000000000000", "no transcript")
}

func TestADocumentIsAPageOfClaudesSite(t *testing.T) {
	t.Parallel()
	names, _ := Adapter{}.Conversations()
	for address, ok := range map[string]bool{
		"https://claude.ai/public/artifacts/0b6f": true,
		"https://claude.ai/":                      false,
		"https://claude.ai":                       false,
		"http://claude.ai/doc":                    false,
		"https://claude.ai.evil.example/doc":      false,
		"https://claude.ai@evil.example/doc":      false,
		"https://me@claude.ai/doc":                false,
		"https://claude.ai:8443/doc":              false,
		"https://claude.ai/a doc":                 false,
		"https://claude.ai/doc\n":                 false,
		"//claude.ai/doc":                         false,
	} {
		if err := names.CheckDocument(address); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
}
