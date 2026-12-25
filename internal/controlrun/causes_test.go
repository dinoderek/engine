package controlrun

import (
	"slices"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// stuckNow is what is stuck as of c's clock.
func stuckNow(t *testing.T, c *Coordinator) []control.Stuck {
	t.Helper()
	var out []control.Stuck
	inTx(t, c.Service.Store, func(tx *control.Tx) { out = control.StuckItems(tx, c.now()) })
	return out
}

// wantStuck fails unless exactly the entries of want, by ID, are stuck, in
// any order.
func wantStuck(t *testing.T, c *Coordinator, when string, want ...string) {
	t.Helper()
	got := []string{}
	entries := stuckNow(t, c)
	for _, s := range entries {
		got = append(got, s.ID)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: stuck %q, want %q: %+v", when, got, want, entries)
	}
}

// A task no host can take is stuck whichever priority turn starts it.
func TestATaskOfALaterTurnThatNoHostCanTakeIsStuck(t *testing.T) {
	t.Parallel()
	for _, priority := range []string{"", "P1"} {
		t.Run("beside one of priority "+priority, func(t *testing.T) {
			t.Parallel()
			c, _, _, plan, task := setup(t)
			other := priorityTask(t, c, plan, priority)
			priorityTask(t, c, plan, "", task.ID, other.ID)
			mutate(t, c.Service.Store, func(tx *control.Tx) error {
				it, _ := tx.Item(task.ID)
				it.Harness = "absent"
				tx.PutItem(it)
				return nil
			})
			pass(t, c)
			pass(t, c)
			wantStuck(t, c, "nowhere to start", task.ID+"/blocked")
		})
	}
}

// A host that misses a read neither ends a task's wait for it nor starts the
// wait again.
func TestAMissedReadKeepsAWaitToStart(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := setup(t)
	h.status.SignedOut = []string{"claude"}
	pass(t, c) // plans it
	pass(t, c)
	before := stuckNow(t, c)
	for _, outage := range []bool{true, false} {
		h.outage = outage
		later(c, time.Minute)
		pass(t, c)
		if got := stuckNow(t, c); len(before) != 1 || len(got) != 1 || got[0].ID != before[0].ID || !got[0].Since.Equal(before[0].Since) {
			t.Errorf("outage %v: stuck %+v, want %+v", outage, got, before)
		}
	}
	h.status.SignedOut = nil
	pass(t, c)
	wantStuck(t, c, "once it is signed in")
}
