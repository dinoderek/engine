package reconcile

import (
	"strings"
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

// A plan in plan delivery whose tasks changed nothing has no delivery to
// verify: it is done as one in task delivery is, and stays coordinated until
// its unused branch is gone.
func TestAPlanWithNothingToDeliverIsDoneWhenItsTasksAre(t *testing.T) {
	finished := func(root Item, n int, why string) Item {
		i := task(n, "done")
		i.Plan, i.Result, i.NoChange = root.ID, why, &control.NoChange{Head: "e"}
		return i
	}
	root := plan("planned")
	root.Coordinating, root.Delivery, root.Integration = true, control.DeliveryPlan, &control.Integration{Branch: "b", Base: "x", Tip: "x"}
	acts := Decide(view(root, finished(root, 2, "Nothing to do"), finished(root, 3, "Not worth it")))
	if got := shows(acts); got != "state p1 done finished" || !strings.Contains(acts[0].Parts.Detail, "(no change: Nothing to do)") {
		t.Fatalf("%q, %+v", got, acts)
	}
	root.State, root.NoChange = "done", &control.NoChange{}
	if got := shows(Decide(view(root, finished(root, 2, "Nothing to do")))); got != "" {
		t.Errorf("with its branch on origin: %q, want no stop", got)
	}
	root.NoChange = &control.NoChange{BranchDeleted: true}
	if got := shows(Decide(view(root, finished(root, 2, "Nothing to do")))); !strings.Contains(got, "stop") {
		t.Errorf("cleaned up: %q, want it stopped", got)
	}
}
