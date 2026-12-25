package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// merged is a task whose PR the coordinator has just merged, its session
// waiting in its window, and that session's credential.
func merged(t *testing.T) (*Coordinator, *merger, control.Item, control.Actor) {
	t.Helper()
	c, m, task, worker := requested(t, reply(hostops.CodeMerged, "merged at "+reviewedHead))
	c.Wake = func(reconcile.Session, string) error { return nil }
	m.status.Windows[0].State = "waiting"
	m.status.Runs[0].Record.Worktree, m.status.Runs[0].Record.Branch = "/w/demo-3", "task/demo-3"
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[task.ID].State != "done" || len(m.released) != 0 {
		t.Fatalf("task %s, released %v: want merged and kept for its cleanup turn", st.Items[task.ID].State, m.released)
	}
	return c, m, task, worker
}

func reportCleaned(t *testing.T, c *Coordinator, worker control.Actor, id, left string) {
	t.Helper()
	if _, err := c.Service.Execute(worker, control.Request{Op: "cleaned", ID: id, Body: left, Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
}

func releaseTexts(t *testing.T, c *Coordinator, id string) []string {
	t.Helper()
	var out []string
	for _, u := range operatorNotices(t, c, id) {
		if !strings.Contains(u.Body, "merged outside engine") {
			out = append(out, u.Body)
		}
	}
	return out
}

// A session that reports its cleanup is released on the next pass, as a done
// task's release, and the operator is not told.
func TestACleanedSessionIsReleasedAtOnce(t *testing.T) {
	t.Parallel()
	c, m, task, worker := merged(t)
	reportCleaned(t, c, worker, task.ID, "")
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if !slices.Equal(m.outcomes, []hostops.Outcome{hostops.RunDone}) || st.Attempts[st.Items[task.ID].Attempt].State != "ended" {
		t.Fatalf("outcomes %v, attempt %s", m.outcomes, st.Attempts[st.Items[task.ID].Attempt].State)
	}
	if !slices.Equal(m.heads, []string{reviewedHead}) {
		t.Errorf("released with heads %v, want the merged head %s", m.heads, reviewedHead)
	}
	if n := releaseTexts(t, c, task.ID); len(n) != 0 {
		t.Fatalf("notices %q, want none", n)
	}
}

// What the session left is recorded once on the task's thread, addressed to
// no one: not in the operator's inbox. The host's note on the release, such
// as the repo's own worktree release failing, reaches the operator once.
func TestLeftoversStayOnTheThreadAndReleaseNotesReachTheOperatorOnce(t *testing.T) {
	t.Parallel()
	c, m, task, worker := merged(t)
	m.note = "the repo's worktree release for task/demo-3: no answer within 2m0s"
	reportCleaned(t, c, worker, task.ID, "a docker volume")
	pass(t, c)
	pass(t, c)
	want := []string{"Releasing demo-3 on host devbox left a note.\n\nthe repo's worktree release for task/demo-3: no answer within 2m0s"}
	if got := releaseTexts(t, c, task.ID); !slices.Equal(got, want) {
		t.Fatalf("operator notices %q, want %q", got, want)
	}
	thread, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "updates", ID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	var left []control.Update
	for _, u := range thread.Updates {
		if u.Author == "coordinator" && u.Notice == control.NoticeCleanup {
			left = append(left, u)
		}
	}
	if len(left) != 1 || left[0].Recipient != "" || left[0].Kind != "say" || left[0].Lead != "demo-3 cleaned up after "+task.ID+" merged, but left something on host devbox." ||
		left[0].Detail != "a docker volume" || left[0].Body != control.JoinParts(left[0].Parts) {
		t.Fatalf("thread notes %+v, want one with no recipient naming what was left", left)
	}
	inbox, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "inbox"})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range inbox.Updates {
		if u.Notice == control.NoticeCleanup || strings.Contains(u.Body, "docker volume") {
			t.Errorf("the inbox carries the leftover: %+v", u)
		}
	}
}

// A session whose window is gone without a report is released at once, and
// the operator is told where to look.
func TestAGoneSessionWithoutAReportIsReleasedAndTold(t *testing.T) {
	t.Parallel()
	c, m, task, _ := merged(t)
	m.status.Windows = nil
	pass(t, c)
	pass(t, c)
	want := []string{"demo-3 was released without confirming cleanup after " + task.ID + " merged.\n\nhost devbox, worktree /w/demo-3, branch task/demo-3"}
	if got := releaseTexts(t, c, task.ID); !slices.Equal(got, want) || !slices.Equal(m.released, []string{"demo-3"}) {
		t.Fatalf("notices %q, released %v; want %q", got, m.released, want)
	}
}

// A session still in a turn at the cap is noticed once and kept; once it
// goes idle it is released, without a second notice for the same wait.
func TestABusySessionIsNoticedAtTheCapThenReleasedWhenIdle(t *testing.T) {
	t.Parallel()
	c, m, task, _ := merged(t)
	m.status.Windows[0].State = "working"
	later(c, reconcile.CleanupCap)
	pass(t, c)
	pass(t, c)
	if got := releaseTexts(t, c, task.ID); len(got) != 1 || !strings.Contains(got[0], "is still in a turn") || len(m.released) != 0 {
		t.Fatalf("notices %q, released %v; want one cap notice and the window kept", got, m.released)
	}
	m.status.Windows[0].State = "waiting"
	pass(t, c)
	if got := releaseTexts(t, c, task.ID); len(got) != 2 || !strings.Contains(got[1], "was released without confirming cleanup") || !slices.Equal(m.released, []string{"demo-3"}) {
		t.Fatalf("notices %q, released %v", got, m.released)
	}
}

// A merged task's session that nothing will release is stuck until it moves:
// one hung in its cleanup turn, and one still at its limit after a continue.
func TestAMergedTasksSessionThatNeverEndsIsStuck(t *testing.T) {
	t.Parallel()
	c, m, task, _ := merged(t)
	c.Resume = func(reconcile.Session, func(string) error) error { return nil }
	w := &m.status.Windows[0]
	w.State, w.LastActivity = session.StateWorking, c.now().Unix()
	later(c, reconcile.QuietWait-time.Minute)
	pass(t, c)
	wantStuck(t, c, "busy past the cap")
	later(c, time.Minute)
	pass(t, c)
	wantStuck(t, c, "hung", task.ID+"/quiet")

	w.State, w.ResetsAt = session.StateLimited, c.now().Add(-time.Hour).Unix()
	pass(t, c)
	wantStuck(t, c, "limited, and told to continue")
	later(c, 10*time.Minute)
	pass(t, c)
	wantStuck(t, c, "still limited after the continue", task.ID+"/blocked")

	w.State, w.ResetsAt = "waiting", 0
	pass(t, c)
	wantStuck(t, c, "idle, so released")
}
