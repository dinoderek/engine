package hostops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
