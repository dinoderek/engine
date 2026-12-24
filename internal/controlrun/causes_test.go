package controlrun

import (
	"slices"
	"testing"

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
