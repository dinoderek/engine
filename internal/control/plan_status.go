package control

import (
	"fmt"
	"slices"
	"time"
)

// PlanStatus is a plan's state as people read it. Only prepare, approved,
// planned, done and cancelled, which people read as dropped, are stored. An approved or planned plan is blocked while
// the operator is needed: asked (an unresolved question on the plan), or a
// task at a hard stop or failed. Otherwise it is waiting while it waits on
// other plans or tasks to start (its After). A planned plan is executing once
// any task has left todo, other than by a drop.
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
	if plan.State == "planned" && slices.ContainsFunc(tasks, func(t Item) bool { return t.State != "todo" && t.State != StateCancelled }) {
		return "executing"
	}
	return plan.State
}

// readOnly reports whether item carries a field that reads, or a drop or
// delete, fill in and no other write may set.
func readOnly(item Item) bool {
	return item.ReplayCommits != nil || item.PlanMove != nil || item.PreviousBases != nil || item.Managed || item.AfterNames != nil || item.Name != "" || item.DisplayName != "" || item.DisplayTask != "" || item.Status != "" || item.Question != nil || !item.Created.IsZero() || !item.Updated.IsZero() ||
		item.Dropped != nil || item.Deleted != nil || item.Progress != nil || item.Landed != "" || item.DeliveryWait != ""
}

// withStatus returns a read response's copy of item, with a plan's status
// open question, creation and last update filled in, and a task's status
// while its dispatch is refused (DispatchStatus). None is ever stored.
func withStatus(tx *Tx, item Item) Item {
	return withStatuses(tx, []Item{item})[0]
}

// withStatuses is withStatus of each of items, reading every plan's tasks and
// open question, and the dispatching attempts, once for all of them.
func withStatuses(tx *Tx, items []Item) []Item {
	var plans []string
	anyTask := false
	for _, it := range items {
		if it.Kind == "plan" {
			plans = append(plans, it.ID)
		}
		anyTask = anyTask || it.Kind == "task"
	}
	if anyTask {
		items = taskStatuses(tx, items)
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

// taskStatuses is items with each task's status set while its current
// attempt's dispatch is refused.
func taskStatuses(tx *Tx, items []Item) []Item {
	dispatching := map[string]Attempt{}
	for _, at := range tx.DispatchingAttempts() {
		dispatching[at.ID] = at
	}
	out := slices.Clone(items)
	for i, it := range out {
		if at, ok := dispatching[it.Attempt]; ok && it.Kind == "task" && at.Item == it.ID {
			out[i].Status = DispatchStatus(at)
		}
	}
	return out
}

// DispatchStatus describes a dispatch's replay wait or the host's latest
// refusal. A dispatch without either needs no derived status.
func DispatchStatus(at Attempt) string {
	if at.State == "dispatching" && at.ReplayWait != "" {
		return "dispatching (waiting: " + at.ReplayWait + ")"
	}
	if at.State != "dispatching" || at.Refusals == 0 {
		return ""
	}
	times := "times"
	if at.Refusals == 1 {
		times = "time"
	}
	return fmt.Sprintf("dispatching (refused %d %s since %s: %s)", at.Refusals, times, at.RefusedSince.UTC().Format(time.RFC3339), at.Refusal)
}

// RefusedDispatch reports whether at is a dispatching attempt whose latest
// launch its host refused, with none in flight since and no earlier one
// unresolved: the operator's stop or move of it is recorded as its Ending.
func RefusedDispatch(at Attempt) bool {
	return at.State == "dispatching" && at.Refusals > 0 && !at.Launching && !at.Unresolved
}
