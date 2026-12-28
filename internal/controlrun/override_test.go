package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// An item whose launch of unknown outcome the operator ended starts again on
// a new attempt once its host answers, whether a task or a planner.
func TestAForcedOverrideStartsAgain(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"todo", "failed"} {
		t.Run("task "+state, func(t *testing.T) {
			t.Parallel()
			c, h, _, _, task := setup(t)
			forceStuck(t, c, h, task, state)
			if state == "failed" {
				execute(t, c.Service, control.Request{Op: "override", ID: task.ID, State: "todo", Body: "try again"})
			}
			startsAgain(t, c, h, task)
		})
	}
	t.Run("planner", func(t *testing.T) {
		t.Parallel()
		c, h, plan := plannerSetup(t)
		forceStuck(t, c, h, plan, "prepare")
		st, _ := snapshotOf(c.Service.Store)
		execute(t, c.Service, control.Request{Op: "approve", ID: plan.ID, Version: st.Items[plan.ID].Version})
		execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
		startsAgain(t, c, h, plan)
	})
}

// forceStuck leaves item's launch with no outcome, then forces it to state.
func forceStuck(t *testing.T, c *Coordinator, h *host, item control.Item, state string) {
	t.Helper()
	h.unresolved = true
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	stuck := st.Attempts[st.Items[item.ID].Attempt]
	if stuck.State != "dispatching" {
		t.Fatalf("the launch is not unresolved: %+v", stuck)
	}
	execute(t, c.Service, control.Request{Op: "override", ID: item.ID, State: state, Body: "its host was down", Force: true})
	st, _ = snapshotOf(c.Service.Store)
	if at := st.Attempts[stuck.ID]; at.State != "ended" || st.Items[item.ID].State != state {
		t.Fatalf("forced to %s: %+v, attempt %+v", state, st.Items[item.ID], at)
	}
	h.unresolved = false
}

func startsAgain(t *testing.T, c *Coordinator, h *host, item control.Item) {
	t.Helper()
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if at := st.Attempts[st.Items[item.ID].Attempt]; at.State != "running" || len(h.launches) != 1 {
		t.Fatalf("no new session runs: %+v, %d launches", at, len(h.launches))
	}
}
