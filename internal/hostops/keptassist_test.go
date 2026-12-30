package hostops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// assistRequest is a helper's opening beside n1: a name, a conversation and a
// credential of its own.
func (k *keptHost) assistRequest() OpenSessionRequest {
	r := k.request()
	r.Request, r.Name, r.Attempt, r.Conversation, r.Title = "assist/h5/1", "assist-h5", "assist-h5", conv2, "assist-h5"
	r.Kickoff, r.Credential = "Wait for the operator.\n<facts>\n- problem: it’s down; $(touch pwned)\n</facts>", strings.Repeat("d", 64)
	return r
}

// A helper shares nothing with what runs beside it, and its close ends only it.
func TestAHelperLeavesItsSiblingsAlone(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	sibling := k.open(k.request())
	k.launches(1)
	work := filepath.Join(sibling.Worktree, "work")
	write(t, work, "unsaved", 0o600)
	// A window of a task's session, which no record of kept sessions names.
	task, err := k.Tmux.Open(session.Window{Name: "r-3", Dir: t.TempDir(), Command: "cat"})
	if err != nil {
		t.Fatal(err)
	}

	helper := k.open(k.assistRequest())
	if again := k.open(k.assistRequest()); !again.Repeated || again.Window != helper.Window {
		t.Errorf("asked again: %+v, first %+v", again, helper)
	}
	launch := strings.Join(k.launches(5)[1:], "\n")
	if helper.Window == sibling.Window || helper.Worktree == sibling.Worktree || helper.RunDir == sibling.RunDir || !strings.HasPrefix(launch, helper.Worktree+"|") {
		t.Errorf("the helper %+v shares with %+v: %q", helper, sibling, launch)
	}
	if strings.Contains(launch, "unattended") || !strings.Contains(launch, "$(touch pwned)") {
		t.Errorf("launched %q", launch)
	}
	k.screen(helper.Window, "on attempt assist-h5")
	token, err := os.ReadFile(filepath.Join(helper.RunDir, ServerTokenFile))
	if err != nil || strings.TrimSpace(string(token)) != strings.Repeat("d", 64) {
		t.Errorf("its credential: %q, %v", token, err)
	}

	mine := filepath.Join(helper.Worktree, "mine")
	write(t, mine, "found it", 0o600)
	shut := CloseSessionRequest{Name: "assist-h5", RemoveWorktree: true}
	closed, err := CloseSession(k.Deps, shut)
	if err != nil || !closed.WindowClosed || closed.WorktreeRemoved || closed.WorktreeKept != "uncommitted changes: 1" {
		t.Errorf("closed with work in it: %+v, %v", closed, err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error(err)
	}
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	if closed, err = CloseSession(k.Deps, shut); err != nil || !closed.WorktreeRemoved {
		t.Errorf("closed clean: %+v, %v", closed, err)
	}
	_, err = OpenSession(k.Deps, k.assistRequest())
	refused(t, "a late request for it", err, "has ended")

	if got := k.read("n1"); !got.Alive || got.Changes != "uncommitted changes: 1" || got.Conversation != conv1 {
		t.Errorf("the sibling: %+v", got)
	}
	if ok, err := k.Tmux.HasWindow(task.Name); err != nil || !ok {
		t.Errorf("the task's window is gone: %v", err)
	}
	if data, err := os.ReadFile(work); err != nil || string(data) != "unsaved" {
		t.Errorf("the sibling's work: %q, %v", data, err)
	}
}

// A close that finds an opening under way waits for it and then ends it, and one
// that comes before its opening has that refused.
func TestACloseEndsAnOpeningThatIsNotDone(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	r := k.assistRequest()
	shut := CloseSessionRequest{Name: r.Name, Request: r.Request, RemoveWorktree: true}
	slow, reached, goOn := k.Deps, make(chan struct{}), make(chan struct{})
	var once sync.Once
	slow.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		once.Do(func() { close(reached); <-goOn })
		return k.Run(dir, env, name, args...)
	}
	opened, closed := make(chan error, 1), make(chan error, 1)
	go func() { _, err := OpenSession(slow, r); opened <- err }()
	<-reached
	if got := k.read(r.Name); got.Known {
		t.Errorf("while it clones: %+v", got)
	}
	var out ClosedSession
	go func() { var err error; out, err = CloseSession(k.Deps, shut); closed <- err }()
	select {
	case err := <-closed:
		t.Fatalf("the close did not wait: %+v, %v", out, err)
	case <-time.After(200 * time.Millisecond):
	}
	close(goOn)
	if err := errors.Join(<-opened, <-closed); err != nil || !out.WindowClosed || !out.WorktreeRemoved || k.read(r.Name).Alive {
		t.Errorf("closed %+v, %v", out, err)
	}

	r.Name, r.Request, r.Attempt = "assist-h6", "assist/h6/1", "assist-h6"
	shut.Name, shut.Request = r.Name, r.Request
	if out, err := CloseSession(k.Deps, shut); err != nil || out != (ClosedSession{}) {
		t.Errorf("closed before it came: %+v, %v", out, err)
	}
	_, err := OpenSession(k.Deps, r)
	refused(t, "an opening that was closed before it came", err, "has ended")
	r.Request = "assist/h6/2"
	if got := k.open(r); got.Repeated || !k.read(r.Name).Alive {
		t.Errorf("a new request: %+v", got)
	}
}

// A host that cannot write its records opens nothing later, so a close there of
// a session it does not know is done.
func TestACloseOnAHostThatCannotWrite(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	k := newKeptHost(t)
	dir := filepath.Join(k.Home, filepath.FromSlash(keptDir))
	readOnly := func(yes bool) {
		mode := os.FileMode(0o700)
		if yes {
			mode = 0o500
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
	}
	r := k.assistRequest()
	k.open(r)
	t.Cleanup(func() { readOnly(false) })
	for name, locked := range map[string]bool{"assist-h6": false, "assist-h7": true} {
		if locked { // its opening came as far as the lock
			write(t, filepath.Join(dir, name+".json.lock"), "", 0o600)
		}
		readOnly(true)
		late := r
		late.Name, late.Attempt, late.Request = name, name, "assist/"+name+"/1"
		if _, err := OpenSession(k.Deps, late); err == nil {
			t.Errorf("%s opened", name)
		}
		if out, err := CloseSession(k.Deps, CloseSessionRequest{Name: name, Request: late.Request, RemoveWorktree: true}); err != nil || out != (ClosedSession{}) {
			t.Errorf("%s closed %+v, %v", name, out, err)
		}
		readOnly(false)
	}
	readOnly(true)
	if _, err := CloseSession(k.Deps, CloseSessionRequest{Name: r.Name}); err == nil || !k.read(r.Name).Known {
		t.Errorf("the close of a session it knows was not recorded, and says %v", err)
	}
}

// Another conversation that the operator resumed in the window writes another
// transcript: the window's own output says that it is in use.
func TestAWindowOnAnotherConversationShowsItsActivity(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	r := k.assistRequest()
	helper := k.open(r)
	k.screen(helper.Window, "on attempt assist-h5")
	old := time.Now().Add(-25 * time.Hour)
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	touch(t, transcript, old)
	if err := session.WriteHarnessState(helper.RunDir, session.HarnessState{State: session.StateWorking, Event: "PreToolUse", At: old, Transcript: transcript}); err != nil {
		t.Fatal(err)
	}
	if got := k.read(r.Name).LastActivity; got != old.Unix() {
		t.Errorf("on its own conversation: %d, want %d", got, old.Unix())
	}
	k.state = harness.State{}
	if got := k.read(r.Name); got.State != "" || time.Since(time.Unix(got.LastActivity, 0)) > time.Minute {
		t.Errorf("on another: state %q, active at %d", got.State, got.LastActivity)
	}
}
