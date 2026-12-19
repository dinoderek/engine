package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// Every queue bound, outstayed in auto mode, holds the request in its
// place and opens one merge incident with a diagnosis; a wait keeps the
// entry, and the next check runs the next round.
func TestAnOverdueMergeRequestIsHeldAndDiagnosed(t *testing.T) {
	t.Parallel()
	for _, cause := range reconcile.QueueCauses {
		t.Run(cause, func(t *testing.T) {
			r := newMergeRig(t, recovery.Auto, nil)
			r.overdue(t, cause)
			e, ok := r.entry(t)
			inc := r.only(t)
			if !ok || e.Overdue != cause || inc.Cause != cause || inc.Target != r.task.ID || r.d.calls() != 1 {
				t.Fatalf("entry %+v (%v), incident %+v, %d diagnoses", e, ok, inc, r.d.calls())
			}
			if got := r.said(t, control.MergeRefused, ""); len(got) != 0 || len(operatorNotices(t, r.c, r.task.ID)) != 0 {
				t.Fatalf("refused anyway: %v", got)
			}
			r.pass(t)
			if inc = r.only(t); len(inc.Rounds) != 1 || inc.Rounds[0].Outcome != "wait" {
				t.Fatalf("rounds %+v", inc.Rounds)
			}
			r.advance(5 * time.Minute)
			r.pass(t)
			if after, ok := r.entry(t); !ok || after.Overdue != cause || after.Seq != e.Seq || r.d.calls() != 2 {
				t.Fatalf("after the next check: entry %+v, %d diagnoses", after, r.d.calls())
			}
		})
	}
}

// Checks that advance while held are progress the next check sees: the
// incident waits through them, and a merge that lands closes it with no
// refusal.
func TestAProgressingHeadKeepsItsRequestUntilItMerges(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.overdue(t, reconcile.CauseChecks)
	r.pass(t)
	r.replies(hostops.CodePendingChecks, "check lint is still running")
	r.advance(reconcile.CheckEvery)
	r.pass(t)
	if e, _ := r.entry(t); !strings.Contains(e.Reason, "check lint") || r.d.calls() != 1 {
		t.Fatalf("a new reading is not new evidence: entry %+v, %d diagnoses", e, r.d.calls())
	}
	r.replies(hostops.CodeMerged, "merged at "+reviewedHead)
	r.advance(reconcile.CheckEvery)
	r.pass(t)
	inc := r.only(t)
	if r.state(t) != "done" || inc.State != control.IncidentClosed || len(r.said(t, control.MergeRefused, "")) != 0 {
		t.Fatalf("task %s, incident %+v", r.state(t), inc)
	}
}

// A stalled head is woken first; still stalled at the wake's next check,
// it is returned for rework: the task runs again, its request withdrawn,
// and the incident closes recovered.
func TestAStalledHeadIsWokenThenReturnedForRework(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	actions := []recovery.Action{recovery.Wake, recovery.Rework}
	r.d.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		a := actions[0]
		actions = actions[1:]
		return decide(a, 10)(b)
	}
	r.m.status.Windows[0].State = "waiting"
	r.overdue(t, reconcile.CauseChecks)
	r.pass(t)
	if got := r.said(t, "say", "Recovery: your merge request is held"); len(got) != 1 || !strings.Contains(got[0], "checks stayed pending") ||
		!strings.Contains(got[0], "Find out why the checks do not finish") {
		t.Fatalf("wake %v", got)
	}
	if e, ok := r.entry(t); !ok || e.Overdue != reconcile.CauseChecks || r.state(t) != "in-review" {
		t.Fatalf("a wake changed the request: %+v", e)
	}
	// A failed merge call between is no progress: the wake stays unverified.
	r.m.reply = func(hostops.MergeRequest) (hostops.Merged, error) { return hostops.Merged{}, errGh }
	r.advance(reconcile.CheckEvery)
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentVerifying {
		t.Fatalf("a gh error verified the wake: %+v", inc)
	}
	r.replies(hostops.CodePendingChecks, "check test is still running")
	// At the wake's next check it failed; the next round decides rework,
	// and the pass after that applies it.
	r.advance(10*time.Minute - reconcile.CheckEvery)
	r.pass(t)
	r.pass(t)
	r.pass(t)
	if _, ok := r.entry(t); ok || r.state(t) != "running" || len(r.said(t, "say", "returned the task to running")) != 1 ||
		len(r.said(t, control.MergeWithdrawn, "")) != 1 || len(r.said(t, control.MergeRefused, "")) != 0 {
		t.Fatalf("rework: state %s", r.state(t))
	}
	// Running again is no progress yet; a request at a new head is.
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentVerifying {
		t.Fatalf("the rework verified itself: %+v", inc)
	}
	r.rerequest(t, newHead)
	r.pass(t)
	inc := r.only(t)
	if inc.State != control.IncidentClosed || len(inc.Actions) != 2 || inc.Actions[0].Status != control.ActionFailed ||
		inc.Actions[1].Status != control.ActionVerified || !strings.HasPrefix(inc.Reason, "recovered") {
		t.Fatalf("incident %+v", inc)
	}
	if len(r.woken) == 0 {
		t.Fatal("the executor was never woken")
	}
}

// A definitive answer follows today's rule with no diagnosis, even while
// recovery would handle a bound: a moved head is told to refresh, never
// merged; a closed or red PR is refused.
func TestADefinitiveAnswerFollowsTheNormalRule(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		code, kind string
		notices    int
	}{
		{hostops.CodeHeadMoved, control.MergeTurn, 0},
		{hostops.CodeClosed, control.MergeRefused, 1},
		{hostops.CodeRed, control.MergeRefused, 0},
		{hostops.CodeBlocked, control.MergeRefused, 1},
	} {
		t.Run(c.code, func(t *testing.T) {
			r := newMergeRig(t, recovery.Auto, nil)
			r.overdue(t, reconcile.CauseChecks)
			r.pass(t)
			r.replies(c.code, "said "+c.code)
			r.advance(reconcile.CheckEvery)
			r.pass(t)
			if got := r.said(t, c.kind, "said "+c.code); len(got) != 1 || len(operatorNotices(t, r.c, r.task.ID)) != c.notices || r.d.calls() != 1 {
				t.Fatalf("%s: %v, %d diagnoses", c.kind, got, r.d.calls())
			}
			if r.pass(t); r.only(t).State != control.IncidentClosed {
				t.Fatalf("incident %+v", r.only(t))
			}
			if e, ok := r.entry(t); c.code == hostops.CodeHeadMoved && (!ok || e.Phase != control.QueueRefresh || e.Overdue != "" || r.state(t) != "in-review") {
				t.Fatalf("a moved head was not told to refresh: %+v", e)
			}
		})
	}
}

// Advise recommends to the operator and changes nothing else: the request
// stays held as it was, the task in review, and no one else is told.
func TestAdviseRecommendsAMergeActionAndMutatesNothing(t *testing.T) {
	t.Parallel()
	for _, cause := range reconcile.QueueCauses {
		t.Run(cause, func(t *testing.T) {
			r := newMergeRig(t, recovery.Advise, nil)
			r.d.answer = decide(recovery.Rework, 10)
			r.overdue(t, cause)
			before, _ := r.entry(t)
			r.pass(t)
			after, ok := r.entry(t)
			if !ok || after != before || r.state(t) != "in-review" || len(r.said(t, "say", "")) != 0 {
				t.Fatalf("advise changed the request: %+v → %+v, task %s", before, after, r.state(t))
			}
			inc := r.only(t)
			if len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionProposed || len(operatorNotices(t, r.c, r.task.ID)) != 1 {
				t.Fatalf("incident %+v", inc)
			}
		})
	}
}

// In legacy, a registered merge class changes nothing: an
// overdue head is refused at once, with no incident or diagnosis.
func TestLegacyRefusesAnOverdueHeadAsBefore(t *testing.T) {
	t.Parallel()
	for cause, want := range map[string]string{reconcile.CauseChecks: "check test is still running", reconcile.CauseMergeable: "mergeable",
		reconcile.CauseHost: "unreachable", reconcile.CauseGh: "gh auth status", reconcile.CauseRefresh: "not refreshed"} {
		t.Run(cause, func(t *testing.T) {
			r := newMergeRig(t, recovery.Legacy, nil)
			r.overdue(t, cause)
			refusedOnce(t, r.c, r.task.ID, want)
			if len(r.incidents(t)) != 0 || r.d.calls() != 0 {
				t.Fatalf("legacy recovered: %+v", r.incidents(t))
			}
		})
	}
}

// While one request is under diagnosis, another PR in the repository
// merges.
func TestASecondPRMergesWhileTheFirstIsDiagnosed(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.overdue(t, reconcile.CauseChecks)
	r.pass(t)
	r.d.gate = make(chan struct{})
	r.advance(5 * time.Minute)
	pass(t, r.c)
	if r.only(t).State != control.IncidentDiagnosing {
		t.Fatalf("incident %+v", r.only(t))
	}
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
	for range 3 {
		if err := r.c.queues(r.c.Config); err != nil {
			t.Fatal(err)
		}
		r.advance(reconcile.CheckEvery)
	}
	close(r.d.gate)
	r.c.state().wg.Wait()
	st, _ := snapshotOf(r.c.Service.Store)
	if st.Items["t90"].State != "done" || st.Items[r.task.ID].State != "in-review" || st.Queue[r.task.ID].Overdue != reconcile.CauseChecks {
		t.Fatalf("t90 %s, held %+v", st.Items["t90"].State, st.Queue[r.task.ID])
	}
}

// A spent budget escalates once; the legacy handling then refuses the
// request, and the operator hears of the escalation once.
func TestASpentBudgetEscalatesOnceAndTheRefusalFollows(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.overdue(t, reconcile.CauseChecks)
	for range 8 {
		r.advance(5 * time.Minute)
		r.pass(t)
	}
	if got := r.d.calls(); got != 3 {
		t.Fatalf("%d diagnoses, want 3", got)
	}
	if _, ok := r.entry(t); ok || len(r.said(t, control.MergeRefused, "check test is still running")) != 1 {
		t.Fatal("the legacy refusal did not follow the escalation")
	}
	notes := 0
	for _, u := range operatorNotices(t, r.c, r.task.ID) {
		if strings.Contains(u.Body, "back to you") {
			notes++
		}
	}
	if notes != 1 || r.only(t).Escalated.IsZero() {
		t.Fatalf("%d escalation notices; incident %+v", notes, r.only(t))
	}
}

// A reading that flaps between bounds and back is no progress: the
// subject's budget is spent after max_diagnoses rounds, however many
// incidents it opens, and the legacy refusal follows.
func TestAFlappingReadingCannotResetTheBudget(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t, recovery.Auto, nil)
	r.d.answer = decide(recovery.Wake, 5)
	r.overdue(t, reconcile.CauseChecks)
	for i := range 60 {
		if _, ok := r.entry(t); !ok {
			break
		}
		if i%6 == 5 {
			r.replies(hostops.CodePendingMergeable, "unknown")
		} else {
			r.replies(hostops.CodePendingChecks, "check test is still running")
		}
		r.advance(reconcile.CheckEvery)
		r.pass(t)
	}
	if got := r.d.calls(); got > 3 {
		t.Fatalf("%d diagnoses, at most 3", got)
	}
	if _, ok := r.entry(t); ok || len(r.said(t, control.MergeRefused, "")) != 1 {
		t.Fatal("the legacy refusal did not follow the spent budget")
	}
}

// An executor that answers a wake or rework by requesting the same head
// again makes no progress: the budget is spent after max_diagnoses rounds,
// the operator is told once, and the legacy refusal follows.
func TestASameHeadRequestCannotResetTheBudget(t *testing.T) {
	t.Parallel()
	for _, action := range []recovery.Action{recovery.Wake, recovery.Rework} {
		t.Run(string(action), func(t *testing.T) {
			r := newMergeRig(t, recovery.Auto, nil)
			r.d.answer = decide(action, 5)
			r.overdue(t, reconcile.CauseChecks)
			told := 0
			for range 400 {
				if len(r.said(t, control.MergeRefused, "")) > 0 {
					break
				}
				// Each time recovery acts, the executor requests again.
				if n := len(r.said(t, "say", "Recovery")); n > told {
					told = n
					r.rerequest(t, reviewedHead)
				}
				r.advance(reconcile.CheckEvery)
				r.pass(t)
			}
			escalations := 0
			for _, u := range operatorNotices(t, r.c, r.task.ID) {
				if strings.Contains(u.Body, "back to you") {
					escalations++
				}
			}
			if got := r.d.calls(); got > 3 || escalations != 1 || len(r.said(t, control.MergeRefused, "")) != 1 {
				t.Fatalf("%d diagnoses, %d escalations, refusals %v", got, escalations, r.said(t, control.MergeRefused, ""))
			}
		})
	}
}
