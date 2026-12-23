package control

import (
	"fmt"
	"slices"
	"strings"
)

// DeliveryTasks excludes work already delivered separately. The final
// task is delivered with the plan and has no individual integration record.
func DeliveryTasks(plan Item, tasks []Item) []Item {
	return slices.DeleteFunc(slices.Clone(tasks), func(t Item) bool {
		return t.State == "done" && t.Integrated == nil && (plan.Delivered == nil || plan.Delivered.Task != t.ID)
	})
}

func planAcceptance(tx *Tx, plan Item) (string, error) {
	return AcceptanceTask(DeliveryTasks(plan, tx.ItemsOfPlan(plan.ID)))
}

// AcceptanceTask returns the acceptance task of a plan's tasks: its sole
// terminal task, one no other task of the plan depends on, which every other
// task blocks, directly or through others. Dependencies on tasks outside
// tasks are ignored. The error says why there is none.
func AcceptanceTask(tasks []Item) (string, error) {
	if len(tasks) == 0 {
		return "", fmt.Errorf("the plan has no tasks")
	}
	in := map[string]bool{}
	for _, t := range tasks {
		in[t.ID] = true
	}
	edges := map[string][]string{}
	depended := map[string]bool{}
	for _, t := range tasks {
		for _, d := range t.Depends {
			if in[d] {
				edges[t.ID] = append(edges[t.ID], d)
				depended[d] = true
			}
		}
	}
	var sinks []string
	for _, t := range tasks {
		if !depended[t.ID] {
			sinks = append(sinks, t.ID)
		}
	}
	slices.SortFunc(sinks, func(a, b string) int { return Number(a) - Number(b) })
	switch len(sinks) {
	case 0:
		return "", fmt.Errorf("no task is terminal: the dependencies form a cycle")
	case 1:
	default:
		return "", fmt.Errorf("%d tasks are terminal (%s): one acceptance task must depend, directly or not, on every other", len(sinks), strings.Join(sinks, ", "))
	}
	up := map[string]bool{}
	stack := slices.Clone(edges[sinks[0]])
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !up[id] {
			up[id] = true
			stack = append(stack, edges[id]...)
		}
	}
	for _, t := range tasks {
		if t.ID != sinks[0] && !up[t.ID] {
			return "", fmt.Errorf("%s is the only terminal task, but %s does not block it", sinks[0], t.ID)
		}
	}
	return sinks[0], nil
}

// joinAcceptance keeps one acceptance task in a planned plan when item, a
// task just created, is a second terminal one: the operator's addition
// becomes a dependency of the acceptance task, whose session is told. It is
// refused while that task's launch is in flight. Any addition is refused
// while that task delivers the plan, which would leave the new one behind.
func (s Service) joinAcceptance(tx *Tx, a Actor, item Item) ([]Update, error) {
	plan := Root(tx, item)
	if plan.State != "planned" || EffectiveDelivery(plan) != DeliveryPlan {
		return nil, nil
	}
	before := slices.DeleteFunc(tx.ItemsOfPlan(plan.ID), func(t Item) bool { return t.ID == item.ID })
	id, err := AcceptanceTask(DeliveryTasks(plan, before))
	acceptance := tx.item(id)
	if err == nil && inDelivery(tx, acceptance) {
		return nil, problem(409, "%s, the acceptance task, has a merge or integration request or the finalisation turn: "+
			"stop it with engine task stop %s, add the task, then resume it", id, id)
	}
	refused := acceptanceGuard(tx, plan)
	if refused == nil || err != nil || a.Role != "operator" {
		return nil, refused
	}
	if err := launchPinned(tx, acceptance, "the task"); err != nil {
		return nil, err
	}
	kept := acceptance.Depends
	acceptance.Depends = append(slices.Clone(kept), item.ID)
	acceptance.Version++
	tx.PutItem(acceptance)
	if err := validateGraph(tx, acceptance, kept); err != nil {
		return nil, err
	}
	if err := acceptanceGuard(tx, plan); err != nil {
		return nil, err
	}
	u := tx.AppendUpdate(a, Request{ID: id}, "edited", fmt.Sprintf("Now depends on %s, added to the plan. With nothing left to do before it is integrated, "+
		"push your work and run engine task wait %s --after %s --version %d.", item.ID, id, item.ID, acceptance.Version), s.now())
	return []Update{u}, nil
}

// inDelivery reports whether item has a request in its repository's queue,
// or holds or waits for its finalisation turn.
func inDelivery(tx *Tx, item Item) bool {
	if _, queued := tx.QueueEntry(item.ID); queued {
		return true
	}
	f := tx.turnOf(tx.item(item.Repo), item.ID)
	return f.Holder != nil && f.Holder.Task == item.ID ||
		slices.ContainsFunc(f.Waiting, func(t FinalTurn) bool { return t.Task == item.ID })
}
