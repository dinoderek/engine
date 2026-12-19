package controlrun

import (
	"slices"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// Each update the coordinator writes on a task's integration wakes its
// executor, as the merge queue's do.
func TestIntegrationUpdatesWakeTheExecutor(t *testing.T) {
	t.Parallel()
	c, _, _, _, task := setup(t)
	coordinator := control.Actor{Name: "coordinator", Role: "coordinator"}
	for _, kind := range []string{control.KindIntegrated, control.KindIntegrateTurn, control.KindIntegrateRefused, control.KindIntegrateWithdrawn} {
		mutate(t, c.Service.Store, func(tx *control.Tx) error {
			u := tx.AppendUpdate(coordinator, control.Request{ID: task.ID}, kind, kind, c.now())
			if _, last := pendingRange(tx, task, control.Attempt{ID: "worker", Seen: u.ID - 1}); last != u.ID {
				t.Errorf("%s does not wake the executor: last %d, want %d", kind, last, u.ID)
			}
			return nil
		})
	}
}

// A task depending on another plan's integrated task is blocked until that
// plan is delivered.
func TestAPassBlocksATaskOnAnotherPlansIntegratedTask(t *testing.T) {
	t.Parallel()
	c, _, repo, _, task := setup(t)
	other := control.Item{ID: "p900", Kind: "plan", Repo: repo.ID, State: "planned", Delivery: control.DeliveryPlan}
	dep := control.Item{ID: "t901", Kind: "task", Repo: repo.ID, Plan: other.ID, State: "done", Integrated: &control.TaskIntegration{Commit: "c"}}
	task.Depends = []string{dep.ID}
	for _, delivered := range []bool{false, true} {
		if delivered {
			other.State = "done"
		}
		mutate(t, c.Service.Store, func(tx *control.Tx) error {
			tx.PutItem(other)
			tx.PutItem(dep)
			tx.PutItem(task)
			return nil
		})
		inTx(t, c.Service.Store, func(tx *control.Tx) {
			if blocked := record(tx, task).Blocked; slices.Contains(blocked, dep.ID) == delivered {
				t.Errorf("delivered %v: blocked by %v", delivered, blocked)
			}
		})
	}
}
