package controlrun

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// crash runs a pass that the probe class makes panic, as engine serve
// dying there, and waits for the diagnoses it left out.
func (r *recoveryRig) crash(t *testing.T) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("the pass did not crash")
		}
		r.c.state().wg.Wait()
	}()
	_ = r.c.Pass(context.Background())
}

// restart reopens the database at its path under a new coordinator, with a
// new probe class that fires and verifies as the old one did: engine serve
// started again, with only the durable state.
func (r *recoveryRig) restart(t *testing.T) {
	t.Helper()
	if err := r.c.Service.Store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(r.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	old := r.c
	r.class = &probeClass{class: r.class.class, firing: r.class.firing, met: r.class.met}
	r.c = &Coordinator{Service: control.Service{Store: store, Now: old.Service.Now}, URL: old.URL, Config: old.Config, Host: old.Host,
		Client: old.Client, Logf: old.Logf, Recovery: []RecoveryClass{r.class}}
}

// A restart between the intent and its apply neither loses nor duplicates
// the action: the intent is rechecked and applied once.
func TestARestartBetweenIntentAndApplyAppliesOnce(t *testing.T) {
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.firing = true
	r.pass(t)
	// The first recheck precedes the intent, the second its apply.
	r.class.crashRecheck = 2
	r.crash(t)
	if a := r.only(t).Actions; len(a) != 1 || a[0].Status != control.ActionIntent || r.effects(t) != 0 {
		t.Fatalf("before the restart: %+v, %d effects", a, r.effects(t))
	}
	r.restart(t)
	r.pass(t)
	if a := r.only(t).Actions[0]; a.Status != control.ActionApplied || len(r.class.applies) != 1 || r.effects(t) != 1 {
		t.Fatalf("after the restart: %+v, applies %v, %d effects", a, r.class.applies, r.effects(t))
	}
	r.class.met = true
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed || len(r.class.applies) != 1 || r.effects(t) != 1 || r.h.calls() != 1 {
		t.Fatalf("after verification: %+v, applies %v", inc, r.class.applies)
	}
}

// A restart after the effect but before this process noted it applies again
// under the action's key, which replays: the effect stays single.
func TestARestartAfterTheEffectReplaysIt(t *testing.T) {
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.firing = true
	r.pass(t)
	r.class.crashApply = 1
	r.crash(t)
	if a := r.only(t).Actions[0]; a.Status != control.ActionApplied || r.effects(t) != 1 {
		t.Fatalf("before the restart: %+v, %d effects", a, r.effects(t))
	}
	r.restart(t)
	r.pass(t)
	if len(r.class.applies) != 1 || r.effects(t) != 1 {
		t.Fatalf("after the restart: applies %v, %d effects", r.class.applies, r.effects(t))
	}
	r.pass(t)
	if len(r.class.applies) != 1 || r.only(t).State != control.IncidentVerifying {
		t.Fatalf("applied again once settled: %v", r.class.applies)
	}
}

// A round running when engine serve restarts has lost its diagnostician:
// it counts as unavailable and escalates once.
func TestARestartMidDiagnosisEscalatesItAsUnavailable(t *testing.T) {
	r := newRecoveryRig(t, recovery.Auto)
	release := heldDiagnosis(t, r, recovery.Restart)
	release()
	r.restart(t)
	r.pass(t)
	inc := r.only(t)
	if inc.State != control.IncidentEscalated || !strings.Contains(inc.Rounds[0].Outcome, "restarted") || len(r.class.applies) != 0 {
		t.Fatalf("after the restart: %+v", inc)
	}
	escalatedOnce(t, r, "unavailable", "lost when engine serve restarted")
}

// An action applied before a restart but whose effect is unknown is
// rechecked before it is applied again: under a policy narrowed meanwhile
// it is not acted on, and its verification settles it.
func TestARestartAppliesAnUncertainActionOnlyAfterARecheck(t *testing.T) {
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.firing = true
	r.pass(t)
	r.class.crashEffect = 1
	r.crash(t)
	if a := r.only(t).Actions[0]; a.Status != control.ActionApplied || r.effects(t) != 0 {
		t.Fatalf("before the restart: %+v, %d effects", a, r.effects(t))
	}
	r.policy(recovery.Settings{Mode: recovery.Advise})
	r.restart(t)
	r.pass(t)
	r.pass(t)
	if len(r.class.applies) != 0 || r.effects(t) != 0 {
		t.Fatalf("applied under advise: %v, %d effects", r.class.applies, r.effects(t))
	}
	r.advance(10 * time.Minute)
	r.pass(t)
	r.pass(t)
	r.pass(t)
	inc := r.only(t)
	if inc.Actions[0].Status != control.ActionFailed || len(inc.Actions) != 2 || inc.Actions[1].Status != control.ActionProposed || r.effects(t) != 0 {
		t.Fatalf("after its next check: %+v", inc.Actions)
	}
}

// An uncertain action whose success signal is already met is not applied
// again after a restart: it is verified.
func TestARestartVerifiesAnUncertainActionBeforeApplyingIt(t *testing.T) {
	r := newRecoveryRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	r.class.firing = true
	r.pass(t)
	r.class.crashApply = 1
	r.crash(t)
	r.class.met = true
	r.restart(t)
	r.pass(t)
	if inc := r.only(t); len(r.class.applies) != 0 || inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("after the restart: applies %v, %+v", r.class.applies, inc)
	}
}
