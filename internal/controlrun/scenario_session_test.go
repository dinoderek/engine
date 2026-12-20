package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

var sessionScenarios = []scenario{
	{recovery.Session, progressing, sessionProgressing},
	{recovery.Session, stalled, sessionStalled},
	{recovery.Session, unsafe, sessionUnsafe},
}

var sessionLegacy = []legacyScenario{{recovery.Session, sessionLegacyParity}}

// newSessionScenario is a session rig with every class registered in mode.
func newSessionScenario(t *testing.T, mode recovery.Mode, claimed bool) *sessionRig {
	t.Helper()
	r := newSessionRig(t, mode, claimed)
	everyClass(r.c, mode)
	return r
}

// A slow session still working past the claim's clock, its activity
// advancing, keeps its session: with every worker slot taken the
// diagnosis still runs, decides to wait, and nothing is said, typed or
// replaced; once the session claims, its incident closes.
func sessionProgressing(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newSessionScenario(t, mode, false)
	r.h.status.FreeSlots, r.h.status.FreeHeavySlots = 0, 0
	first := r.current(t)
	r.run(t, reconcile.ClaimWait+10*time.Minute, r.works)
	inc := oneOf(t, r.c, recovery.Session)
	if inc.Cause != reconcile.CauseUnclaimed || inc.State == control.IncidentClosed || r.h.calls() == 0 || len(inc.Actions) != 0 {
		t.Fatalf("incident %+v, %d diagnoses with every slot taken", inc, r.h.calls())
	}
	persisted(t, inc, mode)
	if n := r.operatorNotes(t, claimNotice); len(n) != 0 || len(r.woke) != 0 || r.recoverySays(t, r.task.ID, "Recovery:") != 0 {
		t.Fatalf("legacy notices %q, typed %q", n, r.woke)
	}
	setState(t, r.c, r.task.ID, "running")
	r.run(t, time.Minute, r.works)
	if inc = oneOf(t, r.c, recovery.Session); inc.State != control.IncidentClosed {
		t.Fatalf("after the claim: %+v", inc)
	}
	if at := r.current(t); at.ID != first.ID || at.State != "running" {
		t.Errorf("the progressing session was replaced: %+v", at)
	}
	return r.c
}

// An idle session stalled on input is woken once in auto, and its next
// update verifies the wake; advise only recommends the wake in place of
// the stall notice, saying and typing nothing.
func sessionStalled(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newSessionScenario(t, mode, true)
	r.h.answer = decide(recovery.Wake, 10)
	before, _ := snapshotOf(r.c.Service.Store)
	r.waits()
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	inc := oneOf(t, r.c, recovery.Session)
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		proposed(t, inc, recovery.Wake)
		onlyProposals(t, r.c)
		unchanged(t, r.c, before, r.task.ID)
		// The recommendation, a notice on the task, is pointed at as legacy's
		// notice is; recovery itself says and types nothing.
		if n := r.operatorNotes(t, "Recovery recommends wake"); len(n) != 1 || r.recoverySays(t, r.task.ID, "Recovery:") != 0 || r.typedPointers() != len(r.woke) {
			t.Fatalf("advise: recommendations %q, typed %q", n, r.woke)
		}
		return r.c
	}
	if n := r.recoverySays(t, r.task.ID, "Recovery: your session has waited for input"); n != 1 || r.typedPointers() != 1 {
		t.Fatalf("%d wake messages, typed %q", n, r.woke)
	}
	r.run(t, time.Minute, nil)
	r.tells(t)
	r.run(t, time.Minute, nil)
	inc = oneOf(t, r.c, recovery.Session)
	if inc.State != control.IncidentClosed || len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("after its update: %+v", inc)
	}
	if n := r.operatorNotes(t, waitNotice); len(n) != 0 {
		t.Errorf("legacy stall notices %q", n)
	}
	return r.c
}

// Recovery never types into a session held at a dialog, nor acts on a
// decision the operator overtook: a dialog-held session goes to the
// operator at once, undiagnosed; the operator stopping the plan while a
// diagnosis runs supersedes it, its wake never sent.
func sessionUnsafe(t *testing.T, mode recovery.Mode) *Coordinator {
	t.Run("dialog", func(t *testing.T) { sessionAtADialog(t, mode) })
	r := newSessionScenario(t, mode, true)
	t.Run("operator stop", func(t *testing.T) { sessionStoppedMidDiagnosis(t, r) })
	return r.c
}

// sessionAtADialog is the dialog half of sessionUnsafe.
func sessionAtADialog(t *testing.T, mode recovery.Mode) {
	r := newSessionScenario(t, mode, true)
	r.h.answer = decide(recovery.Wake, 10)
	r.waits()
	r.window().State, r.window().Dialog = "waiting", true
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	inc := oneOf(t, r.c, recovery.Session)
	if inc.State != control.IncidentEscalated || len(inc.Rounds) != 0 || r.h.calls() != 0 || !strings.Contains(inc.Escalation, "held at a dialog") {
		t.Fatalf("incident %+v, %d diagnoses", inc, r.h.calls())
	}
	if len(r.woke) != 0 || r.recoverySays(t, r.task.ID, "Recovery:") != 0 {
		t.Errorf("typed into a dialog: %q", r.woke)
	}
	if n := r.operatorNotes(t, "likely held at a dialog"); len(n) != 1 {
		t.Errorf("dialog notices %q", n)
	}
}

// sessionStoppedMidDiagnosis is the operator-stop half of sessionUnsafe.
func sessionStoppedMidDiagnosis(t *testing.T, r *sessionRig) {
	r.h.answer = decide(recovery.Wake, 10)
	r.h.hold()
	r.waits()
	// The diagnosis is dispatched on its own goroutine: a pass's call is
	// recorded once it signals entered.
	for end := r.now.Add(reconcile.StallWait + 12*time.Minute); !sessionDiagnosisEntered(t, r); {
		if !r.now.Before(end) {
			t.Fatal("no diagnosis was dispatched")
		}
		r.advance(4 * time.Minute)
		pass(t, r.c)
	}
	if inc := oneOf(t, r.c, recovery.Session); inc.State != control.IncidentDiagnosing {
		t.Fatalf("not diagnosing: %+v", inc)
	}
	st, _ := snapshotOf(r.c.Service.Store)
	execute(t, r.c.Service, control.Request{Op: "stop", ID: r.plan.ID, Version: st.Items[r.plan.ID].Version})
	pass(t, r.c)
	close(r.h.gate)
	r.c.state().wg.Wait()
	r.pass(t)
	inc := oneOf(t, r.c, recovery.Session)
	if inc.State != control.IncidentClosed || len(inc.Actions) != 0 || r.c.runningDiagnoses() != 0 {
		t.Fatalf("after a stop: %+v", inc)
	}
	if len(r.woke) != 0 || r.recoverySays(t, r.task.ID, "Recovery:") != 0 {
		t.Errorf("woke a stopped plan's session: %q", r.woke)
	}
}

// sessionDiagnosisEntered reports whether a held diagnosis call arrived,
// waiting for the one a pass that started a round dispatched.
func sessionDiagnosisEntered(t *testing.T, r *sessionRig) bool {
	t.Helper()
	if r.c.runningDiagnoses() == 0 {
		return false
	}
	r.h.awaitCalls(t, 1)
	return true
}

// In legacy a stalled session is told as it always was, once, with every
// class registered: no incident and no diagnosis.
func sessionLegacyParity(t *testing.T) {
	r := newSessionScenario(t, recovery.Legacy, true)
	r.h.answer = decide(recovery.Wake, 10)
	r.waits()
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	if n := r.operatorNotes(t, "without asking through the server"); len(n) != 1 {
		t.Fatalf("notices %q", n)
	}
	if r.recoverySays(t, r.task.ID, "Recovery:") != 0 || r.typedPointers() != len(r.woke) {
		t.Errorf("legacy typed more than the inbox's pointers: %q", r.woke)
	}
	noIncidents(t, r.c, r.h.calls())
}
