package controlrun

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// holdTurn has the task hold its repository's finalisation turn, its
// deadline now, and queues t90's own PR, which merges at once while the
// task's checks stay pending.
func (r *mergeRig) holdTurn(t *testing.T) {
	t.Helper()
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(r.task.ID)
		repo, _ := tx.Item(item.Repo)
		repo.Final = &control.Finalisation{Holder: &control.FinalTurn{Task: item.ID, Plan: item.Plan, Attempt: item.Attempt,
			Granted: r.now.Add(-control.FinalTurnWait), Deadline: r.now}}
		tx.PutItem(repo)
		return nil
	})
	queuedTask(t, r.c, r.task.Repo, r.task.Plan, "t90")
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		e, _ := tx.QueueEntry("t90")
		e.PR = secondPR
		tx.PutQueueEntry(e)
		return nil
	})
	r.m.reply = func(req hostops.MergeRequest) (hostops.Merged, error) {
		if req.PR == control.PRNumber(secondPR) {
			return hostops.Merged{Outcome: hostops.MergeDone, Code: hostops.CodeMerged, Reason: "merged"}, nil
		}
		return hostops.Merged{Outcome: hostops.MergePending, Code: hostops.CodePendingChecks, Reason: "check test is still running"}, nil
	}
}

// holder is the task holding the repository's finalisation turn, or "".
func (r *mergeRig) holder(t *testing.T) string {
	t.Helper()
	st, _ := snapshotOf(r.c.Service.Store)
	if h := control.Final(st.Items[r.task.Repo]).Holder; h != nil {
		return h.Task
	}
	return ""
}

// A finalisation turn past its deadline is kept while recovery handles
// it, and pauses the queue no longer: another PR merges. In legacy the
// sweep releases it as before.
func TestAnOverdueFinalTurnIsKeptWithoutPausingTheQueue(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.holdTurn(t)
	// One merge call per pass: the task's own pending one, then t90's.
	r.pass(t)
	r.pass(t)
	st, _ := snapshotOf(r.c.Service.Store)
	inc := r.only(t)
	if r.holder(t) != r.task.ID || inc.Cause != reconcile.CauseFinalTurn || st.Items["t90"].State != "done" || r.d.calls() != 1 {
		t.Fatalf("holder %q, incident %+v, t90 %s", r.holder(t), inc, st.Items["t90"].State)
	}
	if _, ok := lastUpdate(t, r.c, r.task.ID, control.KindFinalReleased); ok {
		t.Fatal("the kept turn was released")
	}
	legacy := newMergeRig(t, recovery.Legacy, nil)
	legacy.holdTurn(t)
	legacy.pass(t)
	if legacy.holder(t) != "" || len(legacy.incidents(t)) != 0 {
		t.Fatalf("legacy kept the turn: %q", legacy.holder(t))
	}
	if _, ok := lastUpdate(t, legacy.c, legacy.task.ID, control.KindFinalReleased); !ok {
		t.Fatal("legacy released the turn without telling its task")
	}
}

// secondPR is another task's PR in the same repository.
var secondPR = fmt.Sprintf("https://github.com/owner/demo/pull/%d", 43)

// A turn another task waits for is never kept: the sweep releases it at
// its deadline and grants it to the waiter, as in legacy.
func TestAnOverdueFinalTurnWithAWaiterIsReleased(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.holdTurn(t)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(r.task.ID)
		repo, _ := tx.Item(item.Repo)
		repo.Final.Waiting = []control.FinalTurn{{Task: "t90", Plan: item.Plan, Attempt: "a90"}}
		tx.PutItem(repo)
		return nil
	})
	r.pass(t)
	if r.holder(t) == r.task.ID || len(r.incidents(t)) != 0 {
		t.Fatalf("holder %q, incidents %+v", r.holder(t), r.incidents(t))
	}
}

// Once its diagnoses are spent, an overdue turn's incident escalates once
// and the sweep releases the turn, as in legacy.
func TestAnOverdueFinalTurnIsReleasedOnceRecoveryEscalates(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.holdTurn(t)
	for range 8 {
		r.pass(t)
		r.advance(5 * time.Minute)
	}
	inc := r.only(t)
	if r.d.calls() != 3 || inc.Escalated.IsZero() || r.holder(t) != "" {
		t.Fatalf("%d diagnoses, holder %q, incident %+v", r.d.calls(), r.holder(t), inc)
	}
	if u, ok := lastUpdate(t, r.c, r.task.ID, control.KindFinalReleased); !ok || !strings.Contains(u.Body, "deadline") {
		t.Fatalf("release %+v", u)
	}
}

// A wake on an overdue turn tells its holder about the turn; a rework
// returns the task to running, after which the sweep releases the turn.
// Neither is progress: the rework fails at its next check and the
// incident closes, its budget unspent by nothing and not reset.
func TestAnOverdueFinalTurnIsWokenThenReworked(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	actions := []recovery.Action{recovery.Wake, recovery.Rework}
	r.d.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		a := actions[0]
		actions = actions[1:]
		return decide(a, 10)(b)
	}
	r.holdTurn(t)
	r.pass(t)
	r.pass(t)
	if got := r.said(t, "say", "Recovery: your finalisation turn is held"); len(got) != 1 || !strings.Contains(got[0], "request its delivery again") {
		t.Fatalf("wake %v", got)
	}
	// The wake fails; the next round decides rework; the pass after that
	// applies it; the next pass's sweep releases the turn.
	r.advance(10 * time.Minute)
	for range 4 {
		r.pass(t)
	}
	if r.state(t) != "running" || r.holder(t) != "" || r.only(t).State != control.IncidentVerifying {
		t.Fatalf("task %s, holder %q, incident %+v", r.state(t), r.holder(t), r.only(t))
	}
	r.advance(10 * time.Minute)
	r.pass(t)
	r.pass(t)
	inc := r.only(t)
	var budget control.RecoveryBudget
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error { budget = tx.RecoveryBudget("merge", r.task.ID); return nil })
	if inc.State != control.IncidentClosed || inc.Actions[1].Status != control.ActionFailed || budget.Rounds != 2 || !budget.Reset.IsZero() {
		t.Fatalf("incident %+v, budget %+v", inc, budget)
	}
}
