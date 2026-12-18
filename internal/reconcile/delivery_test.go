package reconcile

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// A plan in plan delivery is done only on its verified delivery, never
// because every task is done; a plan in task delivery is.
func TestOnlyATaskDeliveryPlanIsDoneWhenItsTasksAre(t *testing.T) {
	for mode, want := range map[string]string{control.DeliveryTask: "state p1 done finished", control.DeliveryPlan: ""} {
		root := plan("planned")
		root.Coordinating, root.Delivery = true, mode
		if got := shows(Decide(view(root, task(2, "done"), task(3, "done", "t2")))); got != want {
			t.Errorf("%s delivery: %q, want %q", mode, got, want)
		}
	}
}
