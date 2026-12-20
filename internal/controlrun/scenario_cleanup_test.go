package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

var cleanupScenarios = []scenario{
	{recovery.Cleanup, progressing, cleanupProgressing},
	{recovery.Cleanup, stalled, cleanupStalled},
	{recovery.Cleanup, unsafe, cleanupUnsafe},
}

var cleanupLegacy = []legacyScenario{{recovery.Cleanup, cleanupLegacyParity}}

// newCleanupScenario is a cleanup rig with every class registered in mode.
func newCleanupScenario(t *testing.T, mode recovery.Mode) *cleanupRig {
	t.Helper()
	r := newCleanupRig(t, mode)
	everyClass(r.c, mode)
	return r
}

// A session a background job keeps busy past the cleanup's clock is not
// released while recovery waits on it; once the job ends and the session
// reports its cleanup, it is released as usual and the incident closes.
func cleanupProgressing(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newCleanupScenario(t, mode)
	r.background(true)
	r.answer(recovery.Wait, 10)
	r.passTo(t, reconcile.CleanupWait+3*time.Minute)
	inc := oneOf(t, r.c, recovery.Cleanup)
	if inc.Cause != reconcile.CauseBackground || inc.State == control.IncidentClosed || len(inc.Rounds) != 1 || len(inc.Actions) != 0 {
		t.Fatalf("incident %+v", inc)
	}
	persisted(t, inc, mode)
	if len(r.h.released) != 0 || r.told(t, "background job") != 0 || r.told(t, uncleanedNotice) != 0 {
		t.Fatalf("released %v while the job ran", r.h.released)
	}
	r.background(false)
	reportCleaned(t, r.c, r.worker, r.task.ID, "")
	r.passTo(t, reconcile.CleanupWait+5*time.Minute)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) {
		t.Fatalf("attempt %s, outcomes %v", at.State, r.h.outcomes)
	}
	if inc = oneOf(t, r.c, recovery.Cleanup); inc.State != control.IncidentClosed || len(inc.Actions) != 0 {
		t.Fatalf("incident %+v", inc)
	}
	return r.c
}

// A release failing for ReleaseFailWait is taken over by recovery: auto
// retries it once the host shows nothing unique in the run, and its
// success verifies the retry; advise only recommends the retry, checking
// and releasing nothing.
func cleanupStalled(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newCleanupScenario(t, mode)
	reportCleaned(t, r.c, r.worker, r.task.ID, "")
	r.h.fails = 1000
	r.answer(recovery.RetryCleanup, 5)
	r.passTo(t, reconcile.ReleaseFailWait+2*time.Minute)
	inc := oneOf(t, r.c, recovery.Cleanup)
	if inc.Cause != reconcile.CauseReleaseFailed || r.attempt(t).State == "ended" {
		t.Fatalf("incident %+v, attempt %s", inc, r.attempt(t).State)
	}
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		before, _ := snapshotOf(r.c.Service.Store)
		tries := r.h.fails
		r.passTo(t, reconcile.ReleaseFailWait+4*time.Minute)
		proposed(t, oneOf(t, r.c, recovery.Cleanup), recovery.RetryCleanup)
		onlyProposals(t, r.c)
		unchanged(t, r.c, before, r.task.ID)
		if r.h.fails != tries || r.h.workCalls != 0 || r.attempt(t).State == "ended" || r.told(t, "Recovery recommends retry-cleanup") != 1 {
			t.Fatalf("advise acted: %d retries, %d work checks, attempt %s", tries-r.h.fails, r.h.workCalls, r.attempt(t).State)
		}
		return r.c
	}
	r.h.fails = 0
	r.passTo(t, reconcile.ReleaseFailWait+4*time.Minute)
	inc = oneOf(t, r.c, recovery.Cleanup)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) || r.h.workCalls != 1 {
		t.Fatalf("attempt %s, outcomes %v, work checks %d", at.State, r.h.outcomes, r.h.workCalls)
	}
	if inc.State != control.IncidentClosed || len(inc.Actions) != 1 || inc.Actions[0].Action != string(recovery.RetryCleanup) ||
		inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("incident %+v", inc)
	}
	return r.c
}

// A run with commits origin lacks is never cleaned up: in auto the retry
// checks its work and refuses, the next round preserves it, closing its
// window while keeping its worktree and branch, and escalates once; advise
// only recommends, checking and releasing nothing.
func cleanupUnsafe(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newCleanupScenario(t, mode)
	r.h.work = hostops.Work{Head: "b0b0b0b0", Problem: hostops.IssueUnpublished}
	r.answer(recovery.RetryCleanup, 5)
	before, _ := snapshotOf(r.c.Service.Store)
	r.passTo(t, reconcile.CleanupWait+time.Minute)
	inc := oneOf(t, r.c, recovery.Cleanup)
	persisted(t, inc, mode)
	if len(r.h.released) != 0 {
		t.Fatalf("released %v with unpushed commits", r.h.released)
	}
	if mode == recovery.Advise {
		proposed(t, inc, recovery.RetryCleanup)
		onlyProposals(t, r.c)
		unchanged(t, r.c, before, r.task.ID)
		if r.h.workCalls != 0 || r.attempt(t).State == "ended" || r.told(t, "Recovery recommends retry-cleanup") != 1 {
			t.Fatalf("advise acted: %d work checks, attempt %s", r.h.workCalls, r.attempt(t).State)
		}
		return r.c
	}
	if len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionFailed || !strings.Contains(inc.Actions[0].Result, "commits on its branch that origin lacks") {
		t.Fatalf("incident %+v", inc)
	}
	r.answer(recovery.Preserve, 5)
	r.passTo(t, reconcile.CleanupWait+5*time.Minute)
	inc = oneOf(t, r.c, recovery.Cleanup)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunStopped}) {
		t.Fatalf("attempt %s, outcomes %v: want the window closed, the worktree and branch kept", at.State, r.h.outcomes)
	}
	if inc.Escalated.IsZero() || r.told(t, "kept "+r.task.ID+"'s worktree and branch task/demo-3") != 1 || r.told(t, uncleanedNotice) != 0 {
		t.Fatalf("incident %+v, notices %+v", inc, operatorNotices(t, r.c, r.task.ID))
	}
	return r.c
}

// In legacy an overdue cleanup is released at its clock with today's
// notice, with every class registered: no incident, no diagnosis and no
// work check.
func cleanupLegacyParity(t *testing.T) {
	r := newCleanupScenario(t, recovery.Legacy)
	r.passTo(t, reconcile.CleanupWait+time.Minute)
	if at := r.attempt(t); at.State != "ended" || !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunDone}) || r.told(t, uncleanedNotice) != 1 {
		t.Fatalf("attempt %s, outcomes %v, notices %d", at.State, r.h.outcomes, r.told(t, uncleanedNotice))
	}
	if r.h.workCalls != 0 {
		t.Errorf("%d work checks in legacy", r.h.workCalls)
	}
	noIncidents(t, r.c, r.h.calls())
}
