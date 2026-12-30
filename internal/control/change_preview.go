package control

import (
	"fmt"
	"slices"
	"strings"
)

// OpChangePreview reads what a drop or a delete of one item, named by the
// request's State, would do, before it is made. It is refused as that change
// would be. A session previews a drop of its repository's work, whether or not
// it may make it, and no delete.
const OpChangePreview = "change-preview"

// OpDeleted is the one read that lists deleted plans and tasks.
const OpDeleted = "deleted"

// previewChange says, a sentence each, when the change would apply, what it
// stops, which pull requests close and what is left waiting. The change
// itself says what it did (Change.Notes).
func (s Service) previewChange(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); r.State == "delete" && err != nil {
		return Response{}, err
	}
	if r.State != "drop" && r.State != "delete" {
		return Response{}, problem(400, "a preview is of a drop or a delete, not %q", r.State)
	}
	if !readable(tx, a, r.ID) {
		return Response{}, problem(403, "item is outside this execution's read scope")
	}
	c := s.changing(tx, a)
	items, err := c.targets(r)
	if err != nil {
		return Response{}, err
	}
	item := items[0]
	refuse := c.droppable
	if r.State == "delete" {
		refuse = func(item Item) error { return deletable(tx, item) }
	}
	if err := refuse(item); err != nil {
		return Response{}, err
	}
	var out []string
	if item.State != StateCancelled {
		out = c.dropEffects(item)
	}
	waits := append(waitEffects(tx, item), c.planEffects(item, r.State == "delete")...)
	if len(waits) == 0 {
		waits = []string{"Nothing else waits on it."}
	}
	return Response{Effects: append(out, waits...)}, nil
}

// dropEffects are what a drop of item, which is open, does to its sessions
// and pull requests, a plan's with its open tasks'.
func (c *changing) dropEffects(item Item) (out []string) {
	going, plan := []Item{item}, Root(c.tx, item)
	var with []string
	if item.Kind == "plan" {
		for _, t := range c.tx.ItemsOfPlan(item.ID) {
			if !Closed(t.State) {
				with = append(with, t.ID)
			}
			going = append(going, t)
		}
	}
	if len(with) > 0 && !item.OneShot {
		out = append(out, "Its open tasks go with it: "+strings.Join(with, ", ")+".")
	}
	var stops, prs []string
	waits := false
	for _, i := range going {
		if i.State == StateCancelled {
			continue
		}
		if on := c.inFlight(i); on != "" && i.State != "done" {
			out = append(out, fmt.Sprintf("%s is only dropped once %s ends, and not if its work lands first.", i.ID, on))
			waits = waits || i.ID != item.ID
		}
		if at, ok := c.tx.Attempt(i.Attempt); ok && at.State != "ended" && at.Ending != EndStopped {
			stops = append(stops, fmt.Sprintf("Stops the session of %s on %s.", i.ID, at.Host))
		}
		if i.State != "done" && i.PR != "" {
			prs = append(prs, c.prEffect(plan, i))
		}
	}
	if waits && !item.OneShot {
		out = append(out, item.ID+" itself is only dropped once that ends.")
	}
	if len(stops) == 0 {
		stops = []string{"No session is running."}
	}
	if len(prs) == 0 {
		prs = []string{"No pull request closes."}
	}
	return append(append(out, stops...), prs...)
}

// prEffect is what a drop of task does to its pull request.
func (c *changing) prEffect(plan, task Item) string {
	if EffectiveDelivery(plan) == DeliveryPlan && !c.broughtPR(task) {
		return fmt.Sprintf("Leaves the plan's pull request %s open.", task.PR)
	}
	return fmt.Sprintf("Closes the pull request %s; its branch stays on GitHub.", task.PR)
}

// broughtPR reports whether task's pull request came with it when it was moved
// to its plan. In plan delivery any other is the plan's, which no drop closes.
func (c *changing) broughtPR(task Item) bool {
	moved, ok := c.tx.LatestUpdate(task.ID, planMoved)
	return ok && strings.Contains(moved.Body, keptPR(task.PR))
}

// waitEffects names the work that waits on item, or on one of the open tasks
// that go with it, and stays waiting.
func waitEffects(tx *Tx, item Item) []string {
	going := []Item{item}
	if item.Kind == "plan" {
		going = append(going, slices.DeleteFunc(tx.ItemsOfPlan(item.ID), func(t Item) bool { return t.State == "done" })...)
	}
	var out []string
	for _, i := range going {
		for _, w := range waitersOn(tx, i) {
			text := fmt.Sprintf("%s waits on it, and stays waiting.", w.ID)
			if i.ID != item.ID {
				text = fmt.Sprintf("%s waits on %s, and stays waiting.", w.ID, i.ID)
			}
			if w.Plan != item.ID && !slices.Contains(out, text) {
				out = append(out, text)
			}
		}
	}
	return out
}

// planEffects are what a drop of item, a task, or its delete, leaves its plan
// with, as the change's own reply says it (incomplete): a new final task, or
// what the plan then lacks. A change that has to wait leaves nothing yet.
func (c *changing) planEffects(item Item, deleted bool) (out []string) {
	if item.Kind != "task" || c.inFlight(item) != "" {
		return nil
	}
	plan := c.tx.item(item.Plan)
	var left []Item
	for _, t := range c.tx.ItemsOfPlan(plan.ID) {
		if t.ID == item.ID {
			if deleted {
				continue
			}
			t.State = StateCancelled
		}
		left = append(left, t)
	}
	if plan.State == "planned" && plan.Delivered == nil && EffectiveDelivery(plan) == DeliveryPlan {
		if now, err := finalTask(plan, left); err == nil && now != finalOf(c.tx, plan) {
			out = append(out, now+" becomes the final task of "+plan.ID+".")
		}
	}
	if gap := planGap(plan, left); gap != "" {
		out = append(out, plan.ID+" "+gap+".")
	}
	return out
}

// listDeleted lists the deleted plans and tasks, without their cards: a task
// deleted with its plan comes with that plan, as a one-shot's task does
// beside its plan, and any other by itself.
func (s Service) listDeleted(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	var out Response
	for _, item := range tx.deletedItems() {
		if item.OneShot {
			if tasks := tx.TasksOf(item); len(tasks) == 1 {
				item.DisplayTask = tasks[0].ID
				out.Items = append(out.Items, tasks[0])
			}
		}
		if item.Deleted.Plan == "" {
			out.Items = append(out.Items, item)
		}
	}
	out.Items = withoutCards(withStatuses(tx, out.Items))
	return out, nil
}

// deletedItems are the deleted plans and tasks, by ID, and no initiative.
func (t *Tx) deletedItems() []Item {
	return fetchAll[Item](t, "SELECT data FROM items INDEXED BY items_deleted WHERE "+deleted+" AND "+work+byNumber)
}
