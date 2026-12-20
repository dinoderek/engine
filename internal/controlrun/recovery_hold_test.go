package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// A subject whose budget is spent escalates once until progress resets it:
// an incident that stops being observed and opens again tells the operator
// nothing new, and the legacy handling keeps acting on it.
func TestASpentBudgetEscalatesOnceAcrossIncidents(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxDiagnoses: 1}})
	r.h.answer = decide(recovery.Wait, 5)
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	r.advance(5 * time.Minute)
	r.pass(t)
	for range 2 {
		r.class.firing = false
		r.advance(30 * time.Second)
		r.pass(t)
		r.class.firing = true
		r.advance(30 * time.Second)
		r.pass(t)
	}
	all := r.incidents(t)
	if notes := r.operatorNotes(t, "Recovery hands its"); len(notes) != 1 || r.h.calls() != 1 || len(all) != 3 ||
		all[2].State != control.IncidentEscalated || !strings.Contains(all[2].Escalation, "diagnoses are spent") {
		t.Fatalf("escalations %q, diagnoses %d, incidents %+v", notes, r.h.calls(), all)
	}
	r.quiet()
	r.quietFor(t, time.Hour+time.Minute)
	if notes := r.operatorNotes(t, "shown no activity"); len(notes) != 1 {
		t.Fatalf("the legacy handling of a spent subject: %q", notes)
	}
}

// What an unread host hides is unknown, not gone: its incident stays open
// until a read shows the trigger no longer fires.
func TestAnUnreadHostKeepsItsIncidentOpen(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Wait, 30)
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	r.class.firing, r.h.outage = false, true
	r.pass(t)
	if inc := r.only(t); inc.State == control.IncidentClosed {
		t.Fatalf("closed while its host went unread: %+v", inc)
	}
	r.h.outage = false
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed || inc.Reason != "no longer observed" {
		t.Fatalf("after a read: %+v", inc)
	}
}

// A recheck that keeps failing supersedes its round until the decision's
// next check, never paying for a diagnosis each pass.
func TestASupersededRoundWaitsForItsNextCheck(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.recheck = "the merge request names another head"
	r.class.firing = true
	for range 4 {
		r.pass(t)
	}
	if r.h.calls() != 1 {
		t.Fatalf("diagnoses before the next check: %d", r.h.calls())
	}
	r.advance(10 * time.Minute)
	r.pass(t)
	if r.h.calls() != 2 || len(r.class.applies) != 0 {
		t.Fatalf("at the next check: %d diagnoses, applies %v", r.h.calls(), r.class.applies)
	}
}

// No round starts while the target waits on the operator: their hold wins.
func TestNoRoundStartsWhileTheOperatorHolds(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Wait, 30)
	setState := func(state string) {
		mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
			task, _ := tx.Item(r.task.ID)
			task.State = state
			tx.PutItem(task)
			return nil
		})
	}
	setState("needs-human")
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	if inc := r.only(t); r.h.calls() != 0 || len(inc.Rounds) != 0 {
		t.Fatalf("diagnosed at a hard stop: %d, %+v", r.h.calls(), inc)
	}
	setState("running")
	r.pass(t)
	if r.h.calls() != 1 {
		t.Fatalf("no diagnosis once the hold ended: %d", r.h.calls())
	}
}

// A target the operator holds while its diagnosis ran gets no proposal in
// advise mode: the round is superseded until its next check.
func TestAnAdviseDecisionWaitsOutTheOperatorsHold(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Advise)
	release := heldDiagnosis(t, r, recovery.Restart)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		task, _ := tx.Item(r.task.ID)
		task.State = "needs-human"
		tx.PutItem(task)
		return nil
	})
	release()
	r.pass(t)
	inc := r.only(t)
	if notes := r.operatorNotes(t, "Recovery recommends"); len(notes) != 0 || len(inc.Actions) != 0 || !strings.HasPrefix(inc.Rounds[0].Outcome, "superseded") {
		t.Fatalf("proposed under the operator's hold: %q, %+v", notes, inc)
	}
}
