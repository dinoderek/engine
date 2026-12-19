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

// A transient refusal recovery handles opens one incident, however many
// passes refuse it, and neither the refused-launch question nor the
// 30-minute notice goes out while it waits; once a retry launches, the
// incident closes.
func TestATransientRefusalThatClearsOnRetryClosesItsIncident(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.devbox.refuse, r.devbox.refuseCause = "a window demo-3 exists", hostops.CauseTransient
	r.answer(recovery.Wait, 15)
	r.pass(t)
	r.passTo(t, reconcile.DispatchWait-time.Minute)
	if len(r.incidents(t)) != 0 {
		t.Fatalf("an incident before %s: %+v", reconcile.DispatchWait, r.incidents(t))
	}
	r.passTo(t, 31*time.Minute)
	r.devbox.refuse = "the branch is taken"
	r.passTo(t, 33*time.Minute)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseRefused || inc.Target != r.task.ID || inc.Observations != 1 || len(inc.Rounds) != 2 || inc.State != control.IncidentOpen {
		t.Fatalf("incident %+v", inc)
	}
	if n := r.toOperator(t, r.task.ID, thirtyMinuteNotice); n != 0 || r.questions(t) != 0 {
		t.Fatalf("legacy handling ran: %d notices, %d questions", n, r.questions(t))
	}
	r.devbox.refuse = ""
	r.pass(t)
	r.pass(t)
	inc = r.only(t)
	if at := r.current(t); at.State != "running" || len(r.attempts(t, r.task.ID)) != 1 || inc.State != control.IncidentClosed ||
		!strings.Contains(inc.Reason, "no longer observed") || len(inc.Actions) != 0 {
		t.Fatalf("after the retry launched: %+v, incident %+v", at, inc)
	}
}

// A refused dispatch recovery reassigns ends on its pair, starts on
// another host, and verifies once it runs there: its budget resets.
func TestARefusedDispatchIsReassignedToAnotherHost(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.devbox.refuse, r.devbox.refuseCause = "a window demo-3 exists", hostops.CauseTransient
	r.answer(recovery.Reassign, 5)
	r.pass(t)
	r.mac.status.FreeSlots, r.mac.status.FreeHeavySlots = 1, 1
	r.passTo(t, reconcile.DispatchWait+3*time.Minute)
	all := r.attempts(t, r.task.ID)
	if len(all) != 2 || all[0].Reason != control.EndRefused || all[0].Host != "devbox" || all[1].Host != "mac" || all[1].State != "running" {
		t.Fatalf("attempts %+v", all)
	}
	inc := r.only(t)
	if inc.State != control.IncidentClosed || !strings.HasPrefix(inc.Reason, "recovered: "+r.task.ID+" started on mac") ||
		len(inc.Actions) != 1 || inc.Actions[0].Action != string(recovery.Reassign) || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("incident %+v", inc)
	}
	var budget control.RecoveryBudget
	_ = read(r.c.Service.Store, func(tx *control.Tx) error { budget = tx.RecoveryBudget(inc.Class, r.task.ID); return nil })
	if budget.Rounds != 0 || budget.Interventions != 0 {
		t.Errorf("the budget did not reset: %+v", budget)
	}
	if len(r.mac.launches) != 1 || r.devbox.calls != len(r.devbox.launches)+all[0].Refusals {
		t.Errorf("launches: mac %d, devbox %d calls", len(r.mac.launches), r.devbox.calls)
	}
}

// A task every pair refuses for its own setup is held, never dispatched
// within the refusals' holds; recovery cannot reassign a dispatch it does
// not have, so its budget runs out and it escalates once. Later refusals'
// incidents, on a spent budget, diagnose nothing and tell no one again.
func TestAConfigRefusalOnEveryPairHoldsAndEscalates(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.devbox.refuse, r.devbox.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	r.mac.refuse, r.mac.refuseCause = "host mac does not run claude", hostops.CauseConfig
	r.mac.status.FreeSlots, r.mac.status.FreeHeavySlots = 1, 1
	r.answer(recovery.Reassign, 1)
	r.pass(t)
	r.passTo(t, 9*time.Minute)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseHeld || inc.Escalated.IsZero() || len(r.attempts(t, r.task.ID)) != 2 || r.current(t).State != "ended" {
		t.Fatalf("incident %+v, attempts %+v", inc, r.attempts(t, r.task.ID))
	}
	for _, o := range outcomes(inc) {
		if !strings.Contains(o, "no reserved dispatch to reassign") {
			t.Fatalf("outcomes %q", outcomes(inc))
		}
	}
	if n := r.toOperator(t, r.task.ID, "back to you"); n != 1 {
		t.Fatalf("%d escalations", n)
	}
	if r.questions(t) != 0 {
		t.Fatal("asked while recovery handled the hold")
	}
	r.passTo(t, 16*time.Minute)
	all := r.incidents(t)
	if len(all) < 2 || all[len(all)-1].Escalated.IsZero() || r.diagnoses() != 3 || r.toOperator(t, r.task.ID, "back to you") != 1 {
		t.Errorf("after the holds: incidents %+v, %d diagnoses", all, r.diagnoses())
	}
}

// Advise mode recommends a reassign through a notice and changes nothing;
// legacy, with the class registered, keeps today's question and notice and
// dispatches no diagnosis.
func TestDispatchRecoveryAdviseAndLegacyParity(t *testing.T) {
	t.Parallel()
	advise := newDispatchRig(t, recovery.Advise)
	advise.devbox.refuse, advise.devbox.refuseCause = "a window demo-3 exists", hostops.CauseTransient
	advise.mac.status.FreeSlots, advise.mac.status.FreeHeavySlots = 1, 1
	advise.answer(recovery.Reassign, 15)
	advise.pass(t)
	advise.passTo(t, 31*time.Minute)
	inc := advise.only(t)
	if at := advise.current(t); at.State != "dispatching" || len(advise.attempts(t, advise.task.ID)) != 1 || len(advise.mac.launches) != 0 {
		t.Fatalf("advise acted: %+v", advise.attempts(t, advise.task.ID))
	}
	if len(inc.Actions) == 0 || inc.Actions[0].Mode != string(recovery.Advise) || advise.toOperator(t, advise.task.ID, "Recovery recommends reassign on "+advise.task.ID) == 0 {
		t.Fatalf("no recommendation: %+v", inc)
	}
	if advise.questions(t) != 0 || advise.toOperator(t, advise.task.ID, thirtyMinuteNotice) != 0 {
		t.Errorf("advise ran the legacy handling too")
	}

	legacy := newDispatchRig(t, recovery.Legacy)
	legacy.devbox.refuse, legacy.devbox.refuseCause = "a window demo-3 exists", hostops.CauseTransient
	legacy.answer(recovery.Reassign, 5)
	legacy.pass(t)
	legacy.passTo(t, 31*time.Minute)
	if len(legacy.incidents(t)) != 0 || legacy.diagnoses() != 0 {
		t.Fatalf("legacy diagnosed: %+v", legacy.incidents(t))
	}
	if legacy.questions(t) != 1 || legacy.toOperator(t, legacy.task.ID, thirtyMinuteNotice) != 1 || legacy.current(t).State != "dispatching" {
		t.Errorf("legacy: %d questions, %d notices", legacy.questions(t), legacy.toOperator(t, legacy.task.ID, thirtyMinuteNotice))
	}
}

// A ready task nothing can take is an incident at once, in place of the
// notice that says so; once recovery escalates, the notice goes out.
func TestATaskNothingCanTakeIsHeldThenNoticed(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		it, _ := tx.Item(r.task.ID)
		it.Requires = []string{"gpu"}
		tx.PutItem(it)
		return nil
	})
	r.answer(recovery.Wait, 1)
	r.pass(t)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseHeld || r.toOperator(t, r.task.ID, nowhereNotice) != 0 {
		t.Fatalf("incident %+v, notices %d", inc, r.toOperator(t, r.task.ID, nowhereNotice))
	}
	r.passTo(t, 8*time.Minute)
	if inc = r.only(t); inc.Escalated.IsZero() || len(inc.Rounds) != 3 || r.toOperator(t, r.task.ID, nowhereNotice) != 1 {
		t.Errorf("incident %+v, notices %d", inc, r.toOperator(t, r.task.ID, nowhereNotice))
	}
}
