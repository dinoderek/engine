package lint

import (
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// Items returns every rule a server plan's tasks break, in task order;
// none means it passes.
func Items(items []control.Item) []Problem {
	if len(items) == 0 {
		return []Problem{{Text: "the feature has no tasks"}}
	}
	items = slices.Clone(items)
	slices.SortStableFunc(items, func(a, b control.Item) int { return control.Number(a.ID) - control.Number(b.ID) })
	tasks := make([]task, len(items))
	var problems []Problem
	for i, it := range items {
		tasks[i] = task{name: it.ID, body: it.Body, deps: it.Depends}
		problems = append(problems, sectionProblems(tasks[i], serverSections)...)
	}
	return append(problems, planProblems(tasks)...)
}

// Plan is Items for plan's tasks, plus, in plan delivery, the server's
// acceptance rule (control.AcceptanceTask), which it enforces once the plan
// is planned.
func Plan(plan control.Item, items []control.Item) []Problem {
	problems := Items(items)
	if control.EffectiveDelivery(plan) != control.DeliveryPlan || len(items) == 0 {
		return problems
	}
	if _, err := control.AcceptanceTask(items); err != nil {
		problems = append(problems, Problem{Text: "plan delivery: " + err.Error()})
	}
	return problems
}
