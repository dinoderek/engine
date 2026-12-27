package controlrun

import (
	"path/filepath"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// TestAWaitingPlanSurvivesARestartAndStartsOnThePassAfterItsWaitIsDone
// restarts the server while a plan waits: the wait is kept, and the first
// pass after the plan it waits on is done starts it and dispatches its
// planner, as engine run would.
func TestAWaitingPlanSurvivesARestartAndStartsOnThePassAfterItsWaitIsDone(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "db")
	c, _, repo, _, _ := setupAt(t, path)
	plan := func(title string) control.Item {
		p := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: title, Repo: repo.ID, Body: "Requirements"}})
		return execute(t, c.Service, control.Request{Op: "approve", ID: p.ID, Version: p.Version})
	}
	first, waiter := plan("First"), plan("Waiter")
	execute(t, c.Service, control.Request{Op: "run", ID: first.ID})
	execute(t, c.Service, control.Request{Op: "run", ID: waiter.ID, Item: control.Item{After: []string{first.ID}}})
	pass(t, c)
	pass(t, c)
	if st, _ := snapshotOf(c.Service.Store); st.Items[waiter.ID].Coordinating || st.Items[waiter.ID].Attempt != "" {
		t.Fatalf("the waiter started before %s was done: %+v", first.ID, st.Items[waiter.ID])
	}
	store := restartStore(t, c.Service.Store, path)
	c, _ = coordinatorOn(t, store)
	mutate(t, store, func(tx *control.Tx) error {
		tx.PutItem(control.Item{ID: "t900", Kind: "task", Repo: first.Repo, Plan: first.ID, Title: "Built", State: "done", Version: 1})
		return nil
	})
	for _, state := range []string{"planned", "done"} {
		st, _ := snapshotOf(store)
		execute(t, c.Service, control.Request{Op: "state", ID: first.ID, Version: st.Items[first.ID].Version, State: state})
	}
	pass(t, c)
	st, _ := snapshotOf(store)
	started := st.Items[waiter.ID]
	if !started.Coordinating || started.After != nil || started.Attempt == "" {
		t.Fatalf("the pass after %s was done did not start and dispatch the waiter: %+v", first.ID, started)
	}
	runs := 0
	for _, u := range st.Updates {
		if u.Item == waiter.ID && u.Kind == "run" && u.Author == "coordinator" {
			runs++
		}
	}
	if runs != 1 {
		t.Fatalf("%d start updates, want 1", runs)
	}
}
