package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// In auto mode a trigger opens an incident and dispatches a diagnosis; the
// pass after it replied applies the decision once, under its key; a later
// pass verifies it, records the progress and closes the incident.
func TestAutoAppliesTheDecisionOnceAndVerifiesIt(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.firing = true
	r.pass(t)
	inc := r.only(t)
	if inc.State != control.IncidentDiagnosing || inc.Target != r.task.ID || r.h.calls() != 1 {
		t.Fatalf("after the first pass: %+v, %d diagnoses", inc, r.h.calls())
	}
	req := r.h.requests[0]
	if req.Harness != "claude" || req.TimeoutSeconds != 120 || !strings.Contains(req.Prompt, "class session") {
		t.Fatalf("diagnose request: %+v", req)
	}
	r.pass(t)
	inc = r.only(t)
	if len(r.class.applies) != 1 || r.effects(t) != 1 || inc.State != control.IncidentVerifying {
		t.Fatalf("after the reply: applies %v, incident %+v", r.class.applies, inc)
	}
	if rd := inc.Rounds[0]; !strings.HasPrefix(rd.Outcome, "decided restart") || rd.Cost == nil || *rd.Cost != 0.01 || rd.Policy != r.c.RecoveryPolicy().Revision {
		t.Fatalf("round %+v", rd)
	}
	// Unverified before its next check, the action waits.
	r.pass(t)
	if inc = r.only(t); inc.State != control.IncidentVerifying || len(r.class.applies) != 1 {
		t.Fatalf("an unmet action before its next check: %+v", inc)
	}
	r.class.met = true
	r.pass(t)
	inc = r.only(t)
	if inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified || !strings.HasPrefix(inc.Reason, "recovered") {
		t.Fatalf("after verification: %+v", inc)
	}
	var budget control.RecoveryBudget
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error { budget = tx.RecoveryBudget("session", r.task.ID); return nil })
	if budget.Rounds != 0 || budget.Interventions != 0 || budget.Reset.IsZero() {
		t.Fatalf("progress left the budget at %+v", budget)
	}
	r.class.firing = false
	r.pass(t)
	if len(r.class.applies) != 1 || r.effects(t) != 1 || r.h.calls() != 1 {
		t.Fatalf("applied again: %v", r.class.applies)
	}
}

// An action unmet by its next check fails, and the next round reassesses.
func TestAnUnmetActionFailsAtItsNextCheckAndIsReassessed(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Wake, 10)
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	r.advance(10 * time.Minute)
	r.pass(t)
	if r.h.calls() != 1 {
		t.Fatal("reassessed in the pass that failed the action")
	}
	r.pass(t)
	inc := r.only(t)
	if inc.Actions[0].Status != control.ActionFailed || inc.Actions[0].Result != "still quiet" || r.h.calls() != 2 {
		t.Fatalf("at the next check: %+v, %d diagnoses", inc, r.h.calls())
	}
}

// In advise mode the decision is only recommended: no intent, nothing
// applied, the task untouched.
func TestAdviseRecommendsAndMutatesNothing(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Advise)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.firing = true
	before, _ := snapshotOf(r.c.Service.Store)
	r.pass(t)
	r.pass(t)
	inc := r.only(t)
	if len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionProposed || len(r.class.applies) != 0 || r.effects(t) != 0 {
		t.Fatalf("advise: %+v, applies %v", inc.Actions, r.class.applies)
	}
	notes := r.operatorNotes(t, "Recovery recommends restart on "+r.task.ID)
	if len(notes) != 1 || !strings.Contains(notes[0], "advise mode, so nothing was done") {
		t.Fatalf("recommendation: %q", notes)
	}
	after, _ := snapshotOf(r.c.Service.Store)
	if a, b := after.Items[r.task.ID], before.Items[r.task.ID]; a.Version != b.Version || a.State != b.State || a.Attempt != b.Attempt {
		t.Fatalf("advise changed the task: %+v", a)
	}
	var budget control.RecoveryBudget
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error { budget = tx.RecoveryBudget("session", r.task.ID); return nil })
	if budget.Interventions != 0 {
		t.Fatalf("a proposal counted as an intervention: %+v", budget)
	}
	// It looks again at the decision's next check, not before.
	r.pass(t)
	if r.h.calls() != 1 {
		t.Fatal("reassessed before the next check")
	}
	r.advance(10 * time.Minute)
	r.pass(t)
	if r.h.calls() != 2 {
		t.Fatal("not reassessed at the next check")
	}
}

// quietFor passes the rig's clock on by d in steps shorter than OutageGap.
func (r *recoveryRig) quietFor(t *testing.T, d time.Duration) {
	t.Helper()
	for end := r.now.Add(d); r.now.Before(end); {
		r.advance(min(4*time.Minute, end.Sub(r.now)))
		r.pass(t)
	}
}

// In legacy mode no incident opens and nothing is diagnosed: the legacy
// quiet notice runs.
func TestLegacyDispatchesNothingAndTheLegacyActionRuns(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Legacy)
	r.class.firing = true
	r.quiet()
	r.quietFor(t, time.Hour+time.Minute)
	if n := len(r.incidents(t)); n != 0 || r.h.calls() != 0 {
		t.Fatalf("legacy opened %d incidents, %d diagnoses", n, r.h.calls())
	}
	if notes := r.operatorNotes(t, "shown no activity"); len(notes) != 1 {
		t.Fatalf("legacy quiet notices: %q", notes)
	}
}

// While recovery handles an incident, the legacy action it replaces does
// not run; once it escalates, the legacy action runs again and recovery
// only observes: one escalation, no further round.
func TestRecoveryReplacesTheLegacyActionUntilItEscalates(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Wait, 30)
	r.class.firing = true
	r.quiet()
	r.quietFor(t, time.Hour+time.Minute)
	if notes := r.operatorNotes(t, "shown no activity"); len(notes) != 0 {
		t.Fatalf("legacy acted beside recovery: %q", notes)
	}
	r.h.answer = decide(recovery.Escalate, 5)
	r.quietFor(t, 30*time.Minute)
	inc := r.only(t)
	if inc.State != control.IncidentEscalated || !strings.Contains(inc.Escalation, "chose to escalate") {
		t.Fatalf("incident %+v", inc)
	}
	calls := r.h.calls()
	r.quietFor(t, 30*time.Minute)
	if notes := r.operatorNotes(t, "shown no activity"); len(notes) != 1 {
		t.Fatalf("legacy quiet notices after the escalation: %q", notes)
	}
	if notes := r.operatorNotes(t, "Recovery hands its session incident"); len(notes) != 1 || r.h.calls() != calls {
		t.Fatalf("escalations %q, diagnoses %d then %d", notes, calls, r.h.calls())
	}
	if inc = r.only(t); inc.State != control.IncidentEscalated {
		t.Fatalf("an escalated incident moved on: %+v", inc)
	}
}

// A repeated observation joins the open incident; the same evidence again
// writes nothing, and new evidence joins and reassesses.
func TestADuplicateTriggerJoinsTheOpenIncident(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Wait, 30)
	r.class.firing = true
	// The same cause twice in one pass is one incident.
	r.class.causes = []string{"quiet", "quiet"}
	r.pass(t)
	r.pass(t)
	inc := r.only(t)
	if inc.Observations != 1 || r.h.calls() != 1 {
		t.Fatalf("observations %d, diagnoses %d", inc.Observations, r.h.calls())
	}
	r.class.summary = "no activity, and a dialog"
	r.pass(t)
	r.pass(t)
	inc = r.only(t)
	if inc.Observations != 2 || inc.Evidence.Summary != "no activity, and a dialog" || r.h.calls() != 2 {
		t.Fatalf("after new evidence: %+v, %d diagnoses", inc, r.h.calls())
	}
}

// A diagnosis runs outside the worker slots: with all of them taken it
// still runs.
func TestAFullFleetStillDiagnoses(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.status.FreeSlots, r.h.status.FreeHeavySlots = 0, 0
	r.class.firing = true
	r.pass(t)
	if r.h.calls() != 1 {
		t.Fatalf("diagnoses with every slot taken: %d", r.h.calls())
	}
}

// At most max_concurrent diagnoses run at once, fleet-wide. A round with
// none free is unavailable and escalates, never waiting silently; a call
// still running holds its place even once its incident closed.
func TestMaxConcurrentBoundsTheDiagnosesRunning(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	// Every incident's rounds count against the task's one budget.
	r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxDiagnoses: 10}})
	r.class.causes = []string{"quiet", "idle"}
	r.class.firing = true
	r.h.hold()
	pass(t, r.c)
	// The pass dispatched the call on a goroutine: wait until it arrives.
	r.h.awaitCalls(t, 1)
	all := r.incidents(t)
	if r.h.calls() != 1 || len(all) != 2 || all[0].State != control.IncidentDiagnosing || all[1].State != control.IncidentEscalated ||
		!strings.Contains(all[1].Escalation, "max_concurrent (1)") || !strings.HasPrefix(all[1].Rounds[0].Outcome, "unavailable") {
		t.Fatalf("diagnoses %d, incidents %+v", r.h.calls(), all)
	}
	// Both close unobserved; the first's call still runs and holds its place.
	r.class.causes = []string{"stall"}
	pass(t, r.c)
	if all = r.incidents(t); r.h.calls() != 1 || all[0].State != control.IncidentClosed || all[2].State != control.IncidentEscalated {
		t.Fatalf("with a closed incident's call still running: %d diagnoses, %+v", r.h.calls(), all)
	}
	close(r.h.gate)
	r.c.state().wg.Wait()
	r.h.gate = nil
	r.class.causes = []string{"dialog"}
	r.pass(t)
	if r.h.calls() != 2 {
		t.Fatalf("no diagnosis once the call returned: %d", r.h.calls())
	}
	r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxConcurrent: 2, recovery.MaxDiagnoses: 10}})
	r.class.causes = []string{"dialog", "denial", "crash", "oom"}
	r.h.gate = make(chan struct{})
	pass(t, r.c)
	close(r.h.gate)
	r.c.state().wg.Wait()
	all = r.incidents(t)
	if n := r.h.calls(); n != 4 || all[len(all)-1].State != control.IncidentEscalated {
		t.Fatalf("with max_concurrent 2: %d diagnoses, %+v", n, all[len(all)-1])
	}
}

// escalatedOnce reports the incident escalated once, for why, and that
// further passes neither diagnose it nor escalate it again.
func escalatedOnce(t *testing.T, r *recoveryRig, outcome, why string) {
	t.Helper()
	inc := r.only(t)
	if inc.State != control.IncidentEscalated || !strings.Contains(inc.Escalation, why) ||
		!slices.ContainsFunc(outcomes(inc), func(o string) bool { return strings.HasPrefix(o, outcome) }) {
		t.Fatalf("incident %+v, rounds %q", inc, outcomes(inc))
	}
	calls := r.h.calls()
	for range 3 {
		r.advance(10 * time.Minute)
		r.pass(t)
	}
	if notes := r.operatorNotes(t, "Recovery hands its"); len(notes) != 1 || r.h.calls() != calls || len(r.incidents(t)) != 1 {
		t.Fatalf("escalations %q, diagnoses %d then %d, incidents %d", notes, calls, r.h.calls(), len(r.incidents(t)))
	}
	if len(r.class.applies) != 0 {
		t.Fatalf("applied %v", r.class.applies)
	}
}

func TestAFailedDiagnosisEscalatesOnceThenObserves(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, outcome, why string
		arrange            func(*recoveryRig)
	}{
		{"runner timeout", "timeout", "its diagnosis failed", func(r *recoveryRig) {
			r.h.answer = func(recovery.Bundle) (hostops.Diagnosis, error) {
				return hostops.Diagnosis{Failed: "it ran past 120 seconds", TimedOut: true, Exit: -1}, nil
			}
		}},
		{"malformed answer", "invalid", "no valid decision", func(r *recoveryRig) {
			r.h.answer = func(recovery.Bundle) (hostops.Diagnosis, error) { return hostops.Diagnosis{Answer: "restart it!"}, nil }
		}},
		{"invented target", "invalid", "no valid decision", func(r *recoveryRig) {
			r.h.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
				b.Targets[0].Ref = "item:t99"
				return decide(recovery.Restart, 5)(b)
			}
		}},
		{"signed-out harness", "unavailable", "no diagnosis could run", func(r *recoveryRig) {
			r.h.status.SignedOut = []string{"claude"}
		}},
		{"host refusal", "unavailable", "could not run", func(r *recoveryRig) {
			r.h.answer = func(recovery.Bundle) (hostops.Diagnosis, error) {
				return hostops.Diagnosis{}, &hostops.RefusedError{Reason: "harness claude runs no diagnosis"}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRecoveryRig(t, recovery.Auto)
			tc.arrange(r)
			r.class.firing = true
			r.pass(t)
			r.pass(t)
			escalatedOnce(t, r, tc.outcome, tc.why)
		})
	}
}

// A diagnosis that never replies is given up on after diagnosis_seconds and
// its grace, and escalates; its late reply changes nothing.
func TestADiagnosisWithoutAReplyTimesOut(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 5)
	r.h.gate = make(chan struct{})
	r.class.firing = true
	pass(t, r.c)
	r.advance(2 * time.Minute)
	pass(t, r.c)
	if inc := r.only(t); inc.State != control.IncidentDiagnosing {
		t.Fatalf("gave up early: %+v", inc)
	}
	r.advance(time.Minute)
	pass(t, r.c)
	close(r.h.gate)
	r.c.state().wg.Wait()
	escalatedOnce(t, r, "timeout: no reply within 120 seconds", "no reply within 120 seconds")
}

// Spent budgets escalate once: the diagnoses, a wait spending one, and the
// interventions.
func TestSpentBudgetsEscalateOnce(t *testing.T) {
	t.Parallel()
	t.Run("diagnoses", func(t *testing.T) {
		r := newRecoveryRig(t, recovery.Auto)
		r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxDiagnoses: 2}})
		r.h.answer = decide(recovery.Wait, 5)
		r.class.firing = true
		r.pass(t)
		r.pass(t)
		r.advance(5 * time.Minute)
		r.pass(t)
		r.pass(t)
		r.advance(5 * time.Minute)
		r.pass(t)
		if r.h.calls() != 2 {
			t.Fatalf("diagnoses %d with max_diagnoses 2", r.h.calls())
		}
		escalatedOnce(t, r, "wait", "its 2 diagnoses are spent")
	})
	t.Run("interventions", func(t *testing.T) {
		r := newRecoveryRig(t, recovery.Auto)
		r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxInterventions: 0}})
		r.h.answer = decide(recovery.Restart, 5)
		r.class.firing = true
		r.pass(t)
		r.pass(t)
		escalatedOnce(t, r, "decided restart", "interventions are spent")
	})
}

// A host incident, with no target item, acts on its host and counts its
// budget against it; its escalation is a host notice.
func TestAHostIncidentActsOnItsHost(t *testing.T) {
	t.Parallel()
	r := newRecoveryRig(t, recovery.Auto)
	r.class.class, r.class.onHost, r.class.plan, r.class.met = recovery.Host, true, r.plan.ID, true
	r.h.answer = decide(recovery.Pause, 10)
	r.class.firing = true
	r.pass(t)
	r.pass(t)
	r.pass(t)
	inc := r.only(t)
	if inc.Host != "devbox" || inc.State != control.IncidentClosed || inc.Actions[0].Target != "devbox" || inc.Actions[0].Seen.Host != "devbox" ||
		inc.Actions[0].Status != control.ActionVerified || r.effects(t) != 1 {
		t.Fatalf("host incident %+v", inc)
	}
	var budget control.RecoveryBudget
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error { budget = tx.RecoveryBudget("host", "devbox"); return nil })
	if budget.Reset.IsZero() {
		t.Fatalf("the host's budget was not reset: %+v", budget)
	}
	r.h.status.SignedOut = []string{"claude"}
	r.class.summary = "lost again"
	r.advance(time.Minute)
	r.pass(t)
	notes := r.operatorNotes(t, "Recovery hands its host incident")
	if len(notes) != 1 || !strings.Contains(notes[0], "on host devbox") {
		t.Fatalf("host escalation %q", notes)
	}
}
