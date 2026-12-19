package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// A release whose replacement dies before it claims fails at once, not at
// its next check: the new death's own decision is carried out.
func TestAReleaseWhoseReplacementDiesUnclaimedFails(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Resume, minutes: 25})
	// One more slot, for the third dispatch.
	r.h.status.FreeSlots, r.h.status.FreeHeavySlots = 3, 3
	first := r.die(t, r.task, "panic: one")
	r.until(t, 5, "the resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != first.ID })
	r.advance(time.Minute)
	second := r.die(t, r.task, "panic: two")
	r.until(t, 5, "the second death's resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != second.ID })
	for _, inc := range r.deathIncidents(t) {
		if inc.Generation == first.ID && (len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionFailed) {
			t.Errorf("the first release did not fail: %+v", inc)
		}
	}
}

// A release in flight on a host the host class comes to handle fails, so
// the host class's pause of that host takes effect.
func TestAReleaseGivesWayToTheHostClassesPause(t *testing.T) {
	t.Parallel()
	r := newDeathRigOf(t, recovery.Auto, true, 1, answer{action: recovery.Resume, minutes: 25})
	r.allClasses(answer{action: recovery.Pause, kind: recovery.HostTarget, minutes: 20})
	spare := r.addHost("spare", 8<<30)
	spare.status.FreeSlots, spare.status.FreeHeavySlots = 0, 0
	first := r.die(t, r.task, "panic: one")
	r.until(t, 5, "the resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != first.ID })
	r.advance(2 * time.Minute)
	r.die(t, r.others[0], "panic: two")
	r.until(t, 8, "the host class pauses devbox", func() bool {
		paused := false
		if err := read(r.c.Service.Store, func(tx *control.Tx) error { paused = tx.Host("devbox").Paused; return nil }); err != nil {
			t.Fatal(err)
		}
		return paused
	})
	for _, inc := range r.deathIncidents(t) {
		if inc.Generation == first.ID && (len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionFailed) {
			t.Errorf("the release did not give way: %+v", inc)
		}
	}
}
