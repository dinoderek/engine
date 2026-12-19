package watch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/serverops"
)

// A failed unit is started once, the server's health is verified, the
// outage handed back with one report of its round and verified start, and
// both of the existing messages still sent.
func TestAFailedUnitIsStartedOnceAndVerified(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.onStart = func() { r.up = true }
	r.passesOK(t, 2)
	if f.starts != 1 || len(f.requests) != 1 {
		t.Fatalf("starts %d, diagnoses %d", f.starts, len(f.requests))
	}
	if len(r.sentWith("Engine server down")) != 1 || len(r.sentWith("Engine server unit started")) != 1 {
		t.Errorf("sent %q", r.sent)
	}
	r.passesOK(t, 3)
	if f.starts != 1 || len(r.sentWith("answers again")) != 1 {
		t.Errorf("starts %d, sent %q", f.starts, r.sent)
	}
	rep, ok := f.reports[outageID("devbox", outageAt)]
	if !ok || len(rep.Rounds) != 1 || rep.Rounds[0].Outcome != "start-service" || rep.Rounds[0].Cost == nil ||
		len(rep.Actions) != 1 || rep.Actions[0].Status != control.ActionVerified || rep.Actions[0].Mode != "auto" ||
		rep.Outcome != "the server answers again after recovery started its unit" || rep.Failures != 2 {
		t.Fatalf("report %+v", rep)
	}
	if st := r.state(t); st.Outage != nil || len(st.Reports) != 0 || len(st.Notices) != 0 {
		t.Errorf("state after the report %+v", st)
	}
	// The diagnosis read the failed unit and was allowed the start.
	var b recovery.Bundle
	if err := json.Unmarshal(f.requests[0].Evidence, &b); err != nil || !strings.Contains(string(f.requests[0].Schema), "start-service") ||
		len(b.Results) != 1 || !strings.Contains(b.Results[0].Untrusted, "failed (failed), result exit-code") || f.requests[0].Harness != "claude" {
		t.Errorf("evidence %s, %v; schema %s", f.requests[0].Evidence, err, f.requests[0].Schema)
	}
}

// Network silence with the unit active, a maintenance mark, and a unit
// stopped on purpose start nothing.
func TestNoStartWithoutAFailedUnit(t *testing.T) {
	for name, set := range map[string]func(*fakeRecovery){
		"unit active": func(f *fakeRecovery) { f.unit.Active, f.unit.Sub, f.unit.Result = "active", "running", "success" },
		"unreachable": func(f *fakeRecovery) { f.unitErr = errBoom },
		"maintenance": func(f *fakeRecovery) { f.unit.Marked, f.unit.Maintenance = true, "2026-11-22T17:00:00Z" },
		"stopped":     func(f *fakeRecovery) { f.unit.Active, f.unit.Sub, f.unit.Result = "inactive", "dead", "success" },
	} {
		t.Run(name, func(t *testing.T) {
			r, f := recoveryRig(t, recovery.Auto)
			f.answers = []string{answer(recovery.StartService, 5)}
			set(f)
			r.passesOK(t, 6)
			if f.starts != 0 || len(r.sentWith("Engine server down")) != 1 {
				t.Errorf("starts %d, sent %q", f.starts, r.sent)
			}
			r.up = true
			r.passesOK(t, 1)
			rep := f.reports[outageID("devbox", outageAt)]
			if len(rep.Actions) != 0 || rep.Outcome != "the server answers again" {
				t.Errorf("report %+v", rep)
			}
		})
	}
}

// A mark or a stop on purpose holds the outage with no diagnosis; with the
// unit active, the start is not offered and an answer naming it escalates.
func TestHeldOutagesRunNoDiagnosis(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.unit.Marked, f.unit.Maintenance = true, "2026-11-22T17:00:00Z"
	r.passesOK(t, 4)
	if st := r.state(t); len(f.requests) != 0 || !strings.Contains(st.Outage.Held, "maintenance mark, set 2026-11-22T17:00:00Z") {
		t.Errorf("diagnoses %d, held %q", len(f.requests), st.Outage.Held)
	}
	r, f = recoveryRig(t, recovery.Auto)
	f.unit.Active, f.unit.Sub, f.unit.Result = "active", "running", "success"
	f.answers = []string{answer(recovery.StartService, 5)}
	r.passesOK(t, 2)
	if len(f.requests) != 1 || strings.Contains(string(f.requests[0].Schema), "start-service") || len(r.sentWith("recovery escalated")) != 1 {
		t.Errorf("diagnoses %d, schema %s, sent %q", len(f.requests), f.requests[0].Schema, r.sent)
	}
}

// A second outage after a recovered one has its own budget: its own
// diagnoses and its own start.
func TestASecondOutageHasANewBudget(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.onStart = func() { r.up = true }
	r.passesOK(t, 4)
	f.unit.Active, f.unit.Result = "failed", "exit-code"
	r.up = false
	r.passesOK(t, 4)
	if f.starts != 2 || len(f.reports) != 2 || len(r.sentWith("Engine server unit started")) != 2 {
		t.Errorf("starts %d, reports %d, sent %q", f.starts, len(f.reports), r.sent)
	}
}

// A watcher restarted mid-outage, after its start or between recording it
// and running it, never starts twice: it reconciles the unit first.
func TestARestartedWatcherNeverStartsTwice(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 3)}
	r.passesOK(t, 2)
	r.restart(f)
	r.passesOK(t, 5)
	if f.starts != 1 || len(r.sentWith("still does not answer")) != 1 {
		t.Fatalf("starts %d, sent %q", f.starts, r.sent)
	}
	st := r.state(t)
	if a := st.Outage.startAction(); a == nil || a.Status != control.ActionFailed {
		t.Errorf("start %+v", st.Outage.Actions)
	}

	// The watcher dies as it starts: the saved intent is reconciled.
	r, f = recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 3)}
	var saved []byte
	f.onStart = func() { saved = r.stateBytes(t) }
	r.passesOK(t, 2)
	r.writeState(t, saved)
	f.unit.Active, f.unit.Result = "failed", "exit-code"
	r.restart(f)
	r.passesOK(t, 3)
	st = r.state(t)
	if a := st.Outage.startAction(); f.starts != 1 || a == nil || a.Status != control.ActionFailed ||
		!strings.Contains(a.Result, "may not have run") || len(r.sentWith("may not have run")) != 1 {
		t.Errorf("starts %d, actions %+v, sent %q", f.starts, st.Outage.Actions, r.sent)
	}
}

// A start whose unit runs once the watcher restarts is applied, then
// verified when the server answers.
func TestARestartAfterTheStartRanAppliesIt(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 3)}
	var saved []byte
	f.onStart = func() { saved = r.stateBytes(t) }
	r.passesOK(t, 2)
	r.writeState(t, saved)
	r.restart(f)
	r.passesOK(t, 1)
	if a := r.state(t).Outage.startAction(); f.starts != 1 || a.Status != control.ActionApplied {
		t.Fatalf("starts %d, start %+v", f.starts, a)
	}
	r.up = true
	r.passesOK(t, 1)
	if rep := f.reports[outageID("devbox", outageAt)]; rep.Actions[0].Status != control.ActionVerified {
		t.Errorf("report %+v", rep)
	}
}

// A policy revision the server did not last hold allows no start: the
// diagnosis is not offered one, and an answer naming it escalates.
func TestAStalePolicyRevisionStartsNothingAndEscalates(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.served = "an-older-revision"
	r.up = true
	r.passesOK(t, 1)
	r.up = false
	f.answers = []string{answer(recovery.StartService, 5)}
	r.passesOK(t, 4)
	if f.starts != 0 || strings.Contains(string(f.requests[0].Schema), "start-service") || len(r.sentWith("recovery escalated")) != 1 {
		t.Errorf("starts %d, sent %q", f.starts, r.sent)
	}
	if st := r.state(t); st.Policy != "an-older-revision" || !strings.Contains(st.Outage.Escalation, "no valid decision") {
		t.Errorf("state %+v", st)
	}
}

// The revision is read in advise too: a Mac turned advise and back to auto,
// while the server kept the advise policy, is not fresh.
func TestAModeRoundTripOnTheMacIsNotFresh(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	auto := f.pol
	f.pol = recovery.Effective(recovery.Settings{Mode: recovery.Advise})
	f.served = f.pol.Revision
	r.up = true
	r.passesOK(t, 1)
	f.pol = auto
	r.up = false
	f.answers = []string{answer(recovery.StartService, 5)}
	r.passesOK(t, 3)
	if f.starts != 0 || len(f.requests) != 1 || strings.Contains(string(f.requests[0].Schema), "start-service") {
		t.Errorf("starts %d, diagnoses %d", f.starts, len(f.requests))
	}
	// A legacy Mac forgets the revision.
	f.pol = recovery.Off()
	r.up = true
	r.passesOK(t, 1)
	if st := r.state(t); st.Policy != "" {
		t.Errorf("legacy kept revision %q", st.Policy)
	}
}

// A diagnosis that cannot run, fails or answers nothing valid escalates
// once; the down and up messages are still sent.
func TestAFailedDiagnosisStillAlerts(t *testing.T) {
	for name, set := range map[string]func(*fakeRecovery){
		"error":      func(f *fakeRecovery) { f.diagErr = errBoom },
		"failed":     func(f *fakeRecovery) { f.failed = "exit status 1" },
		"invalid":    func(f *fakeRecovery) { f.answers = []string{"start it"} },
		"no harness": func(f *fakeRecovery) { f.harness = "" },
		"escalate":   func(f *fakeRecovery) { f.answers = []string{answer(recovery.Escalate, 5)} },
	} {
		t.Run(name, func(t *testing.T) {
			r, f := recoveryRig(t, recovery.Auto)
			set(f)
			r.w.Recovery = f.recovery()
			r.passesOK(t, 5)
			r.up = true
			r.passesOK(t, 1)
			if f.starts != 0 || len(r.sentWith("Engine server down")) != 1 || len(r.sentWith("recovery escalated")) != 1 ||
				len(r.sentWith("answers again")) != 1 {
				t.Errorf("starts %d, sent %q", f.starts, r.sent)
			}
			if rep := f.reports[outageID("devbox", outageAt)]; rep.Escalation == "" || len(rep.Rounds) != 1 {
				t.Errorf("report %+v", rep)
			}
		})
	}
}

// Waiting spends a round and looks again at its next check; once the
// diagnoses are spent, the outage escalates once.
func TestWaitsSpendTheBudgetThenEscalate(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.Wait, 2)}
	r.passesOK(t, 12)
	if len(f.requests) != 3 || f.starts != 0 || len(r.sentWith("its 3 diagnoses are spent")) != 1 {
		t.Errorf("diagnoses %d, starts %d, sent %q", len(f.requests), f.starts, r.sent)
	}
}

// Advise recommends the start without making it.
func TestAdviseRecommendsAndStartsNothing(t *testing.T) {
	r, f := recoveryRig(t, recovery.Advise)
	f.served = ""
	f.answers = []string{answer(recovery.StartService, 30)}
	r.passesOK(t, 4)
	if f.starts != 0 || len(r.sentWith("recommends a start")) != 1 {
		t.Errorf("starts %d, sent %q", f.starts, r.sent)
	}
	r.up = true
	r.passesOK(t, 1)
	if rep := f.reports[outageID("devbox", outageAt)]; len(rep.Actions) != 1 || rep.Actions[0].Status != control.ActionProposed {
		t.Errorf("report %+v", rep)
	}
}

// Legacy, or a policy that does not load, recovers nothing and reports
// nothing: the watcher only alerts.
func TestLegacyOnlyAlerts(t *testing.T) {
	for name, set := range map[string]func(*fakeRecovery){
		"legacy":   func(f *fakeRecovery) { f.pol = recovery.Off() },
		"unloaded": func(f *fakeRecovery) { f.polErr = errBoom },
	} {
		t.Run(name, func(t *testing.T) {
			r, f := recoveryRig(t, recovery.Auto)
			set(f)
			r.passesOK(t, 5)
			r.up = true
			r.passesOK(t, 1)
			if len(f.requests) != 0 || f.starts != 0 || len(f.reports) != 0 || len(r.sent) != 2 {
				t.Errorf("diagnoses %d, starts %d, reports %d, sent %q", len(f.requests), f.starts, len(f.reports), r.sent)
			}
		})
	}
}

// A policy that does not load is logged once while its error lasts.
func TestAPolicyErrorIsLoggedOnce(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	var logged []string
	r.w.Logf = func(format string, args ...any) {
		if strings.Contains(format, "recovery policy") {
			logged = append(logged, format)
		}
	}
	f.polErr, f.answers = errBoom, []string{answer(recovery.Wait, 30)}
	r.passesOK(t, 4)
	f.polErr = nil
	r.passesOK(t, 1)
	f.polErr = errBoom
	r.passesOK(t, 1)
	if len(logged) != 2 {
		t.Errorf("logged %q", logged)
	}
}

// A policy narrowed while the diagnosis ran refuses its start.
func TestAPolicyNarrowedMidDiagnosisStartsNothing(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.onDiagnose = func() {
		f.pol = recovery.Effective(recovery.Settings{Mode: recovery.Auto,
			Classes: map[recovery.Class]recovery.Stated{recovery.Server: {Actions: recovery.Allowlist{Set: true, Actions: []recovery.Action{recovery.Wait}}}}})
	}
	r.passesOK(t, 3)
	if f.starts != 0 || len(r.sentWith("recovery escalated")) != 1 {
		t.Errorf("starts %d, sent %q", f.starts, r.sent)
	}
}

// A unit that recovered on its own before the start supersedes the
// decision until its next check.
func TestAUnitRecoveredBeforeTheStartSupersedesIt(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.onDiagnose = func() { f.unit.Active, f.unit.Result = "activating", "success" }
	r.passesOK(t, 3)
	st := r.state(t)
	if f.starts != 0 || !strings.HasPrefix(st.Outage.Rounds[0].Outcome, "superseded: the unit is no longer failed") ||
		st.Outage.Next.Before(outageAt.Add(6*time.Minute)) {
		t.Errorf("starts %d, outage %+v", f.starts, st.Outage)
	}
}

// A start systemd refuses fails and escalates; there is no second.
func TestARefusedStartEscalates(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.startErr = errBoom
	r.passesOK(t, 8)
	if f.starts != 1 || len(r.sentWith("unit failed: boom")) != 1 {
		t.Errorf("starts %d, sent %q", f.starts, r.sent)
	}
}

// A mark set after the recheck refuses the start in the same command: the
// start is superseded and the outage held; once the mark is gone, the
// start that never ran may be made.
func TestAMarkSetAtTheStartSupersedesIt(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.startErr = serverops.ErrMarked
	f.onStart = func() { f.unit.Marked = f.startErr != nil }
	r.passesOK(t, 4)
	st := r.state(t)
	if a := st.Outage.startAction(); f.starts != 1 || a == nil || a.Status != control.ActionSuperseded ||
		!strings.Contains(st.Outage.Held, "maintenance mark") || len(r.sentWith("recovery escalated")) != 0 {
		t.Fatalf("starts %d, outage %+v, sent %q", f.starts, st.Outage, r.sent)
	}
	f.startErr, f.unit.Marked = nil, false
	r.passesOK(t, 2)
	if st := r.state(t); f.starts != 2 || len(st.Outage.Actions) != 2 || st.Outage.startAction().Status != control.ActionApplied {
		t.Errorf("starts %d, actions %+v", f.starts, st.Outage.Actions)
	}
}

// A watcher restarted mid-diagnosis ends that round unavailable and
// escalates, never diagnosing it again.
func TestARestartMidDiagnosisEscalates(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.Wait, 1)}
	var saved []byte
	f.onDiagnose = func() { saved = r.stateBytes(t) }
	r.passesOK(t, 2)
	f.onDiagnose = nil
	r.writeState(t, saved)
	r.restart(f)
	r.passesOK(t, 2)
	st := r.state(t)
	if len(f.requests) != 1 || st.Outage.Rounds[0].Outcome != "unavailable: the watcher restarted while it ran" ||
		len(r.sentWith("lost when the watcher restarted")) != 1 {
		t.Errorf("diagnoses %d, outage %+v, sent %q", len(f.requests), st.Outage, r.sent)
	}
}
