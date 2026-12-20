package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// uncleanedNotice is the legacy release's notice of an overdue cleanup.
const uncleanedNotice = "was released without confirming cleanup"

// In legacy, an overdue cleanup is released at CleanupWait with today's
// notice: nothing is diagnosed and no incident opens.
func TestLegacyReleasesAnOverdueCleanupAsToday(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Legacy)
	r.passTo(t, reconcile.CleanupWait+time.Minute)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) || r.told(t, uncleanedNotice) != 1 {
		t.Fatalf("attempt %s, outcomes %v, notices %d", at.State, r.h.outcomes, r.told(t, uncleanedNotice))
	}
	if n := len(r.incidents(t)); n != 0 || r.h.calls() != 0 || r.h.workCalls != 0 {
		t.Fatalf("%d incidents, %d diagnoses, %d work checks in legacy", n, r.h.calls(), r.h.workCalls)
	}
	if r.coordinating(t) {
		t.Error("the done plan kept coordinating after its cleanup")
	}
}

// In advise, an overdue cleanup is recommended and nothing else: the
// session stays, and legacy's release waits while recovery handles it.
func TestAdviseRecommendsAnOverdueCleanupAndMutatesNothing(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Advise)
	r.answer(recovery.RetryCleanup, 10)
	r.passTo(t, reconcile.CleanupWait+2*time.Minute)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseOverdue || len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionProposed {
		t.Fatalf("incident %+v", inc)
	}
	if at := r.attempt(t); at.State == "ended" || len(r.h.released) != 0 || r.told(t, uncleanedNotice) != 0 || r.h.workCalls != 0 {
		t.Fatalf("advise acted: attempt %s, released %v, notices %d, work checks %d", at.State, r.h.released, r.told(t, uncleanedNotice), r.h.workCalls)
	}
	if r.told(t, "Recovery recommends retry-cleanup") != 1 {
		t.Errorf("no recommendation: %+v", operatorNotices(t, r.c, r.task.ID))
	}
	if !r.coordinating(t) {
		t.Error("the done plan stopped, abandoning the window recovery handles")
	}
}

// A session a background job keeps busy is not released while recovery
// waits on it; once the job ends and it reports its cleanup, legacy
// releases it, with no notice of a job, and the incident closes.
func TestABackgroundJobAtReleaseWaits(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Auto)
	r.background(true)
	r.answer(recovery.Wait, 10)
	r.passTo(t, reconcile.CleanupWait+3*time.Minute)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseBackground || inc.State == control.IncidentClosed || len(inc.Rounds) != 1 {
		t.Fatalf("incident %+v", inc)
	}
	if len(r.h.released) != 0 || r.told(t, "background job") != 0 {
		t.Fatalf("released %v while waiting", r.h.released)
	}
	r.background(false)
	reportCleaned(t, r.c, r.worker, r.task.ID, "")
	r.passTo(t, reconcile.CleanupWait+5*time.Minute)
	inc = r.only(t)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) || r.told(t, "background job") != 0 {
		t.Fatalf("attempt %s, outcomes %v, notices %+v", at.State, r.h.outcomes, operatorNotices(t, r.c, r.task.ID))
	}
	if inc.State != control.IncidentClosed || !strings.Contains(inc.Reason, "no longer observed") || len(inc.Actions) != 0 {
		t.Fatalf("incident %+v", inc)
	}
}

// A release failing on a transient error is retried by legacy each pass,
// then, failing for ReleaseFailWait, handled by recovery, which retries it
// once the host shows nothing unique in the run: it succeeds, verifies
// and closes the incident.
func TestAFailedReleaseOnATransientErrorIsRetried(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Auto)
	reportCleaned(t, r.c, r.worker, r.task.ID, "")
	r.h.fails = 1000
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, reconcile.ReleaseFailWait+2*time.Minute)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseReleaseFailed || r.attempt(t).State == "ended" {
		t.Fatalf("incident %+v, attempt %s", inc, r.attempt(t).State)
	}
	tries := 1000 - r.h.fails
	r.h.fails = 0
	r.passTo(t, reconcile.ReleaseFailWait+4*time.Minute)
	inc = r.only(t)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) || r.h.workCalls != 1 {
		t.Fatalf("attempt %s, outcomes %v, work checks %d", at.State, r.h.outcomes, r.h.workCalls)
	}
	if inc.State != control.IncidentClosed || !strings.HasPrefix(inc.Reason, "recovered: ") || len(inc.Actions) != 1 ||
		inc.Actions[0].Action != string(recovery.RetryCleanup) || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("incident %+v", inc)
	}
	if tries < int(reconcile.ReleaseFailWait/time.Minute) || tries > int(reconcile.ReleaseFailWait/time.Minute)+2 {
		t.Errorf("legacy retried %d times before recovery took the release over", tries)
	}
}

// A run with commits origin lacks is never cleaned up: the retry checks
// its work and refuses, so the next round preserves it, closing its window
// and keeping its worktree and branch, and escalates once.
func TestUnpushedCommitsArePreservedAndEscalated(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Auto)
	r.h.work = hostops.Work{Head: "b0b0b0b0", Problem: hostops.IssueUnpublished}
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, reconcile.CleanupWait+time.Minute)
	inc := r.only(t)
	if len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionFailed || !strings.Contains(inc.Actions[0].Result, "commits on its branch that origin lacks") {
		t.Fatalf("incident %+v", inc)
	}
	if len(r.h.released) != 0 {
		t.Fatalf("released %v with unpushed commits", r.h.released)
	}
	r.answer(recovery.Preserve, 5)
	r.passTo(t, reconcile.CleanupWait+5*time.Minute)
	inc = r.only(t)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunStopped}) {
		t.Fatalf("attempt %s, outcomes %v: want the window closed, the worktree and branch kept; incident %+v", at.State, r.h.outcomes, inc)
	}
	if inc.Escalated.IsZero() || r.told(t, "kept "+r.task.ID+"'s worktree and branch task/demo-3") != 1 || r.told(t, uncleanedNotice) != 0 {
		t.Fatalf("incident %+v, notices %+v", inc, operatorNotices(t, r.c, r.task.ID))
	}
	r.passTo(t, reconcile.CleanupWait+8*time.Minute)
	if !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunStopped}) || r.told(t, "hands its cleanup incident") != 1 {
		t.Fatalf("after the escalation: outcomes %v, notices %+v", r.h.outcomes, operatorNotices(t, r.c, r.task.ID))
	}
}

// A live window of the task's name on a host where no attempt of it runs
// is an orphan: recovery refuses to clean it up, whatever its diagnosis
// says, and escalates once its rounds are spent; nothing is released.
func TestAnOrphanedWindowEscalatesAndNothingIsDeleted(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.c.Recovery = []RecoveryClass{CleanupRecovery()}
	r.pass(t)
	at := r.current(t)
	if at.State != "running" || at.Host != "devbox" {
		t.Fatalf("attempt %+v", at)
	}
	name := sessionName("owner/demo", control.Number(r.task.ID))
	r.mac.status.Windows = append(r.mac.status.Windows, hostops.Window{Name: name, ID: "@9", Alive: true, State: "waiting"})
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, 40*time.Minute)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseOrphan || inc.Generation != "mac/@9" || inc.Escalated.IsZero() || len(inc.Actions) != 0 {
		t.Fatalf("incident %+v", inc)
	}
	for _, round := range inc.Rounds[:len(inc.Rounds)-1] {
		if !strings.Contains(round.Outcome, "never closes or removes a window no attempt owns") {
			t.Errorf("round %+v was not refused", round)
		}
	}
	if len(r.mac.released) != 0 || len(r.devbox.released) != 0 || len(r.mac.status.Windows) != 1 || r.current(t).ID != at.ID {
		t.Fatalf("released mac %v, devbox %v; mac windows %v", r.mac.released, r.devbox.released, r.mac.status.Windows)
	}
	if n := r.toOperator(t, r.task.ID, "hands its cleanup incident"); n != 1 {
		t.Fatalf("%d escalations", n)
	}
}

// A run whose work its host cannot check, or whose branch is not
// recorded, is not released by a retry: what it holds is unknown.
func TestARetryReleasesNothingItCannotCheck(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(*cleanupRig){
		"check failed": func(r *cleanupRig) { r.h.workErr = errors.New("cannot verify run and branch") },
		"no branch": func(r *cleanupRig) {
			mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
				item, _ := tx.Item(r.task.ID)
				at, _ := tx.Attempt(item.Attempt)
				at.Branch = ""
				tx.PutAttempt(at)
				return nil
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCleanupRig(t, recovery.Auto)
			setup(r)
			r.answer(recovery.RetryCleanup, 5)
			r.passTo(t, reconcile.CleanupWait+time.Minute)
			inc := r.only(t)
			if len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionFailed || !strings.Contains(inc.Actions[0].Result, "whatever its run holds") {
				t.Fatalf("incident %+v", inc)
			}
			if len(r.h.released) != 0 {
				t.Fatalf("released %v", r.h.released)
			}
		})
	}
}

// An overdue cleanup recovery retries is released as legacy releases it,
// telling the operator once, in legacy's words, that it never confirmed
// its cleanup and where it ran.
func TestARetriedOverdueCleanupTellsTheOperatorOnce(t *testing.T) {
	t.Parallel()
	legacy := newCleanupRig(t, recovery.Legacy)
	legacy.passTo(t, reconcile.CleanupWait+time.Minute)
	r := newCleanupRig(t, recovery.Auto)
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, reconcile.CleanupWait+3*time.Minute)
	body := func(r *cleanupRig) string {
		for _, u := range operatorNotices(t, r.c, r.task.ID) {
			if strings.Contains(u.Body, uncleanedNotice) {
				return u.Body
			}
		}
		return ""
	}
	if got, want := body(r), body(legacy); got != want || !strings.Contains(want, "worktree /w/demo-3") {
		t.Errorf("recovery's notice %q, legacy's %q", got, want)
	}
	inc := r.only(t)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) || inc.State != control.IncidentClosed {
		t.Fatalf("attempt %s, outcomes %v, incident %+v", at.State, r.h.outcomes, inc)
	}
	if n := r.told(t, uncleanedNotice); n != 1 {
		t.Fatalf("%d uncleaned notices: %+v", n, operatorNotices(t, r.c, r.task.ID))
	}
}

// A run of failed releases ends once a release is not tried for a while:
// two failures far apart are not a release failing all along.
func TestAGapEndsARunOfFailedReleases(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c := &Coordinator{Service: control.Service{Now: func() time.Time { return now }}}
	c.releaseFailed("a1", errors.New("tmux is busy"))
	now = now.Add(time.Hour)
	c.releaseFailed("a1", errors.New("tmux is busy"))
	if f := c.releaseFailure("a1"); f.Failing() || !f.Since.Equal(now) {
		t.Fatalf("failure %+v after a gap", f)
	}
	for range 10 {
		now = now.Add(time.Minute)
		c.releaseFailed("a1", errors.New("tmux is busy"))
	}
	if f := c.releaseFailure("a1"); !f.Failing() {
		t.Fatalf("failure %+v after ten minutes of failing", f)
	}
	since := c.releaseFailure("a1").Since
	now = now.Add(time.Hour)
	c.releaseFailed("a1", errors.New("tmux is busy"))
	if f := c.releaseFailure("a1"); !f.Failing() || !f.Since.Equal(since) {
		t.Fatalf("failure %+v: a gap ended a run that reached its wait", f)
	}
	c.releaseFailed("a2", &remote.UnreachableError{Host: "devbox"})
	c.releaseDone("a1")
	if c.releaseFailure("a1") != nil || c.releaseFailure("a2") != nil {
		t.Fatal("a release that succeeded, or reached no host, is remembered as failing")
	}
}

// A release recovery retries after a long wait, failing again, keeps its
// incident: later rounds decide until its interventions are spent and it
// escalates, rather than closing as no longer observed.
func TestAFailedRetryAfterALongWaitKeepsItsIncident(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Auto)
	reportCleaned(t, r.c, r.worker, r.task.ID, "")
	r.h.fails = 1000
	r.answer(recovery.Wait, 8)
	r.passTo(t, reconcile.ReleaseFailWait+3*time.Minute)
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, reconcile.ReleaseFailWait+30*time.Minute)
	inc := r.only(t)
	if inc.Escalated.IsZero() || len(inc.Rounds) < 3 || len(inc.Actions) != 2 || strings.Contains(inc.Reason, "no longer observed") {
		t.Fatalf("incident %s escalated %v, %d rounds, %d actions, reason %q", inc.State, inc.Escalated, len(inc.Rounds), len(inc.Actions), inc.Reason)
	}
}

// A preserve whose window will not close escalates at once, telling the
// operator nothing was touched.
func TestAPreserveThatCannotCloseItsWindowEscalates(t *testing.T) {
	t.Parallel()
	r := newCleanupRig(t, recovery.Auto)
	reportCleaned(t, r.c, r.worker, r.task.ID, "")
	r.h.fails = 1000
	r.answer(recovery.Preserve, 5)
	r.passTo(t, reconcile.ReleaseFailWait+4*time.Minute)
	if inc := r.only(t); inc.Escalated.IsZero() || r.told(t, "could not close") != 1 {
		t.Fatalf("incident %+v, notices %+v", inc, operatorNotices(t, r.c, r.task.ID))
	}
}

// In advise, a diagnosis auto would refuse is never recommended: the
// operator is not invited to close a window no attempt owns.
func TestAdviseRecommendsNothingAutoRefuses(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Advise)
	r.c.Recovery = []RecoveryClass{CleanupRecovery()}
	r.pass(t)
	name := sessionName("owner/demo", control.Number(r.task.ID))
	r.mac.status.Windows = append(r.mac.status.Windows, hostops.Window{Name: name, ID: "@9", Alive: true, State: "waiting"})
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, 10*time.Minute)
	inc := r.only(t)
	if len(inc.Rounds) == 0 || !strings.Contains(inc.Rounds[0].Outcome, "superseded: recovery never closes") {
		t.Fatalf("incident %+v", inc)
	}
	if n := r.toOperator(t, r.task.ID, "Recovery recommends"); n != 0 {
		t.Fatalf("%d recommendations", n)
	}
}

// The failure memory keeps a session's failures apart from its kept
// run's, and forgets a session's once its attempt ended.
func TestTheFailureMemoryKeepsKeptRunsApart(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c := &Coordinator{Service: control.Service{Now: func() time.Time { return now }}}
	for range 12 {
		c.releaseFailed("a1", errors.New("tmux is busy"))
		now = now.Add(time.Minute)
	}
	running := reconcile.Item{Item: control.Item{ID: "t1"}, Current: control.Attempt{ID: "a1", State: "running"}}
	if !c.failureOf(running).Failing() {
		t.Fatal("a running session's failing release forgotten")
	}
	ended := running
	ended.Current.State = "ended"
	if c.failureOf(ended) != nil || c.releaseFailure("a1") != nil {
		t.Fatal("an ended session's failures held as its kept run's")
	}
	c.releaseFailed(keptKey("a1"), errors.New("worktree busy"))
	if f := c.failureOf(ended); f == nil || f.Err != "worktree busy" {
		t.Fatalf("kept failure %+v", f)
	}
}
