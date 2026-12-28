package hostops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/session"
)

func TestAKeptSessionOpensResumesAndCloses(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	if got := k.read("n1"); got.Known {
		t.Errorf("a session never opened: %+v", got)
	}
	first := k.open(k.request())
	again := k.open(k.request())
	if !again.Repeated || again.Window != first.Window || again.PaneKey != first.PaneKey || first.Repeated {
		t.Errorf("the same request again: %+v, first %+v", again, first)
	}
	launch := k.launches(1)[0]
	if !strings.HasPrefix(launch, first.Worktree+"|") || !strings.HasSuffix(launch, " fake-args start conv-1 -- Read the brief.") || !strings.Contains(launch, "--model opus-x --effort high") {
		t.Errorf("launched %q", launch)
	}
	if out, _ := realGit(first.Worktree, nil, "git", "branch", "--show-current"); strings.TrimSpace(out) != "" {
		t.Errorf("the worktree is on branch %s", out)
	}
	k.screen(first.Window, "❯")
	got := k.read("n1")
	if !got.Alive || got.State != session.StateWaiting || got.WaitingFor != "" || got.Conversation != conv1 || got.Address != "https://apps.example/a7" || got.Head == "" || got.Changes != "" || got.Compaction != nil {
		t.Errorf("report %+v", got)
	}
	// It holds no slot and is no run, and a task's release cannot name it.
	s, err := ReadStatus(k.Deps)
	if err != nil || s.FreeSlots != s.Slots || s.FreeHeavySlots != s.HeavySlots || len(s.Runs) != 0 || s.RunsError != "" || len(s.Windows) != 1 {
		t.Errorf("status %+v, %v", s, err)
	}
	_, err = Release(k.Deps, "n1.session", RunDone, "")
	refused(t, "releasing it", err, "kept session")
	if _, err := Release(k.Deps, "n1", RunFailed, ""); err != nil || !k.read("n1").Alive {
		t.Errorf("a release of a task called n1: %v", err)
	}

	resume := k.request()
	resume.Request, resume.Resume, resume.Conversation, resume.Kickoff = "open-2", true, "", ""
	_, err = OpenSession(k.Deps, resume)
	refused(t, "opening beside a live window", err, "already has a live window")
	_, err = CloseSession(k.Deps, CloseSessionRequest{Name: "n1", Request: "open-0"})
	refused(t, "closing another opening", err, "open-1")
	for i, want := range []bool{true, false} {
		if closed, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1", Request: "open-1"}); err != nil || closed.WindowClosed != want {
			t.Errorf("close %d: %+v, %v", i, closed, err)
		}
	}
	if got := k.read("n1"); got.Alive || !got.Closed || got.TmuxLost || got.Conversation != conv1 {
		t.Errorf("closed: %+v", got)
	}
	next := k.open(resume)
	if next.Conversation != conv1 || next.PaneKey != first.PaneKey || next.Dir != first.Dir {
		t.Errorf("resumed %+v, opened %+v", next, first)
	}
	if got := k.launches(2)[1]; !strings.Contains(got, " fake-args resume conv-1 ") || strings.Contains(got, "brief") {
		t.Errorf("resumed with %q", got)
	}
}

func TestACopyRunsInTheOriginalsDirectoryAndLeavesItAlone(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	original := k.open(k.request())
	before, _ := os.ReadFile(filepath.Join(original.RunDir, session.ConversationFile))
	dir := t.TempDir()
	r := k.request()
	r.Request, r.Name, r.Attempt, r.Conversation, r.From, r.Dir = "open-9", "n2", "a9", conv2, conv1, dir
	copied := k.open(r)
	if copied.Dir != dir || copied.Worktree == original.Worktree || copied.Conversation != conv2 {
		t.Errorf("copied %+v", copied)
	}
	if got := k.launches(2)[1]; !strings.HasPrefix(got, dir+"|") || !strings.Contains(got, " copy conv-1 conv-2 --read "+copied.Worktree) {
		t.Errorf("copied with %q", got)
	}
	if after, _ := os.ReadFile(filepath.Join(original.RunDir, session.ConversationFile)); string(after) != string(before) || !k.read("n1").Alive {
		t.Errorf("the original's record is %s, was %s", after, before)
	}
	for _, call := range k.fake.Calls() {
		if strings.Contains(call, dir) {
			t.Errorf("the operator's directory was touched: %s", call)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "theirs"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if closed, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n2", RemoveWorktree: true}); err != nil || !closed.WorktreeRemoved {
		t.Errorf("closed %+v, %v", closed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "theirs")); err != nil {
		t.Error(err)
	}

	// Neither a resume of the copy nor another copy opens without the
	// directory, and nothing is made for it.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if got := k.read("n2"); !got.DirGone {
		t.Errorf("report %+v", got)
	}
	resume := r
	resume.Request, resume.Resume, resume.From, resume.Dir = "open-10", true, "", ""
	_, err := OpenSession(k.Deps, resume)
	refused(t, "resuming the copy", err, "directory is gone")
	r.Request, r.Name = "open-11", "n3"
	_, err = OpenSession(k.Deps, r)
	refused(t, "another copy", err, "directory is gone")
	if r := (*RefusedError)(nil); !errors.As(err, &r) || r.Cause != CauseDirGone {
		t.Errorf("its cause: %+v", r)
	}
	// One that cannot be read may come back: it is not gone.
	if err := os.Symlink(dir, dir); err != nil {
		t.Fatal(err)
	}
	_, err = OpenSession(k.Deps, resume)
	refused(t, "resuming in a directory that cannot be read", err, "directory cannot be read")
	if strings.Contains(err.Error(), dir) {
		t.Errorf("it names the operator's directory: %v", err)
	}
	if r := (*RefusedError)(nil); !errors.As(err, &r) || r.Cause != CauseTransient {
		t.Errorf("its cause: %+v", r)
	}
	if k.read("n3").Known {
		t.Error("a refused copy left a record")
	}
	k.launches(2)
}

// Engine makes a session's own worktree again, so its conversation goes on.
func TestASessionWhoseWorktreeIsMissingResumes(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	first := k.open(k.request())
	k.launches(1) // closed any sooner, it may never have started
	if _, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1", Request: "open-1"}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(first.Worktree); err != nil {
		t.Fatal(err)
	}
	if got := k.read("n1"); !got.DirGone {
		t.Errorf("report %+v", got)
	}
	resume := k.request()
	resume.Request, resume.Resume, resume.Conversation, resume.Kickoff = "open-2", true, "", ""
	if again := k.open(resume); again.Dir != first.Dir || again.Conversation != conv1 {
		t.Errorf("resumed %+v, opened %+v", again, first)
	}
	if got := k.launches(2)[1]; !strings.HasPrefix(got, first.Worktree+"|") || !strings.Contains(got, " resume conv-1 ") {
		t.Errorf("resumed with %q", got)
	}
}

func TestAConversationHasOneLiveWindow(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	k.open(k.request())
	r := k.request()
	r.Request, r.Name, r.Attempt = "open-5", "n2", "a8"
	_, err := OpenSession(k.Deps, r)
	refused(t, "a second window", err, "open in the window of session n1")
	r = k.request()
	r.Title = "other"
	_, err = OpenSession(k.Deps, r)
	refused(t, "the same key for another request", err, "opened session n1 otherwise")
	k.launches(1)
}

// The window's command exits, or its whole server ends.
func TestAKeptSessionReportsHowItsWindowEnded(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	first := k.open(k.request())
	k.screen(first.Window, "❯")
	if _, err := k.typeLine("t1", "bye"); err != nil {
		t.Fatal(err)
	}
	var got SessionReport
	eventually(t, "the window to die", func() bool { got = k.read("n1"); return !got.Alive && got.ExitCode != nil })
	if *got.ExitCode != 3 || !strings.Contains(got.Screen, "on attempt a7") || got.TmuxLost || got.State != "" {
		t.Errorf("a dead window: %+v", got)
	}
	resume := k.request()
	resume.Request, resume.Resume = "open-2", true
	k.open(resume) // the dead window gives way
	if _, err := k.Tmux.Run(k.Tmux.Bin, "-L", k.Tmux.Socket, "kill-server"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the server to end", func() bool { return k.read("n1").TmuxLost })
	if got = k.read("n1"); got.Alive || got.Closed || got.Conversation != conv1 {
		t.Errorf("with no server: %+v", got)
	}
	// Another server may give the window's ID to another window.
	rec, _, err := readKept(k.Home, "n1")
	if err != nil {
		t.Fatal(err)
	}
	rec.TmuxStart -= 5
	if err := rec.write(k.Home); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Tmux.Open(session.Window{Name: "r-7", Dir: k.Home, Command: "sleep 60"}); err != nil {
		t.Fatal(err)
	}
	if got = k.read("n1"); got.Alive || !got.TmuxLost {
		t.Errorf("on a restarted server: %+v", got)
	}
	resume.Request = "open-3"
	k.open(resume)
	if got = k.read("n1"); !got.Alive || got.TmuxLost {
		t.Errorf("resumed on the new server: %+v", got)
	}
}

func TestAKeptWorktreeMovesOnlyWithoutChanges(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	work := t.TempDir()
	mustGit(t, work, "clone", "--quiet", k.remote, ".")
	mustGit(t, work, "commit", "--quiet", "--allow-empty", "-m", "next")
	mustGit(t, work, "push", "--quiet", "origin", "HEAD:main")
	next, err := realGit(work, nil, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	next = strings.TrimSpace(next)
	was := k.read("n1").Head
	for range 2 {
		if moved, err := MoveSession(k.Deps, MoveSessionRequest{Name: "n1"}); err != nil || moved.Head != next || moved.Worktree != opened.Worktree {
			t.Fatalf("moved %+v, %v, want %s", moved, err, next)
		}
	}
	notes := filepath.Join(opened.Worktree, "notes")
	write(t, notes, "keep", 0o600)
	mustGit(t, opened.Worktree, "config", "status.showUntrackedFiles", "no")
	_, err = MoveSession(k.Deps, MoveSessionRequest{Name: "n1", Commit: was})
	refused(t, "a new file", err, "uncommitted changes: 1")
	mustGit(t, opened.Worktree, "add", "notes")
	mustGit(t, opened.Worktree, "commit", "--quiet", "-m", "local")
	_, err = MoveSession(k.Deps, MoveSessionRequest{Name: "n1", Commit: was})
	refused(t, "a local commit", err, "commits origin lacks: 1")
	if got := k.read("n1"); got.Changes != "commits origin lacks: 1" || got.Head == was {
		t.Errorf("report %+v", got)
	}
	closed, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1", RemoveWorktree: true})
	if err != nil || closed.WorktreeRemoved || closed.WorktreeKept == "" {
		t.Errorf("closed %+v, %v", closed, err)
	}
	if _, err := os.Stat(notes); err != nil {
		t.Error(err)
	}
	mustGit(t, opened.Worktree, "checkout", "--quiet", was)
	if moved, err := MoveSession(k.Deps, MoveSessionRequest{Name: "n1", Commit: was}); err != nil || moved.Head != was {
		t.Errorf("moved %+v, %v", moved, err)
	}
	_, err = MoveSession(k.Deps, MoveSessionRequest{Name: "n1", Commit: strings.Repeat("0", 40)})
	if err == nil || !strings.Contains(err.Error(), "has no commit") {
		t.Errorf("an unknown commit: %v", err)
	}
	_, err = MoveSession(k.Deps, MoveSessionRequest{Name: "n4"})
	refused(t, "a session never opened", err, "no session n4")
}

func TestTypingReachesOnlyAnEmptyInput(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	k.screen(opened.Window, "❯")
	for i, want := range []bool{false, true} {
		if got, err := k.typeLine("t1", "a round is due"); err != nil || got.Repeated != want || got.SHA256 != session.TextHash("a round is due") {
			t.Errorf("typing %d: %+v, %v", i, got, err)
		}
	}
	k.screen(opened.Window, "got: a round is due")
	k.typeKeys(opened.Window, "half a line")
	k.screen(opened.Window, "❯ half a line")
	_, err := k.typeLine("t2", "more")
	refused(t, "unsent text", err, "unsent text")
	if got := k.read(opened.Name); !got.Unsent {
		t.Errorf("unsent text is not reported: %+v", got)
	}
	k.typeKeys(opened.Window, "Enter")
	k.screen(opened.Window, "got: half a line")
	if got := k.read(opened.Name); got.Unsent {
		t.Errorf("sent text is reported as unsent: %+v", got)
	}
	k.typeKeys(opened.Window, "dialog")
	k.typeKeys(opened.Window, "Enter")
	k.screen(opened.Window, "Pick one")
	_, err = k.typeLine("t2", "more")
	refused(t, "a dialog on the screen", err, "at a dialog")
	k.typeKeys(opened.Window, "Enter")
	k.screen(opened.Window, "❯")
	for what, st := range map[string]harness.State{
		"at a dialog": {State: session.StateWaiting, WaitingFor: "permission prompt"}, "is unknown": {},
	} {
		k.state = st
		_, err = k.typeLine("t2", "more")
		refused(t, "a state "+what, err, what)
	}
	k.state = harness.State{State: session.StateWaiting}
	_, err = k.typeLine("t3", "! rm x")
	refused(t, "a shell line", err, "run in a shell")
	for _, bad := range []string{"", " ", "a\nb", "\x1b[A", strings.Repeat("x", maxTyped+1)} {
		_, err = k.typeLine("t3", bad)
		refused(t, fmt.Sprintf("%.9q", bad), err, "one line")
	}
	_, err = TypeSession(k.Deps, TypeSessionRequest{Name: "n9", Request: "t", Text: "x"})
	refused(t, "a session never opened", err, "no session n9")
	if got, _ := os.ReadFile(filepath.Join(opened.RunDir, session.TypedLog)); strings.Count(string(got), "\n") != 2 {
		t.Errorf("logged as typed: %s", got) // the kickoff and one line
	}
}

// A clear while a turn goes on would lose it. Another line waits its turn.
func TestAWorkingSessionIsNotCleared(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	k.screen(opened.Window, "❯")
	k.state = harness.State{State: session.StateWorking}
	_, err := k.typeLine("t1", "/clear")
	refused(t, "a clear while it works", err, "is working")
	if _, err := k.typeLine("t2", "a comment"); err != nil {
		t.Error(err)
	}
	k.screen(opened.Window, "got: a comment")
	// Only a background job is left of its turn.
	k.state.Background = true
	if _, err := k.typeLine("t1", "/clear"); err != nil {
		t.Error(err)
	}
}

// A compaction is under way from its first hook until its last, or, when it
// is refused or cancelled and no hook says so, until the screen drops it.
func TestACompactionRefusesTypingUntilItEnds(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	k.screen(opened.Window, "❯")
	hook := func(ended bool) {
		t.Helper()
		if err := session.UpdateConversation(opened.RunDir, func(c *session.Conversation) { c.Compacted(conv1, k.now, ended) }); err != nil {
			t.Fatal(err)
		}
	}
	began := k.now
	hook(false)
	_, err := k.typeLine("t1", "hello")
	refused(t, "a compaction not yet on the screen", err, "being compacted")
	if got := k.read("n1").Compaction; got == nil || !got.Running || !got.Began.Equal(began) {
		t.Errorf("compaction %+v", got)
	}
	k.now = k.now.Add(time.Minute)
	if got := k.read("n1").Compaction; got == nil || got.Running || got.Completed {
		t.Errorf("a cancelled compaction: %+v", got)
	}
	if _, err := k.typeLine("t2", "/compact"); err != nil {
		t.Fatal(err)
	}
	k.screen(opened.Window, "COMPACTING")
	if got := k.read("n1").Compaction; got == nil || !got.Running {
		t.Errorf("a compaction on the screen: %+v", got)
	}
	_, err = k.typeLine("t3", "hello")
	refused(t, "a compaction on the screen", err, "being compacted")
	hook(false)
	hook(true)
	if got := k.read("n1").Compaction; got == nil || got.Running || !got.Completed || !got.Ended.Equal(k.now) {
		t.Errorf("a completed compaction: %+v", got)
	}
}

// What a resume opens is the conversation that followed the operator's
// clear, never a child process's.
func TestAResumeFollowsAClear(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	change := func(f func(*session.Conversation)) {
		t.Helper()
		if err := session.UpdateConversation(opened.RunDir, f); err != nil {
			t.Fatal(err)
		}
	}
	k.launches(1)
	change(func(c *session.Conversation) { c.Cleared("child"); c.Follow("child") })
	if got := k.read("n1").Conversation; got != conv1 {
		t.Errorf("a child moved the conversation to %s", got)
	}
	change(func(c *session.Conversation) { c.Cleared(conv1); c.Follow("conv-1b") })
	if _, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1"}); err != nil {
		t.Fatal(err)
	}
	r := k.request()
	r.Request, r.Resume = "open-2", true
	if got := k.open(r); got.Conversation != "conv-1b" {
		t.Errorf("resumed %+v", got)
	}
	if got := k.launches(2)[1]; !strings.Contains(got, " resume conv-1b ") {
		t.Errorf("resumed with %q", got)
	}
}

func TestOpeningRefusesWhatItCannotLaunch(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	fake := &harnesstest.Fake{Called: "claude", Named: true}
	tm := &tmuxFake{}
	d := Deps{Run: noGit(t), Tmux: tm.tmux(), Home: h.dir, Getenv: func(string) string { return "" }, Now: fixedNow, Harnesses: harness.NewAdapters(fake)}
	good := (&keptHost{remote: "file:///r"}).request()
	for want, change := range map[string]func(*OpenSessionRequest){
		"session name":           func(r *OpenSessionRequest) { r.Name = "../n1" },
		"requires a request key": func(r *OpenSessionRequest) { r.Credential = "" },
		"use letters, digits":    func(r *OpenSessionRequest) { r.Attempt = "a/7" },
		"not both":               func(r *OpenSessionRequest) { r.Resume, r.From, r.Dir = true, conv2, "/w" },
		"a copy needs both":      func(r *OpenSessionRequest) { r.From = conv2 },
		"is not absolute":        func(r *OpenSessionRequest) { r.From, r.Dir = conv2, "w" },
		"an ID of its own":       func(r *OpenSessionRequest) { r.From, r.Dir = conv1, "/w" },
		"not a fake":             func(r *OpenSessionRequest) { r.Conversation = "--help" },
		"unknown harness":        func(r *OpenSessionRequest) { r.Harness = "other" },
		"to resume":              func(r *OpenSessionRequest) { r.Resume = true },
		"repo":                   func(r *OpenSessionRequest) { r.Repo = "r" },
	} {
		r := good
		change(&r)
		_, err := OpenSession(d, r)
		refused(t, want, err, want)
	}
	fake.Named = false
	_, err := OpenSession(d, good)
	var r *RefusedError
	if !errors.As(err, &r) || !r.Config() || !strings.Contains(r.Reason, "cannot hold a named conversation") {
		t.Errorf("a harness that names none: %v", err)
	}
	tm.readOnly(t)
}

// The ops read their request from standard input, and refuse a field they do
// not know.
func TestKeptOpsReadStrictJSON(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	d := Deps{Run: noGit(t), Tmux: (&tmuxFake{}).tmux(), Home: h.dir, Now: fixedNow}
	run := func(op, in string) (map[string]any, int) {
		t.Helper()
		var out strings.Builder
		code := Main([]string{op, "--json"}, d, strings.NewReader(in), &out, &out)
		var reply map[string]any
		if err := json.Unmarshal([]byte(out.String()), &reply); err != nil {
			t.Fatalf("%s: %v in %s", op, err, out.String())
		}
		return reply, code
	}
	for _, op := range []string{"session-open", "session-read", "session-type", "session-move", "session-close"} {
		if reply, code := run(op, `{"name":"n1","newer":1}`); code != 1 || !strings.Contains(fmt.Sprint(reply["error"]), "unknown field") {
			t.Errorf("%s: %v", op, reply)
		}
	}
	if reply, code := run("session-read", `{"name":"n1"}`); code != 0 || reply["known"] != false {
		t.Errorf("read: %v", reply)
	}
	if reply, code := run("session-close", `{"name":"n1"}`); code != 0 || reply["window_closed"] != false {
		t.Errorf("close: %v", reply)
	}
}
