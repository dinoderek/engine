package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// heldDiagnosis dispatches a diagnosis that answers action only once
// released, leaving the incident diagnosing.
func heldDiagnosis(t *testing.T, r *recoveryRig, action recovery.Action) func() {
	t.Helper()
	r.h.answer = decide(action, 10)
	r.h.gate = make(chan struct{})
	r.class.firing = true
	pass(t, r.c)
	if inc := r.only(t); inc.State != control.IncidentDiagnosing {
		t.Fatalf("not diagnosing: %+v", inc)
	}
	return func() {
		close(r.h.gate)
		r.c.state().wg.Wait()
		r.h.gate = nil
	}
}

// A policy narrowed while the diagnosis ran rejects its decision: the round
// is superseded, nothing is applied, and the next pass reassesses under the
// new policy.
func TestAPolicyNarrowedDuringTheDiagnosisRejectsItsDecision(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	release := heldDiagnosis(t, r, recovery.Restart)
	r.policy(recovery.Settings{Mode: recovery.Auto, Classes: map[recovery.Class]recovery.Stated{
		recovery.Session: {Actions: recovery.Allowlist{Set: true, Actions: []recovery.Action{recovery.Wait}}}}})
	release()
	r.pass(t)
	inc := r.only(t)
	if len(r.class.applies) != 0 || len(inc.Actions) != 0 || !strings.HasPrefix(inc.Rounds[0].Outcome, "superseded") {
		t.Fatalf("applied under a narrowed policy: %v, %+v", r.class.applies, inc)
	}
	r.pass(t)
	if r.h.calls() != 2 {
		t.Fatal("not reassessed under the new policy")
	}
	if b := r.h.requests[1]; !strings.Contains(b.Prompt, "Choose exactly one action from: wait, escalate.") {
		t.Fatalf("the new round's actions: %s", b.Prompt)
	}
}

// A class narrowed to legacy closes its incidents: the legacy rules take
// over, and a late reply is dropped.
func TestAClassTurnedLegacyClosesItsIncidents(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	release := heldDiagnosis(t, r, recovery.Restart)
	r.policy(recovery.Settings{Mode: recovery.Legacy})
	pass(t, r.c)
	release()
	r.pass(t)
	inc := r.only(t)
	if inc.State != control.IncidentClosed || !strings.Contains(inc.Reason, "legacy") || len(r.class.applies) != 0 || inc.Rounds[0].Outcome != "incident closed" {
		t.Fatalf("incident %+v", inc)
	}
}

// The operator stopping the plan while a diagnosis runs supersedes it: the
// incident closes, and its reply acts on nothing.
func TestAnOperatorStopMidDiagnosisSupersedesIt(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	release := heldDiagnosis(t, r, recovery.Restart)
	st, _ := snapshotOf(r.c.Service.Store)
	execute(t, r.c.Service, control.Request{Op: "stop", ID: r.plan.ID, Version: st.Items[r.plan.ID].Version})
	pass(t, r.c)
	release()
	r.pass(t)
	inc := r.only(t)
	if inc.State != control.IncidentClosed || len(r.class.applies) != 0 || r.effects(t) != 0 || r.c.runningDiagnoses() != 0 {
		t.Fatalf("after a stop: %+v, applies %v", inc, r.class.applies)
	}
}

// The task moving on while the diagnosis ran supersedes the round: its
// evidence is stale.
func TestAnItemVersionChangeSupersedesTheDecision(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	release := heldDiagnosis(t, r, recovery.Restart)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		task, _ := tx.Item(r.task.ID)
		task.Version++
		tx.PutItem(task)
		return nil
	})
	release()
	r.pass(t)
	inc := r.only(t)
	if len(r.class.applies) != 0 || len(inc.Actions) != 0 || !strings.HasPrefix(inc.Rounds[0].Outcome, "superseded") {
		t.Fatalf("applied on a moved task: %v, %+v", r.class.applies, inc)
	}
}

// The class's own recheck, such as a merge request's head, supersedes the
// round without acting; an operator change between intent and apply makes
// the control server supersede the action.
func TestRechecksSupersedeWithoutActing(t *testing.T) {
	t.Parallel()
	t.Run("class recheck", func(t *testing.T) {
		r := newRecoveryRig(t, recovery.Auto)
		r.h.answer = decide(recovery.Restart, 10)
		r.class.recheck = "the merge request names another head"
		r.class.firing = true
		r.pass(t)
		r.pass(t)
		inc := r.only(t)
		if len(r.class.applies) != 0 || len(inc.Actions) != 0 || !strings.Contains(inc.Rounds[0].Outcome, "another head") {
			t.Fatalf("applied: %v, %+v", r.class.applies, inc)
		}
	})
	t.Run("operator change after the intent", func(t *testing.T) {
		r := newRecoveryRig(t, recovery.Auto)
		r.h.answer = decide(recovery.Restart, 10)
		r.class.firing = true
		r.pass(t)
		// The operator writes to the task as the intent is recorded: the
		// class's second recheck, just before the apply check, runs after it.
		calls := 0
		r.class.onRecheck = func() {
			if calls++; calls == 2 {
				execute(t, r.c.Service, control.Request{Op: "say", ID: r.task.ID, Body: "leave it to me"})
			}
		}
		r.pass(t)
		inc := r.only(t)
		if len(r.class.applies) != 0 || inc.Actions[0].Status != control.ActionSuperseded {
			t.Fatalf("applied after the operator wrote: %v, %+v", r.class.applies, inc.Actions)
		}
	})
}

// A failed apply settles the action as failed, for the next round.
func TestAFailedApplyFailsTheAction(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.applyErr = errors.New("host refused")
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	inc := r.only(t)
	if a := inc.Actions[0]; a.Status != control.ActionFailed || !strings.Contains(a.Result, "host refused") {
		t.Fatalf("action %+v", a)
	}
	r.pass(t)
	if r.h.calls() != 2 {
		t.Fatal("not reassessed after the failed apply")
	}
}

// A probe decision runs the class's probe, and the next round's evidence
// holds its result.
func TestAProbeDecisionFeedsTheNextRound(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.class.class = recovery.Merge
	r.h.answer = decide(recovery.Probe, 5)
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	if !slices.Equal(r.class.probes, []string{"pr-checks"}) {
		t.Fatalf("probes %v", r.class.probes)
	}
	r.advance(5 * time.Minute)
	r.pass(t)
	if b := string(r.h.requests[1].Evidence); !strings.Contains(b, `"probe_results"`) || !strings.Contains(b, "probe:pr-checks:"+r.task.ID) {
		t.Fatalf("the next round's evidence: %s", b)
	}
}

// An incident no longer observed closes.
func TestAnIncidentNoLongerObservedCloses(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	r.class.firing = false
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed || inc.Reason != "no longer observed" {
		t.Fatalf("incident %+v", inc)
	}
}

// A failing diagnosis opens no incident of its own: only the trigger's.
func TestAFailingDiagnosisIsNeverDiagnosed(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.status.SignedOut = []string{"claude"}
	r.class.firing = true
	for range 5 {
		r.advance(10 * time.Minute)
		r.pass(t)
	}
	if all := r.incidents(t); len(all) != 1 || all[0].Class != "session" || len(all[0].Rounds) != 1 {
		t.Fatalf("incidents %+v", all)
	}
}
