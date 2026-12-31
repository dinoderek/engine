package control

import (
	"fmt"
	"strings"
)

// reopen brings back the dropped plans and tasks r names. A plan returns to
// the state and approval it had, with the tasks dropped with it and no other,
// and starts nothing until it is run. A task returns to todo, and its next
// session resumes its branch. A drop still waiting to apply is called off.
func (s Service) reopen(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	c := s.changing(tx, a)
	if err := c.each(r, c.reopenable, func(item Item) { c.reopen(item, why) }); err != nil {
		return Response{}, err
	}
	c.incomplete()
	c.tellChanged(why, "engine drop")
	return c.response(r), nil
}

// reopenable refuses to reopen an item that is not dropped, or whose plan
// could not run it.
func (c *changing) reopenable(item Item) error {
	switch {
	case item.Deleted != nil:
		return problem(409, "%s is deleted: bring it back with engine restore %s", item.ID, item.ID)
	case item.State != StateCancelled && (item.Dropped == nil || item.State == "done"):
		return problem(409, "%s is %s, not dropped", item.ID, item.State)
	}
	return c.hosted(item)
}

// hosted refuses an open task its plan could not run: the plan is dropped or
// done, its final task is delivering it, which would leave the task behind, or
// a wait recorded while the task was deleted, and so in no plan's list, closes
// a cycle with it. It refuses a plan of a closed initiative (workable).
func (c *changing) hosted(item Item) error {
	if item.Kind != "task" {
		return workable(c.tx, item)
	}
	plan := c.tx.item(item.Plan)
	if err := workable(c.tx, plan); err != nil {
		return err
	}
	switch {
	case plan.State == StateCancelled || plan.Dropped != nil:
		return problem(409, "%s's plan %s is dropped: reopen the plan", item.ID, plan.ID)
	case plan.State == "done":
		return problem(409, "%s's plan %s is done: add the work to another plan", item.ID, plan.ID)
	}
	if err := validateGraph(c.tx, item, item.Depends); err != nil {
		return problem(409, "%s cannot be open: %s", item.ID, err)
	}
	if EffectiveDelivery(plan) != DeliveryPlan {
		return nil
	}
	final, err := planAcceptance(c.tx, plan)
	if err == nil && final != item.ID && inDelivery(c.tx, c.tx.item(final)) {
		return problem(409, "%s, the final task, is delivering %s: stop it with engine task stop %s, bring %s back, then resume it", final, plan.ID, final, item.ID)
	}
	return nil
}

func (c *changing) reopen(item Item, why string) {
	if item.Kind == "task" {
		c.reopenTask(item, why)
		return
	}
	known := item.Dropped != nil
	var with, notes []string
	if item.State == StateCancelled {
		item.State, item.Dropped = stateBefore(c.tx, item), nil
		item.Initiative = item.Initiative.reopened()
		c.put(item, "reopened", because("reopened: "+item.State, why))
		if link := item.Initiative; link != nil {
			c.s.planBack(c.tx, link.ID, item.ID)
		}
	} else {
		c.callOff(item, why)
	}
	for _, t := range c.tx.ItemsOfPlan(item.ID) {
		// A record from before drops were recorded names no plan: its
		// plan's drop was the only way to it.
		if d := t.Dropped; d != nil && d.Plan == item.ID || !known && d == nil && t.State == StateCancelled {
			// The plan is open, and these were open beside any call still out, so
			// only a cycle keeps one dropped.
			if err := validateGraph(c.tx, t, t.Depends); err != nil && t.State == StateCancelled {
				notes = append(notes, fmt.Sprintf("%s stays dropped: it cannot be open: %s.", t.ID, err))
				continue
			}
			c.reopenTask(t, why)
			with = append(with, t.ID)
		}
	}
	item = c.tx.item(item.ID) // a card that came back makes an idea a plan
	if len(with) > 0 {
		notes = append(notes, "Reopened with it: "+strings.Join(with, ", ")+".")
	}
	switch {
	case isIdea(c.tx, item):
		notes = append(notes, "It is an idea again.")
	case item.State == "prepare":
		notes = append(notes, "It awaits approval.")
	case !item.Coordinating:
		notes = append(notes, fmt.Sprintf("It starts when you run it: engine run %s.", item.ID))
	}
	if gap := planGap(item, c.tx.ItemsOfPlan(item.ID)); gap != "" {
		notes = append(notes, item.ID+" "+gap+".")
	}
	c.set(item.ID, "reopened", notes...)
}

func (c *changing) reopenTask(task Item, why string) {
	var notes []string
	if task.State != StateCancelled {
		notes = append(notes, "Its drop is called off.")
		c.callOff(task, why)
	} else {
		task.State, task.Dropped = "todo", nil
		c.put(task, "reopened", because("reopened: todo", why))
		c.s.carded(c.tx, c.a, task.Plan)
	}
	if task.Held {
		notes = append(notes, fmt.Sprintf("It was held before the drop, and still is: engine task resume %s.", task.ID))
	}
	for _, id := range task.Depends {
		if c.tx.item(id).State == StateCancelled {
			notes = append(notes, fmt.Sprintf("It waits on %s, which is dropped.", id))
		}
	}
	c.set(task.ID, "reopened", notes...)
}

// callOff ends item's drop before it applied. Like recording the drop, it
// bumps no version, as a launch may be in flight.
func (c *changing) callOff(item Item, why string) {
	item.Dropped = nil
	c.tx.PutItem(item)
	c.tx.AppendUpdate(c.a, Request{ID: item.ID}, "reopened", because("its drop was called off", why), c.now)
}

// stateBefore is the state dropped item had before its drop: what the drop
// recorded, or, for one dropped before drops were recorded, what the newest
// update from before it shows.
func stateBefore(tx *Tx, item Item) string {
	if item.Dropped != nil && item.Dropped.State != "" {
		return item.Dropped.State
	}
	for u := range tx.UpdatesAboutNewestFirst(item.ID) {
		if u.Item == item.ID && u.Snapshot != nil && u.Snapshot.State != StateCancelled {
			return u.Snapshot.State
		}
	}
	return "prepare"
}
