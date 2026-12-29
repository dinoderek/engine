package control

import (
	"fmt"
	"slices"
	"strings"
)

// DeliveryTasks excludes dropped tasks, and work already delivered
// separately. The final task is delivered with the plan and has no individual
// integration record.
//
// A task finished without a change has nothing to deliver either, but what it
// waited for has: a task that waited for it waits for that in its place.
func DeliveryTasks(plan Item, tasks []Item) []Item {
	passed := map[string][]string{}
	for _, t := range tasks {
		if t.State == "done" && t.NoChange != nil {
			passed[t.ID] = t.Depends
		}
	}
	out := slices.DeleteFunc(slices.Clone(tasks), func(t Item) bool {
		return t.State == StateCancelled || t.State == "done" && t.Integrated == nil && (plan.Delivered == nil || plan.Delivered.Task != t.ID)
	})
	if len(passed) > 0 {
		for i := range out {
			out[i].Depends = through(passed, out[i].Depends)
		}
	}
	return out
}

// through is depends with each task in passed replaced by what that one
// depended on.
func through(passed map[string][]string, depends []string) []string {
	var out []string
	seen := map[string]bool{}
	stack := slices.Clone(depends)
	slices.Reverse(stack)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		if up, ok := passed[id]; ok {
			stack = append(stack, up...)
		} else {
			out = append(out, id)
		}
	}
	return out
}

func planAcceptance(tx *Tx, plan Item) (string, error) {
	return finalTask(plan, tx.ItemsOfPlan(plan.ID))
}

// landingAcceptance is planAcceptance as an integration that lands reads it:
// while plan is dropped, or about to be, the tasks that went with it still
// count, as the one landing was requested beside them.
func landingAcceptance(tx *Tx, plan Item) string {
	tasks := tx.ItemsOfPlan(plan.ID)
	for i, t := range tasks {
		if plan.Dropped != nil && t.State == StateCancelled && t.Dropped != nil && t.Dropped.Plan == plan.ID {
			tasks[i].State = t.Dropped.State
		}
	}
	id, _ := finalTask(plan, tasks)
	return id
}

// finalTask is the acceptance task among a plan's tasks. A plan not yet
// delivered whose only candidate is integrated has none: a drop took the task
// that would deliver it.
func finalTask(plan Item, tasks []Item) (string, error) {
	id, err := AcceptanceTask(DeliveryTasks(plan, tasks))
	if err == nil && plan.Delivered == nil && slices.ContainsFunc(tasks, func(t Item) bool { return t.ID == id && t.State == "done" }) {
		return "", fmt.Errorf("every task left is integrated, and none delivers them")
	}
	return id, err
}

// tasksDone reports whether nothing of tasks is left to do and something was
// done: dropped tasks do not count.
func tasksDone(tasks []Item) bool {
	return !slices.ContainsFunc(tasks, func(t Item) bool { return !Closed(t.State) }) &&
		slices.ContainsFunc(tasks, func(t Item) bool { return t.State == "done" })
}

// counted is how many of tasks a plan's totals count: all but the dropped.
func counted(tasks []Item) int {
	return len(slices.DeleteFunc(slices.Clone(tasks), func(t Item) bool { return t.State == StateCancelled }))
}

// planGap says what an open plan with these tasks lacks to finish, which the
// operator's drops and edits may leave, or "". Everything else of the plan
// goes on meanwhile.
func planGap(plan Item, tasks []Item) string {
	switch {
	case plan.State != "approved" && plan.State != "planned":
		return ""
	case len(tasks) > 0 && !slices.ContainsFunc(tasks, func(t Item) bool { return t.State != StateCancelled }):
		return "has every task dropped: add a task, reopen one or drop the plan"
	case plan.State == "approved" || plan.Delivered != nil || EndsUnchanged(plan, tasks):
		return ""
	case len(tasks) == 0:
		return "has no task left: add one, restore one or drop the plan"
	case EffectiveDelivery(plan) != DeliveryPlan:
		return ""
	}
	if _, err := finalTask(plan, tasks); err != nil {
		return "has no single final task, so its delivery waits: " + err.Error()
	}
	return ""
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

// joinAcceptance links an addition by the operator, the session of the plan's
// initiative or a running task of the plan to the final task and
// withdraws any delivery that would leave the addition behind.
func (s Service) joinAcceptance(tx *Tx, a Actor, item Item) ([]Update, error) {
	plan := Root(tx, item)
	if plan.State != "planned" || EffectiveDelivery(plan) != DeliveryPlan {
		return nil, nil
	}
	before := slices.DeleteFunc(tx.ItemsOfPlan(plan.ID), func(t Item) bool { return t.ID == item.ID })
	if merging := s.mergingFinal(tx, plan, before); merging != "" {
		return nil, problem(409, "%s is merging the plan", merging)
	}
	id, _ := finalTask(plan, before)
	if own, ok := planTask(tx, a, plan.ID); ok && (standingDelivery(tx, own) || own.ID == id && inDelivery(tx, own)) {
		return nil, problem(409, "%s is delivering the plan: let its integration finish, or leave its finalisation turn with engine task final-release %s, then add the task", own.ID, own.ID)
	}
	joined, err := s.joinFinal(tx, a, item, id)
	if err != nil {
		return nil, err
	}
	// A dependency edit can change or remove the final task without ending
	// a standing turn. Such a turn must not deliver over this addition.
	for _, old := range before {
		if old.ID == id || !standingDelivery(tx, old) {
			continue
		}
		link := !waitsOn(tx, old, []string{item.ID})
		if link {
			kept := old.Depends
			old.Depends = append(slices.Clone(kept), item.ID)
			tx.PutItem(old)
			if err := validateGraph(tx, old, kept); err != nil {
				return nil, err
			}
		}
		joined = append(joined, s.pauseDelivery(tx, a, old, item, link)...)
	}
	return joined, nil
}

func standingDelivery(tx *Tx, task Item) bool {
	e, ok := tx.QueueEntry(task.ID)
	return ok && e.Plan == "" || inTurn(tx, task)
}

func (s Service) joinFinal(tx *Tx, a Actor, item Item, id string) ([]Update, error) {
	plan := Root(tx, item)
	refused := requireAcceptance(tx, plan)
	if _, own := planTask(tx, a, plan.ID); directs(tx, a) != nil && !own && refused != nil {
		return nil, refused
	}
	if id == "" {
		return nil, nil
	}
	acceptance := tx.item(id)
	delivering := inDelivery(tx, acceptance)
	if refused == nil && !delivering {
		return nil, nil
	}
	if err := launchPinned(tx, acceptance, "the task"); err != nil {
		return nil, err
	}
	if refused != nil {
		kept := acceptance.Depends
		acceptance.Depends = append(slices.Clone(kept), item.ID)
		tx.PutItem(acceptance)
		if err := validateGraph(tx, acceptance, kept); err != nil {
			return nil, err
		}
		if err := requireAcceptance(tx, plan); err != nil {
			return nil, err
		}
	}
	if delivering {
		return s.pauseDelivery(tx, a, acceptance, item, refused != nil), nil
	}
	acceptance.Version++
	tx.PutItem(acceptance)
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
	return inTurn(tx, item)
}

// inTurn reports whether item holds or waits for its finalisation turn.
func inTurn(tx *Tx, item Item) bool {
	f := tx.turnOf(tx.item(item.Repo), item.ID)
	return f.Holder != nil && f.Holder.Task == item.ID ||
		slices.ContainsFunc(f.Waiting, func(t FinalTurn) bool { return t.Task == item.ID })
}

// pauseDelivery ends a queued session even if it is waiting for a turn.
// An explicit dependency on the old final task makes the addition the new
// final task instead. In that case the old one resumes as ordinary work.
func (s Service) pauseDelivery(tx *Tx, a Actor, final, added Item, link bool) []Update {
	why := "Delivery withdrawn. Recheck the final task after adding " + added.ID + "."
	if link {
		why = "Delivery withdrawn. Waiting for " + added.ID + " to integrate before resuming."
	}
	at := tx.attempt(final.Attempt)
	if at.ID != "" && at.State != "ended" {
		at.State, at.Ended, at.Reason = "ended", s.now(), EndWaiting
		s.park(tx, a, final, at, why)
	} else {
		withdraw(tx, a, final, why, s.now())
		leaveFinal(tx, a, final, why, s.now())
		final.State = "todo"
		final.Version++
		tx.PutItem(final)
	}
	u := tx.AppendUpdate(a, Request{ID: final.ID}, "execution-ended", why, s.now())
	return []Update{u}
}
