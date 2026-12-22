package cli

import (
	"fmt"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// A session finds its task needs another's repair: engine task wait, run by
// the session itself, ends it, its branch is pushed, the repair runs, and
// after a server restart the repair's delivery resumes the task on another
// host from the commit it left, which it had not pushed itself.
func TestATaskWaitsForARepairAndResumesItsBranchOnAnotherHost(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "devbox")
	task := f.task("Add a flag")
	f.passes(2)
	s := f.session(task)
	s.must("tell", task.ID, "Started")
	s.commit("flag.txt", "Add a flag")
	writeFile(t, s.worktree+"/more.txt", "more\n")
	s.h.git(s.worktree, "add", "more.txt")
	s.h.git(s.worktree, "commit", "--quiet", "-m", "Add more")
	head := s.headOf()
	repair := f.task("Repair the parser")

	version := fmt.Sprint(f.get(task.ID).Version)
	if code, _, errOut := s.engine("task", "wait", task.ID, "--version", version); code == 0 {
		t.Fatalf("a wait on nothing passed: %s", errOut)
	}
	s.must("task", "wait", task.ID, "--after", repair.ID, "--version", version, "--request-key", "wait-1")
	s.must("task", "wait", task.ID, "--after", repair.ID, "--version", version, "--request-key", "wait-1")
	if got := f.get(task.ID); got.State != "todo" || got.Held || len(got.Depends) != 1 || got.Depends[0] != repair.ID {
		t.Fatalf("after the wait: %+v", got)
	}
	f.passes(3)
	if w := s.h.tmux.window(s.name); w != nil {
		t.Errorf("the waiting session's window is still open: %+v", w)
	}
	if got := f.originAt(s.branch); got != head {
		t.Errorf("origin has %s at %s, want the commit the session left, %s", s.branch, got, head)
	}
	if got := f.attempts(task.ID); len(got) != 1 || got[0].Reason != control.EndWaiting {
		t.Fatalf("attempts while it waits: %+v", got)
	}
	if got := f.attempts(repair.ID); len(got) != 1 {
		t.Fatalf("the repair's attempts: %+v\n%s", got, f.logs)
	}

	f.stop()
	f.start()
	f.mustOperator("host", "pause", s.h.name)
	f.mustOperator("task", "state", repair.ID, "--version", fmt.Sprint(f.get(repair.ID).Version), "--state", "done")
	f.passes(3)
	if got := f.attempts(task.ID); len(got) != 2 || got[1].State != "running" || got[1].Host == s.h.name {
		t.Fatalf("attempts after the repair: %+v, want one more, on the other host\n%s", got, f.logs)
	}
	resumesOn(t, f.session(task), s.branch, head)
}
