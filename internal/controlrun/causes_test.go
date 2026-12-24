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
	for _, s := range stuckNow(t, c) {
		got = append(got, s.ID)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: stuck %q, want %q", when, got, want)
	}
}
