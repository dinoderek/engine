package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// uncertain dispatches the rig's task to devbox, whose launches end with
// no reply and no effect, and passes until its incident is diagnosed, the
// diagnosis answering action.
func (r *dispatchRig) uncertain(t *testing.T, action recovery.Action) {
	t.Helper()
	r.devbox.unresolved = true
	r.answer(action, 5)
	r.pass(t)
	r.passTo(t, reconcile.DispatchWait)
	if inc := r.only(t); inc.Cause != reconcile.CauseUncertain || inc.State != control.IncidentDiagnosing {
		t.Fatalf("incident %+v", inc)
	}
}

// launched adds the attempt's run, in a window, to devbox's status, as a
// spawn whose reply was lost leaves it.
func (r *dispatchRig) launched(at control.Attempt) {
	r.devbox.status.Runs = append(r.devbox.status.Runs, hostops.Run{Name: "demo-3",
		Record: session.Record{RunID: at.RunID, Name: "demo-3", Tmux: "engine:@1", Harness: at.Harness}})
}

// A launch of unknown outcome whose window is there is never reconciled:
// the decision is superseded, and once its run is recorded the replay
// adopts it. Nothing launches a second worker.
func TestAnUncertainLaunchWithItsWindowIsAdoptedNeverRelaunched(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.uncertain(t, recovery.Reconcile)
	at := r.current(t)
	r.devbox.status.Windows = append(r.devbox.status.Windows, hostops.Window{Name: "demo-3", ID: "@1", Alive: true})
	r.pass(t)
	inc := r.only(t)
	if len(inc.Actions) != 0 || !strings.Contains(outcomes(inc)[0], "superseded: dispatch has not completed: host devbox has a window demo-3") {
		t.Fatalf("incident %+v", inc)
	}
	r.launched(at)
	r.pass(t)
	r.pass(t)
	all := r.attempts(t, r.task.ID)
	if len(all) != 1 || all[0].State != "running" || all[0].ID != at.ID {
		t.Fatalf("attempts %+v", all)
	}
	if inc = r.only(t); inc.State != control.IncidentClosed || len(inc.Actions) != 0 {
		t.Errorf("incident %+v", inc)
	}
}

// A launch of unknown outcome on a host that cannot be read waits: the
// decision to reconcile is superseded each time, the incident stays open
// while nothing is seen of the host, and the dispatch stays reserved.
func TestAnUncertainLaunchOnAnUnreadHostWaits(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.uncertain(t, recovery.Reconcile)
	r.devbox.outage = true
	r.passTo(t, reconcile.DispatchWait+6*time.Minute)
	inc := r.only(t)
	if len(inc.Actions) != 0 || inc.State == control.IncidentClosed || len(inc.Rounds) < 2 {
		t.Fatalf("incident %+v", inc)
	}
	for _, o := range outcomes(inc) {
		if o != "" && !strings.Contains(o, "host devbox could not be read this pass") {
			t.Fatalf("outcomes %q", outcomes(inc))
		}
	}
	if all := r.attempts(t, r.task.ID); len(all) != 1 || all[0].State != "dispatching" {
		t.Errorf("attempts %+v", all)
	}
}

// A launch of unknown outcome its host shows nothing of is reconciled, by
// the operator's rule on a fresh read, and dispatched again once; the
// incident is recovered once that dispatch runs.
func TestAProvenAbsentLaunchIsReconciledAndRedispatchedOnce(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.uncertain(t, recovery.Reconcile)
	r.pass(t)
	all := r.attempts(t, r.task.ID)
	if len(all) != 1 || all[0].State != "ended" || all[0].Reason != control.EndVanished {
		t.Fatalf("attempts %+v", all)
	}
	r.devbox.unresolved = false
	r.pass(t)
	r.pass(t)
	r.pass(t)
	all = r.attempts(t, r.task.ID)
	if len(all) != 2 || all[1].State != "running" || len(r.devbox.launches) != 1 {
		t.Fatalf("attempts %+v, launches %d", all, len(r.devbox.launches))
	}
	inc := r.only(t)
	if inc.State != control.IncidentClosed || len(inc.Actions) != 1 || inc.Actions[0].Action != string(recovery.Reconcile) ||
		inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("incident %+v", inc)
	}
}

// A reservation never launched, as engine serve stopping between reserving
// and launching leaves one, whose host's run records cannot be read is
// stale: recovery reassigns it to another host.
func TestAStaleReservationIsReassigned(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.devbox.status.RunsError = "permission denied"
	r.devbox.unresolved = true
	r.pass(t)
	at := r.current(t)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		at.Launching = false
		tx.PutAttempt(at)
		return nil
	})
	r.answer(recovery.Reassign, 5)
	r.mac.status.FreeSlots, r.mac.status.FreeHeavySlots = 1, 1
	r.passTo(t, reconcile.DispatchWait+3*time.Minute)
	all := r.attempts(t, r.task.ID)
	if len(all) != 2 || all[0].Reason != control.EndRefused || all[0].Refusal != "reassigned by recovery" || all[1].Host != "mac" || all[1].State != "running" {
		t.Fatalf("attempts %+v", all)
	}
	if inc := r.only(t); inc.Cause != reconcile.CauseStale || inc.State != control.IncidentClosed || r.devbox.calls != 1 {
		t.Errorf("incident %+v, devbox calls %d", inc, r.devbox.calls)
	}
}

// A planner's refused dispatch is recovery's too: no refused-launch
// question asks about it while recovery handles it, and it is never
// reconciled.
func TestAPlannersRefusedDispatchIsHandledButNeverReconciled(t *testing.T) {
	t.Parallel()
	r := newPlannerRig(t, recovery.Auto)
	r.devbox.refuse, r.devbox.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	r.answer(recovery.Reconcile, 15)
	r.pass(t)
	r.passTo(t, reconcile.DispatchWait+2*time.Minute)
	inc := r.only(t)
	if inc.Target != r.task.ID || inc.Cause != reconcile.CauseRefused || len(inc.Actions) != 0 ||
		!strings.Contains(outcomes(inc)[0], "superseded: a planner's dispatch is retried each pass, never reconciled") {
		t.Fatalf("incident %+v", inc)
	}
	if r.questions(t) != 0 || r.current(t).State != "dispatching" {
		t.Errorf("%d questions, attempt %+v", r.questions(t), r.current(t))
	}
}
