package lint

import (
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// Items returns every rule a server plan's tasks break, in task order;
// none means it passes.
func Items(items []control.Item) []Problem {
	if len(items) == 0 {
		return []Problem{{Text: "the feature has no tasks", Gap: true}}
	}
	items = slices.Clone(items)
	slices.SortStableFunc(items, func(a, b control.Item) int { return control.Number(a.ID) - control.Number(b.ID) })
	tasks := tasksOf(items)
	var problems []Problem
	for _, t := range tasks {
		for _, msg := range control.CardProblems(t.body) {
			problems = append(problems, Problem{Task: t.name, Text: msg})
		}
	}
	return append(problems, planProblems(tasks)...)
}

// Plan is Items for plan's tasks, plus, in plan delivery, the server's
// acceptance rule (control.AcceptanceTask), which it enforces once the plan
// is planned, and the cycles that only plan delivery makes
// (control.DependencyCycles) among plan, its tasks and the items outside
// it that its tasks wait on (outside). It sees only those items: an outside
// plan it lacks reads as task delivery. The server's writes refuse every
// such cycle. A dropped task is no part of the plan.
func Plan(plan control.Item, items, outside []control.Item) []Problem {
	items = slices.DeleteFunc(slices.Clone(items), func(t control.Item) bool { return t.State == control.StateCancelled })
	if control.EffectiveDelivery(plan) == control.DeliveryPlan {
		items = control.DeliveryTasks(plan, items)
	}
	problems := Items(items)
	if control.EffectiveDelivery(plan) != control.DeliveryPlan || len(items) == 0 {
		return problems
	}
	if _, err := control.AcceptanceTask(items); err != nil {
		problems = append(problems, Problem{Text: "plan delivery: " + err.Error(), Gap: true})
	}
	local := map[string]bool{}
	for _, p := range cycleProblems(tasksOf(items)) {
		local[p.Task] = true
	}
	graph := append(append([]control.Item{plan}, items...), outside...)
	for _, id := range control.DependencyCycles(graph) {
		if !local[id] && slices.ContainsFunc(items, func(t control.Item) bool { return t.ID == id }) {
			problems = append(problems, Problem{Task: id, Text: "plan delivery: is in a dependency cycle through a task outside the plan, which waits for the whole plan"})
		}
	}
	return problems
}

// tasksOf is what the plan rules read of items.
func tasksOf(items []control.Item) []task {
	out := make([]task, len(items))
	for i, it := range items {
		out[i] = task{name: it.ID, body: it.Body, deps: it.Depends}
	}
	return out
}
