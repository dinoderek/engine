package controlrun

import (
	"slices"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// allClasses registers every class as serve does, the host class
// answering each of its diagnoses with a.
func (r *deathRig) allClasses(a answer) {
	r.c.Recovery = []RecoveryClass{MergeRecovery(), DispatchRecovery(), HostRecovery(), LimitRecovery(), DeathRecovery()}
	r.s.targets = map[string]answer{string(recovery.Host): a}
}

// deathIncidents are the death class's incidents, any state.
func (r *deathRig) deathIncidents(t *testing.T) []control.Incident {
	t.Helper()
	var out []control.Incident
	for _, inc := range r.incidents(t) {
		if inc.Class == string(recovery.Death) {
			out = append(out, inc)
		}
	}
	return out
}

// A host-wide loss the host class handles is its alone: the death class
// opens nothing, and the lost tasks resume uncounted as in legacy, off
// the host recovery paused.
func TestAHostWideLossTheHostClassHandlesIsLegacys(t *testing.T) {
	t.Parallel()
	r := newDeathRigOf(t, recovery.Auto, true, 1, answer{action: recovery.Resume, kind: recovery.HostTarget, minutes: 20})
	r.allClasses(answer{action: recovery.Pause, kind: recovery.HostTarget, minutes: 20})
	spare := r.addHost("spare", 8<<30)
	spare.status.FreeSlots, spare.status.FreeHeavySlots = 4, 4
	lost := map[string]string{r.task.ID: r.currentOf(t, r.task.ID).ID, r.others[0].ID: r.currentOf(t, r.others[0].ID).ID}
	r.h.status.Windows, r.h.status.TmuxStart = nil, 2000
	for range 5 {
		r.pass(t)
	}
	if deaths := r.deathIncidents(t); len(deaths) != 0 {
		t.Errorf("the death class opened %+v", deaths)
	}
	if !slices.ContainsFunc(r.incidents(t), func(inc control.Incident) bool {
		return inc.Class == string(recovery.Host) && inc.Cause == reconcile.CauseLost && inc.Target == ""
	}) {
		t.Errorf("no host incident for the loss: %+v", r.incidents(t))
	}
	if notes := r.operatorNotes(t, "devbox's tmux restarted; 2 tasks will resume."); len(notes) != 1 {
		t.Errorf("the host's notice: %q", r.operatorNotes(t, "tmux restarted"))
	}
	for id, at := range lost {
		if cur := r.currentOf(t, id); cur.ID == at || cur.State != "running" || r.attempt(t, at).Crashed {
			t.Errorf("%s was not resumed uncounted: %+v", id, cur)
		}
	}
}

// A burst of deaths the host class handles, in advise, holds neither
// death: both tasks are dispatched again as in legacy, and the second
// death's notice says so.
func TestABurstTheHostClassHandlesHoldsNoDeath(t *testing.T) {
	t.Parallel()
	r := newDeathRigOf(t, recovery.Advise, true, 1, answer{action: recovery.Wait, minutes: 20})
	r.allClasses(answer{action: recovery.Wait, kind: recovery.HostTarget, minutes: 20})
	first := r.die(t, r.task, "panic: one")
	second := r.die(t, r.others[0], "panic: two")
	if !first.Crashed || !second.Crashed {
		t.Fatalf("the deaths: %+v %+v", first, second)
	}
	r.pass(t)
	r.pass(t)
	for _, at := range []control.Attempt{first, second} {
		if cur := r.currentOf(t, at.Item); cur.ID == at.ID || cur.State != "running" {
			t.Errorf("%s was held: %+v", at.Item, cur)
		}
	}
	for _, inc := range r.deathIncidents(t) {
		if inc.State == control.IncidentOpen {
			t.Errorf("a death incident is still open: %+v", inc)
		}
	}
	if n := len(r.operatorNotes(t, "dispatched again as a resume.")); n == 0 {
		t.Error("no death's notice says it is dispatched again as in legacy")
	}
}
