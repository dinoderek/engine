package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// A quiet host gets no dispatch, whatever the passes, until the hold's end,
// when the next pass dispatches with no command run.
func TestAQuietHostGetsNoDispatchUntilTheHoldsEnd(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now := time.Now()
	if c.Service.Now != nil {
		now = c.Service.Now()
	}
	clock := func() time.Time { return now }
	c.Service.Now = clock
	if _, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"},
		control.Request{Op: control.OpHostQuiet, ID: "devbox", Body: "Measure", QuietSeconds: 3600, Key: "q"}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		pass(t, c)
	}
	if st, _ := snapshotOf(c.Service.Store); len(st.Attempts) != 0 || h.calls != 0 {
		t.Fatalf("a quiet host took work: %d attempts, %d launches", len(st.Attempts), h.calls)
	}
	now = now.Add(time.Hour)
	pass(t, c)
	pass(t, c)
	if st, _ := snapshotOf(c.Service.Store); h.calls != 1 || st.Items[task.ID].State != "running" {
		t.Fatalf("after the end: %d launches, task %s", h.calls, st.Items[task.ID].State)
	}
}
