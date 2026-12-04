package control

import "slices"

// PlanStatus is a plan's state as people read it. Only prepare, approved,
// planned and done are stored. An approved or planned plan is blocked while
// the operator is needed: asked (an unresolved question on the plan), or a
// task at a hard stop or failed. Otherwise it is waiting while it waits on
// other plans or tasks to start (its After). A planned plan is executing once
// any task has left todo.
func PlanStatus(plan Item, tasks []Item, asked bool) string {
	if plan.State != "approved" && plan.State != "planned" {
		return plan.State
	}
	if asked || slices.ContainsFunc(tasks, func(t Item) bool { return t.State == "needs-human" || t.State == "failed" }) {
		return "blocked"
	}
	if len(plan.After) > 0 {
		return "waiting"
	}
	if plan.State == "planned" && slices.ContainsFunc(tasks, func(t Item) bool { return t.State != "todo" }) {
		return "executing"
	}
	return plan.State
}

// readOnly reports whether item carries a field that reads fill in and no
// write may set.
func readOnly(item Item) bool {
	return item.Status != "" || item.Question != nil || !item.Created.IsZero() || !item.Updated.IsZero()
}

// withStatus returns a read response's copy of item, with a plan's status
// open question, creation and last update filled in. None is ever stored.
func withStatus(tx *Tx, item Item) Item {
	return withStatuses(tx, []Item{item})[0]
}

// withStatuses is withStatus of each of items, reading every plan's tasks and
// open question once for all of them.
func withStatuses(tx *Tx, items []Item) []Item {
	var plans []string
	for _, it := range items {
		if it.Kind == "plan" {
			plans = append(plans, it.ID)
		}
	}
	if len(plans) == 0 {
		return items
	}
	tasks, questions, activity := tx.TaskStatesOfPlans(plans), tx.OwnQuestions(plans), tx.PlanActivity(plans)
	ids := make([]int, 0, len(questions)+2*len(activity))
	for _, q := range questions {
		ids = append(ids, q)
	}
	for _, span := range activity {
		ids = append(ids, span[0], span[1])
	}
	asked := tx.UpdatesByID(ids)
	out := make([]Item, len(items))
	for i, it := range items {
		out[i] = it
		if it.Kind != "plan" {
			continue
		}
		id := questions[it.ID]
		out[i].Status = PlanStatus(it, tasks[it.ID], id > 0)
		if id > 0 {
			out[i].Question = updateRef(asked[id])
		}
		if span, ok := activity[it.ID]; ok {
			out[i].Created, out[i].Updated = asked[span[0]].At, asked[span[1]].At
		}
	}
	return out
}
