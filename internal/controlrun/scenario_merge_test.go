package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

var mergeScenarios = []scenario{
	{recovery.Merge, progressing, mergeProgressing},
	{recovery.Merge, stalled, mergeStalled},
	{recovery.Merge, unsafe, mergeUnsafe},
}

var mergeLegacy = []legacyScenario{{recovery.Merge, mergeLegacyParity}}

// newMergeScenario is a merge rig with every class registered in mode.
func newMergeScenario(t *testing.T, mode recovery.Mode) *mergeRig {
	t.Helper()
	r := newMergeRig(t, mode, nil)
	everyClass(r.c, mode)
	return r
}

// A slow head whose checks keep advancing keeps its request in its place
// past the checks' bound, while an unrelated task dispatches and a second
// PR in the repository merges during its diagnosis; its own merge then
// lands with no refusal.
func mergeProgressing(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newMergeScenario(t, mode)
	r.overdue(t, reconcile.CauseChecks)
	held, ok := r.entry(t)
	if !ok || held.Overdue != reconcile.CauseChecks {
		t.Fatalf("the request was not held: %+v", held)
	}
	r.pass(t)
	r.d.hold()
	r.advance(5 * time.Minute)
	pass(t, r.c)
	r.d.awaitCalls(t, 1)
	unrelatedDispatches(t, r)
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
		return hostops.Merged{Outcome: hostops.MergePending, Code: hostops.CodePendingChecks, Reason: "check lint is still running"}, nil
	}
	if err := r.c.queues(r.c.Config); err != nil {
		t.Fatal(err)
	}
	close(r.d.gate)
	r.c.state().wg.Wait()
	st, _ := snapshotOf(r.c.Service.Store)
	if st.Items["t90"].State != "done" {
		t.Fatalf("the second PR did not merge during the diagnosis: %s", st.Items["t90"].State)
	}
	r.advance(reconcile.CheckEvery)
	r.pass(t)
	if e, ok := r.entry(t); !ok || e.Seq != held.Seq || e.Overdue != reconcile.CauseChecks {
		t.Fatalf("the progressing request lost its place: %+v", e)
	}
	r.replies(hostops.CodeMerged, "merged at "+reviewedHead)
	r.advance(reconcile.CheckEvery)
	r.pass(t)
	inc := oneOf(t, r.c, recovery.Merge)
	if r.state(t) != "done" || inc.State != control.IncidentClosed || len(r.said(t, control.MergeRefused, "")) != 0 || len(inc.Actions) != 0 {
		t.Fatalf("task %s, incident %+v", r.state(t), inc)
	}
	return r.c
}

// unrelatedDispatches runs a second plan, with one task the held diagnosis
// is not about, and fails unless passes launch that task on the free slot
// while the diagnosis is still running.
func unrelatedDispatches(t *testing.T, r *mergeRig) {
	t.Helper()
	plan := execute(t, r.c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Unrelated", Repo: r.task.Repo, Body: "Requirements"}})
	other := execute(t, r.c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Unrelated", Repo: r.task.Repo,
		Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	plan = execute(t, r.c.Service, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	execute(t, r.c.Service, control.Request{Op: "run", ID: plan.ID, Version: plan.Version})
	launched := len(r.m.launches)
	for range 3 {
		pass(t, r.c)
	}
	st, _ := snapshotOf(r.c.Service.Store)
	if at := st.Attempts[st.Items[other.ID].Attempt]; at.ID == "" || len(r.m.launches) != launched+1 {
		t.Fatalf("an unrelated task did not dispatch during the diagnosis: %+v, %d launches", st.Items[other.ID], len(r.m.launches)-launched)
	}
	if inc := oneOf(t, r.c, recovery.Merge); inc.State != control.IncidentDiagnosing {
		t.Fatalf("the diagnosis ended before the dispatch: %+v", inc)
	}
}

// A stalled head is returned for corrective work in auto: the task runs
// again, its request withdrawn, never refused. Advise only proposes it:
// the request stays held and the task in review.
func mergeStalled(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newMergeScenario(t, mode)
	r.d.answer = decide(recovery.Rework, 10)
	r.overdue(t, reconcile.CauseChecks)
	before, _ := snapshotOf(r.c.Service.Store)
	r.pass(t)
	inc := oneOf(t, r.c, recovery.Merge)
	if len(r.said(t, control.MergeRefused, "")) != 0 {
		t.Fatal("a stalled head was refused")
	}
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		proposed(t, inc, recovery.Rework)
		onlyProposals(t, r.c)
		unchanged(t, r.c, before, r.task.ID)
		if e, ok := r.entry(t); !ok || e != before.Queue[r.task.ID] || len(operatorNotices(t, r.c, r.task.ID)) != 1 {
			t.Fatalf("advise: entry %+v", e)
		}
		return r.c
	}
	if _, ok := r.entry(t); ok || r.state(t) != "running" || len(r.said(t, control.MergeWithdrawn, "")) != 1 {
		t.Fatalf("rework: task %s", r.state(t))
	}
	if a := inc.Actions; len(a) != 1 || a[0].Action != string(recovery.Rework) || a[0].Status != control.ActionApplied {
		t.Fatalf("actions %+v", a)
	}
	r.rerequest(t, newHead)
	r.pass(t)
	if inc = oneOf(t, r.c, recovery.Merge); inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("after a request at a new head: %+v", inc)
	}
	return r.c
}

// A decision on a stale head is never applied: the executor requests a
// new reviewed head while the diagnosis runs, which closes the stale
// head's incident and ends its round, so the rework it answers is never
// recorded; the new request is left in place, and nothing is refused.
func mergeUnsafe(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newMergeScenario(t, mode)
	r.overdue(t, reconcile.CauseChecks)
	r.pass(t)
	r.d.answer = decide(recovery.Rework, 10)
	r.d.hold()
	r.advance(5 * time.Minute)
	pass(t, r.c)
	r.d.awaitCalls(t, 1)
	r.rerequest(t, newHead)
	close(r.d.gate)
	r.c.state().wg.Wait()
	before, _ := snapshotOf(r.c.Service.Store)
	r.pass(t)
	e, ok := r.entry(t)
	if !ok || e.Head != newHead || r.state(t) != "in-review" || len(r.said(t, control.MergeRefused, "")) != 0 {
		t.Fatalf("the new head's request: %+v (%v), task %s", e, ok, r.state(t))
	}
	unchanged(t, r.c, before, r.task.ID)
	inc := oneOf(t, r.c, recovery.Merge)
	if inc.State != control.IncidentClosed || len(inc.Actions) != 0 || outcomes(inc)[len(inc.Rounds)-1] != "incident closed" {
		t.Fatalf("the stale head's incident: %+v, rounds %q", inc, outcomes(inc))
	}
	return r.c
}

// In legacy an overdue head is refused at once, as before recovery, with
// every class registered: no incident and no diagnosis.
func mergeLegacyParity(t *testing.T) {
	r := newMergeScenario(t, recovery.Legacy)
	r.overdue(t, reconcile.CauseChecks)
	refusedOnce(t, r.c, r.task.ID, "check test is still running")
	noIncidents(t, r.c, r.d.calls())
}
