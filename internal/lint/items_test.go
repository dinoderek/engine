package lint

import (
	"fmt"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// item is a well-formed server task t<n>, with open as its Open section,
// depending on the given tasks. It has no card key, Requires or harness
// section: those are structured.
func item(n int, open string, deps ...int) control.Item {
	it := control.Item{ID: fmt.Sprintf("t%d", n), Kind: "task", Body: "## Outcome\nIt works.\n\n## Open\n" + open + "\n\n## Tests\nA unit test.\n"}
	for _, d := range deps {
		it.Depends = append(it.Depends, fmt.Sprintf("t%d", d))
	}
	return it
}

func TestItemsAppliesThePlanRulesToServerTasks(t *testing.T) {
	noTests := item(3, "")
	noTests.Body = "## Outcome\nIt works."
	emptyOutcome := item(4, "", 2)
	emptyOutcome.Body = "## Outcome\n\n## Tests\nA unit test."
	for _, tc := range []struct {
		name  string
		items []control.Item
		want  string
	}{
		{"a good plan passes, in any order", []control.Item{item(4, "", 2, 3), item(2, "- Which name?"), item(3, "None")}, ""},
		{"no tasks", nil, "the feature has no tasks"},
		{"sections, by task number", []control.Item{emptyOutcome, item(2, ""), noTests},
			"t3: no ## Tests section\nt4: an empty ## Outcome section\nno acceptance task: no task is blocked by every other task"},
		{"a cycle has no acceptance task", []control.Item{item(2, "", 3), item(3, "", 2)},
			"t2: is in a dependency cycle\nt3: is in a dependency cycle\nno acceptance task: no task is blocked by every other task"},
		{"a dependency outside the plan is no edge", []control.Item{item(2, "", 9), item(3, "", 2)}, ""},
		{"a shared open question", []control.Item{item(2, "- Which name?"), item(3, "- which  NAME? (`low`)", 2)},
			`t3: open question "which name?" is also on t2: give it one owner card`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := texts(Items(tc.items)); got != tc.want {
				t.Errorf("problems:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestPlanAddsTheAcceptanceRuleInPlanDeliveryOnly(t *testing.T) {
	twoTerminal := []control.Item{item(2, ""), item(3, "")}
	dropped := item(3, "")
	dropped.State, dropped.Body = control.StateCancelled, ""
	for _, tc := range []struct {
		name  string
		plan  control.Item
		items []control.Item
		want  string
	}{
		{"task delivery", control.Item{Delivery: control.DeliveryTask}, twoTerminal, "no acceptance task: no task is blocked by every other task"},
		{"a plan from before delivery", control.Item{}, twoTerminal, "no acceptance task: no task is blocked by every other task"},
		{"plan delivery", control.Item{Delivery: control.DeliveryPlan}, twoTerminal,
			"no acceptance task: no task is blocked by every other task\nplan delivery: 2 tasks are terminal (t2, t3): one acceptance task must depend, directly or not, on every other"},
		{"plan delivery, no tasks", control.Item{Delivery: control.DeliveryPlan}, nil, "the feature has no tasks"},
		{"a dropped task is no part of the plan", control.Item{Delivery: control.DeliveryPlan}, []control.Item{item(2, ""), dropped}, ""},
		{"plan delivery passes", control.Item{Delivery: control.DeliveryPlan}, []control.Item{item(2, ""), item(3, "", 2)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := texts(Plan(tc.plan, tc.items, nil)); got != tc.want {
				t.Errorf("problems:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// Only what a drop may leave a running plan without is a gap: a card's or a
// graph's own fault is not.
func TestOnlyAMissingFinalTaskIsAGap(t *testing.T) {
	bare := item(4, "", 5)
	bare.Body = ""
	for _, p := range Plan(control.Item{Delivery: control.DeliveryPlan}, []control.Item{item(2, ""), item(3, ""), bare, item(5, "", 4)}, nil) {
		if want := p.Task == ""; p.Gap != want {
			t.Errorf("%q is a gap: %t, want %t", p, p.Gap, want)
		}
	}
	if p := Plan(control.Item{}, nil, nil); len(p) != 1 || !p[0].Gap {
		t.Errorf("a plan without tasks: %+v", p)
	}
}

// Plan delivery makes a cycle of a dependency through a task outside the
// plan that waits on one of its tasks: that task waits for the whole plan.
func TestPlanFindsTheCyclesPlanDeliveryMakes(t *testing.T) {
	a, b, c := item(2, "", 9), item(3, ""), item(4, "", 2, 3)
	a.Plan, b.Plan, c.Plan = "p1", "p1", "p1"
	outside := []control.Item{{ID: "p8", Kind: "plan", State: "planned"}, {ID: "t9", Kind: "task", Plan: "p8", State: "todo", Depends: []string{"t3"}}}
	plan := control.Item{ID: "p1", Kind: "plan", Delivery: control.DeliveryPlan}
	cycle := ": plan delivery: is in a dependency cycle through a task outside the plan, which waits for the whole plan"
	want := "t2" + cycle + "\nt4" + cycle // t4 waits on t2
	if got := texts(Plan(plan, []control.Item{a, b, c}, outside)); got != want {
		t.Errorf("plan delivery: %q, want %q", got, want)
	}
	plan.Delivery = control.DeliveryTask
	if got := texts(Plan(plan, []control.Item{a, b, c}, outside)); got != "" {
		t.Errorf("task delivery: %q", got)
	}
}

func TestDeliveredAcceptanceRemainsInConvertedGraph(t *testing.T) {
	plan := control.Item{Delivery: control.DeliveryPlan, State: "done", Delivered: &control.PlanDelivery{Task: "t4"}}
	prior, final := item(1, ""), item(4, "")
	prior.State, final.State = "done", "done"
	if got := Plan(plan, []control.Item{prior, final}, nil); len(got) != 0 {
		t.Fatal(got)
	}
	a, b := item(2, ""), item(3, "")
	a.State, b.State = "done", "done"
	a.Integrated, b.Integrated = &control.TaskIntegration{}, &control.TaskIntegration{}
	final.Depends = []string{a.ID, b.ID}
	if got := Plan(plan, []control.Item{prior, a, b, final}, nil); len(got) != 0 {
		t.Fatal(got)
	}
}
