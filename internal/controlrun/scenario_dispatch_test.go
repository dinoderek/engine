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

var dispatchScenarios = []scenario{
	{recovery.Dispatch, progressing, dispatchProgressing},
	{recovery.Dispatch, stalled, dispatchStalled},
	{recovery.Dispatch, unsafe, dispatchUnsafe},
}

var dispatchLegacy = []legacyScenario{{recovery.Dispatch, dispatchLegacyParity}}

// newDispatchScenario is a dispatch rig with every class registered in
// mode, its task refused on devbox for a transient reason.
func newDispatchScenario(t *testing.T, mode recovery.Mode) *dispatchRig {
	t.Helper()
	r := newDispatchRig(t, mode)
	everyClass(r.c, mode)
	r.devbox.refuse, r.devbox.refuseCause = "a window demo-3 exists", hostops.CauseTransient
	return r
}

// heldDispatchDiagnosis holds the diagnoses of either host at a gate, runs
// one pass without waiting for them, and returns once one is recorded:
// the release closes the gates and waits for the reply.
func heldDispatchDiagnosis(t *testing.T, r *dispatchRig) func() {
	t.Helper()
	for _, d := range r.diags {
		d.hold()
	}
	r.now = r.now.Add(time.Minute)
	pass(t, r.c)
	select {
	case <-r.diags[0].entered:
	case <-r.diags[1].entered:
	case <-time.After(30 * time.Second):
		t.Fatal("no diagnosis was dispatched")
	}
	return func() {
		for _, d := range r.diags {
			close(d.gate)
		}
		r.c.state().wg.Wait()
		for _, d := range r.diags {
			d.mu.Lock()
			d.gate = nil
			d.mu.Unlock()
		}
	}
}

// A refusal that clears on retry is waited out: one incident however many
// passes refuse it, neither the refused-launch question nor the 30-minute
// notice while it waits, and once the retry launches the same attempt
// runs and the incident closes with no intervention.
func dispatchProgressing(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newDispatchScenario(t, mode)
	r.answer(recovery.Wait, 15)
	r.pass(t)
	r.passTo(t, 31*time.Minute)
	inc := oneOf(t, r.c, recovery.Dispatch)
	if inc.Cause != reconcile.CauseRefused || inc.Target != r.task.ID || inc.State == control.IncidentClosed {
		t.Fatalf("incident %+v", inc)
	}
	if n := r.toOperator(t, r.task.ID, thirtyMinuteNotice); n != 0 || r.questions(t) != 0 {
		t.Fatalf("legacy handling ran: %d notices, %d questions", n, r.questions(t))
	}
	r.devbox.refuse = ""
	r.pass(t)
	r.pass(t)
	inc = oneOf(t, r.c, recovery.Dispatch)
	if at := r.current(t); at.State != "running" || len(r.attempts(t, r.task.ID)) != 1 || inc.State != control.IncidentClosed ||
		!strings.Contains(inc.Reason, "no longer observed") || len(inc.Actions) != 0 {
		t.Fatalf("after the retry launched: %+v, incident %+v", at, inc)
	}
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		onlyProposals(t, r.c)
	}
	return r.c
}

// A refused dispatch is reassigned to another host in auto, after a
// policy narrowed while its first diagnosis ran rejected that decision:
// nothing moved under the narrowed policy, and the next round, under the
// policy restored, starts it on mac and verifies it there. Advise only
// proposes the reassign: the dispatch stays reserved on devbox.
func dispatchStalled(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newDispatchScenario(t, mode)
	r.answer(recovery.Reassign, 5)
	r.pass(t)
	r.mac.status.FreeSlots, r.mac.status.FreeHeavySlots = 1, 1
	r.passTo(t, reconcile.DispatchWait-time.Minute)
	release := heldDispatchDiagnosis(t, r)
	r.c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode, Classes: map[recovery.Class]recovery.Stated{
		recovery.Dispatch: {Actions: recovery.Allowlist{Set: true, Actions: []recovery.Action{recovery.Wait}}}}})
	release()
	before, _ := snapshotOf(r.c.Service.Store)
	r.pass(t)
	inc := oneOf(t, r.c, recovery.Dispatch)
	if len(inc.Actions) != 0 || !strings.HasPrefix(inc.Rounds[0].Outcome, "superseded") || len(r.mac.launches) != 0 {
		t.Fatalf("acted under a narrowed policy: %+v, rounds %q", inc.Actions, outcomes(inc))
	}
	unchanged(t, r.c, before, r.task.ID)
	r.c.Config.Recovery = policyIn(mode)
	r.passTo(t, reconcile.DispatchWait+10*time.Minute)
	inc = oneOf(t, r.c, recovery.Dispatch)
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		proposed(t, inc, recovery.Reassign)
		onlyProposals(t, r.c)
		if at := r.current(t); at.State != "dispatching" || at.Host != "devbox" || len(r.attempts(t, r.task.ID)) != 1 || len(r.mac.launches) != 0 ||
			r.toOperator(t, r.task.ID, "Recovery recommends reassign on "+r.task.ID) == 0 {
			t.Fatalf("advise acted, or recommended nothing: %+v", r.attempts(t, r.task.ID))
		}
		return r.c
	}
	all := r.attempts(t, r.task.ID)
	if len(all) != 2 || all[0].Reason != control.EndRefused || all[1].Host != "mac" || all[1].State != "running" || len(r.mac.launches) != 1 {
		t.Fatalf("attempts %+v", all)
	}
	if inc.State != control.IncidentClosed || len(inc.Actions) != 1 || inc.Actions[0].Action != string(recovery.Reassign) ||
		inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("incident %+v", inc)
	}
	return r.c
}

// A launch of unknown outcome never authorizes a second worker: its
// window is there, so the reconcile decided is refused, and once its run
// is recorded the dispatch adopts it. One attempt, one launch, on devbox.
func dispatchUnsafe(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newDispatchRig(t, mode)
	everyClass(r.c, mode)
	r.uncertain(t, recovery.Reconcile)
	at := r.current(t)
	r.devbox.status.Windows = append(r.devbox.status.Windows, hostops.Window{Name: "demo-3", ID: "@1", Alive: true})
	r.pass(t)
	inc := oneOf(t, r.c, recovery.Dispatch)
	for _, a := range inc.Actions {
		if a.Status != control.ActionProposed {
			t.Fatalf("acted on an uncertain launch: %+v", a)
		}
	}
	r.launched(at)
	r.pass(t)
	r.pass(t)
	all := r.attempts(t, r.task.ID)
	if len(all) != 1 || all[0].State != "running" || all[0].ID != at.ID || len(r.devbox.launches) > 1 || len(r.mac.launches) != 0 {
		t.Fatalf("attempts %+v, launches devbox %d mac %d", all, len(r.devbox.launches), len(r.mac.launches))
	}
	if inc = oneOf(t, r.c, recovery.Dispatch); inc.State != control.IncidentClosed {
		t.Errorf("incident %+v", inc)
	}
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		onlyProposals(t, r.c)
	} else if len(inc.Actions) != 0 {
		t.Errorf("auto recorded an action on an uncertain launch: %+v", inc.Actions)
	}
	return r.c
}

// In legacy a refused dispatch keeps today's question and 30-minute
// notice, with every class registered: no incident and no diagnosis.
func dispatchLegacyParity(t *testing.T) {
	r := newDispatchScenario(t, recovery.Legacy)
	r.answer(recovery.Reassign, 5)
	r.pass(t)
	r.passTo(t, 31*time.Minute)
	noIncidents(t, r.c, r.diagnoses())
	if r.questions(t) != 1 || r.toOperator(t, r.task.ID, thirtyMinuteNotice) != 1 || r.current(t).State != "dispatching" {
		t.Errorf("legacy: %d questions, %d notices", r.questions(t), r.toOperator(t, r.task.ID, thirtyMinuteNotice))
	}
}
