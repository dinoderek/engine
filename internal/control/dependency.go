package control

import "slices"

// Satisfies reports whether dep, a plan or task, no longer holds back a
// consumer in plan consumer ("" for none): it is done and, for a task
// integrated into its plan's branch, either the consumer is in its plan
// or that plan, depPlan, is delivered (done). Every reader of a dependency
// or wait goes through it: inside a plan in plan delivery an integrated task
// unblocks its dependants, while everything outside waits for the plan's
// delivery to the default branch.
func Satisfies(dep, depPlan Item, consumer string) bool {
	if dep.State != "done" {
		return false
	}
	return dep.Integrated == nil || dep.Plan == consumer || depPlan.State == "done"
}

// Satisfied is Satisfies, reading dep's plan.
func Satisfied(tx *Tx, consumer string, dep Item) bool { return satisfied(tx, consumer, dep) }

func satisfied(g depGraph, consumer string, dep Item) bool {
	if dep.Kind != "task" || dep.Integrated == nil {
		return dep.State == "done"
	}
	return Satisfies(dep, g.item(dep.Plan), consumer)
}

// depGraph is what the cycle checks read: a store transaction, or the items
// of a plan view (itemSet).
type depGraph interface {
	item(id string) Item
	ItemsOfPlan(plan string) []Item
}

// itemSet is a depGraph of the items it holds.
type itemSet map[string]Item

func (s itemSet) item(id string) Item { return s[id] }

func (s itemSet) ItemsOfPlan(plan string) []Item {
	var out []Item
	for _, it := range s {
		if it.Plan == plan {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(a, b Item) int { return Number(a.ID) - Number(b.ID) })
	return out
}

// DependencyCycles are the tasks among items that wait on themselves,
// directly or through others, counting what plan delivery adds: a consumer
// outside a plan in plan delivery waits for the plan's delivery, so on its
// acceptance task and every task it waits on. An item the set lacks is
// read as an unknown one, never done.
func DependencyCycles(items []Item) []string {
	set := itemSet{}
	for _, it := range items {
		set[it.ID] = it
	}
	var out []string
	for _, it := range items {
		if it.Kind == "task" && len(it.Depends) > 0 && waitsOn(set, it, it.Depends) {
			out = append(out, it.ID)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return Number(a) - Number(b) })
	return out
}

// wait is one item an item waits on, and the plan of what waits on it.
type wait struct {
	id, consumer string
}

// waitsOn reports whether target, a plan or a task, would wait on itself
// once it waits on start. It walks what each item needs before it can be
// done: a plan, what it waits on and all its tasks; a task, its
// dependencies and what its plan waits on, since a waiting plan's tasks do
// not run; and, for a task of a plan in plan delivery reached from outside
// that plan, the plan itself, whose delivery the consumer waits for. An
// item that satisfies its consumer blocks nothing. Reaching target is a
// cycle, and so is reaching a plan target's task or a task target's plan.
func waitsOn(g depGraph, target Item, start []string) bool {
	consumer := target.Plan
	if target.Kind == "plan" {
		consumer = target.ID
	}
	seen := map[wait]bool{}
	var stack []wait
	push := func(by string, ids ...string) {
		for _, id := range ids {
			stack = append(stack, wait{id, by})
		}
	}
	push(consumer, start...)
	for len(stack) > 0 {
		w := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		node := g.item(w.id)
		local := node.Kind != "task" || node.Plan == w.consumer
		key := wait{w.id, map[bool]string{true: "local"}[local]}
		if seen[key] {
			continue
		}
		seen[key] = true
		switch {
		case w.id == target.ID:
			return true
		case satisfied(g, w.consumer, node):
			continue
		case target.Kind == "plan" && node.Plan == target.ID || target.Kind == "task" && w.id == target.Plan:
			return true
		case node.Kind == "plan":
			push(node.ID, node.After...)
			for _, task := range g.ItemsOfPlan(node.ID) {
				push(node.ID, task.ID)
			}
			continue
		}
		if node.State != "done" {
			push(node.Plan, node.Depends...)
			push(node.Plan, g.item(node.Plan).After...)
		}
		if !local && EffectiveDelivery(g.item(node.Plan)) == DeliveryPlan {
			push("", node.Plan)
		}
	}
	return false
}

// overlay is a transaction's depGraph with some items replaced, as a write
// would store them.
type overlay struct {
	tx  *Tx
	set itemSet
}

func (o overlay) item(id string) Item {
	if it, ok := o.set[id]; ok {
		return it
	}
	return o.tx.item(id)
}

func (o overlay) ItemsOfPlan(plan string) []Item {
	out := o.tx.ItemsOfPlan(plan)
	for i, it := range out {
		if replaced, ok := o.set[it.ID]; ok {
			out[i] = replaced
		}
	}
	return out
}

// validateGraph checks a created or edited card's dependencies and tier:
// only a task has dependencies, each a task in its repository, with no
// cycle, through a waiting plan included, and none new that can never be
// done (deadEnd; kept are the card's dependencies before the edit).
func validateGraph(tx *Tx, item Item, kept []string) error {
	if item.Kind != "task" && len(item.Depends) > 0 {
		return problem(400, "only tasks have dependencies")
	}
	if id := deadEnd(tx, item.Depends, kept); id != "" {
		return problem(400, "%s can never be done: its plan was cancelled", id)
	}
	seen := map[string]bool{}
	stack := slices.Clone(item.Depends)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == item.ID {
			return problem(400, "dependency cycle")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		dep, ok := tx.Item(id)
		if !ok || dep.Kind != "task" || dep.Repo != item.Repo {
			return problem(400, "dependency must be a task in this repository")
		}
		stack = append(stack, dep.Depends...)
	}
	// A dependency on a task whose plan waits, in turn, on this task's plan
	// would never start.
	if len(item.Depends) > 0 && waitsOn(tx, item, item.Depends) {
		return problem(400, "dependency cycle through a plan that waits")
	}
	if item.Tier != "" && !slices.Contains([]string{"deep", "standard", "light"}, item.Tier) {
		return problem(400, "invalid tier")
	}
	return nil
}
