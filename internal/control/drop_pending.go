package control

import (
	"context"
	"fmt"
	"slices"
)

// dropSchema indexes the items whose drop waits to apply, the deleted ones,
// and the dropped tasks not yet cleaned up: few, whatever the number of items.
const dropSchema = "CREATE INDEX IF NOT EXISTS items_dropping ON items(id) WHERE " + dropping + ";\n" +
	"CREATE INDEX IF NOT EXISTS items_deleted ON items(id) WHERE " + deleted + ";\n" +
	"CREATE INDEX IF NOT EXISTS items_uncleaned ON items(id) WHERE " + uncleaned + ";\n"

const dropping = "CASE WHEN json_valid(data) THEN json_extract(data, '$.dropped.pending') END IS NOT NULL"

// droppingItems are the items whose drop waits to apply, by ID.
func (t *Tx) droppingItems() []Item {
	return fetchAll[Item](t, "SELECT data FROM items INDEXED BY items_dropping WHERE "+dropping+byNumber)
}

// inFlight is what holds item's drop back, or "": its launch, whose window
// may still open, or its merge or integration, whose outcome is not known.
// No host call runs while a pass applies drops. A merge still at its check
// then holds nothing back: its last call got no answer, and only another call,
// which could merge, would tell (unknownOutcome). An integration's outcome is
// found by a read, which only a coordinated plan makes, and which cannot tell
// once the branch is missing or was moved.
func (c *changing) inFlight(item Item) string {
	if at, _ := c.tx.Attempt(item.Attempt); at.State == "dispatching" && !RefusedDispatch(at) {
		return "its launch " + at.ID
	}
	applying := c.a.Role == "coordinator"
	if e, ok := c.tx.QueueEntry(item.ID); ok && e.Phase == QueueCheck && !applying {
		return "its merge"
	}
	plan := Root(c.tx, item)
	if in := plan.Integration; in != nil && in.Call != nil && in.Call.Task == item.ID && in.Usable() && (plan.Coordinating || !applying) {
		return "its integration"
	}
	return ""
}

// DroppedLaunches are the launches of unknown outcome that hold a drop back
// while their plan's coordination is stopped, so that no pass replays them.
func (t *Tx) DroppedLaunches() (out []Attempt) {
	for _, item := range t.pendingChanges() {
		at, _ := t.Attempt(item.Attempt)
		if at.State == "dispatching" && !RefusedDispatch(at) && !Root(t, item).Coordinating {
			out = append(out, at)
		}
	}
	return out
}

// EndDroppedLaunch ends attempt id, one of DroppedLaunches, as never launched,
// after a read of its host showed nothing of it, which evidence says.
func (s Service) EndDroppedLaunch(id, evidence string) error {
	return s.write(func(tx *Tx) error {
		if i := slices.IndexFunc(tx.DroppedLaunches(), func(at Attempt) bool { return at.ID == id }); i >= 0 {
			s.endUnlaunched(tx, coordinatorActor, tx.attempt(id), evidence)
		}
		return nil
	})
}

// await records d on item until waits ends. It bumps no version: a launch
// in flight is answered against the one it began with.
func (c *changing) await(item Item, d Drop, waits string) {
	verb, state := "dropped", "dropping"
	if d.Delete {
		verb, state = "deleted", "deleting"
	}
	note := fmt.Sprintf("It will be %s when %s ends.", verb, waits)
	if at, _ := c.tx.Attempt(item.Attempt); at.State == "dispatching" {
		note += fmt.Sprintf(" If that launch's outcome stays unresolved, end it with engine attempt reconcile %s <evidence>.", at.ID)
	}
	c.set(item.ID, state, note)
	if item.Dropped != nil && *item.Dropped == pendingOf(d) {
		return
	}
	first := item.Dropped == nil
	d = pendingOf(d)
	item.Dropped = &d
	c.tx.PutItem(item)
	if first {
		c.tx.AppendUpdate(c.a, Request{ID: item.ID}, "dropping", d.because(fmt.Sprintf("to be %s when %s ends", verb, waits)), c.now)
	}
}

func pendingOf(d Drop) Drop {
	d.State, d.Pending = "", true
	return d
}

// ApplyDrops applies each recorded drop whose merge or launch has ended. One
// whose merge landed is void: the task is done, or the plan delivered, and
// the operator is told, once. The coordinator runs it as each pass begins. It
// returns the items it dropped or deleted.
func (s Service) ApplyDrops() (applied []string, err error) {
	var waiting []Item
	var logs []func()
	err = s.Store.Read(context.Background(), func(tx *Tx) error { waiting = tx.pendingChanges(); return nil })
	if err != nil || len(waiting) == 0 {
		return nil, err
	}
	err = s.write(func(tx *Tx) error {
		c := s.changing(tx, coordinatorActor)
		items := tx.pendingChanges()
		// Tasks first: a plan's drop then finds which still hold it back.
		slices.SortStableFunc(items, func(x, y Item) int { return rankOf(y) - rankOf(x) })
		for _, item := range items {
			if current := tx.item(item.ID); current.PlanMove != nil {
				logs = append(logs, c.applyMove(current))
			}
			c.remember(item)
			c.apply(tx.item(item.ID))
		}
		c.incomplete()
		for _, id := range c.order {
			if state := c.state[id]; state == "dropped" || state == "deleted" {
				applied = append(applied, id)
			}
		}
		return nil
	})
	if err == nil {
		for _, log := range logs {
			log()
		}
	}
	return applied, err
}

// apply applies item's recorded drop, unless it is void or must still wait.
func (c *changing) apply(item Item) {
	if item.Dropped == nil || !item.Dropped.Pending {
		return // its plan's drop took it, in this same pass
	}
	switch {
	case item.State == "done" || c.completes(item):
		c.void(item, *item.Dropped)
	case c.lapses(item):
	default:
		c.drop(item, *item.Dropped)
	}
}

// lapses calls off a session's drop when item, or, for one that its plan's drop
// takes, any other work of the plan, came to wait on the operator meanwhile
// (resettable), and tells them.
func (c *changing) lapses(item Item) bool {
	d := *item.Dropped
	if d.Plan != "" {
		item = c.tx.item(d.Plan)
	}
	if d.Director == "" || item.Kind == "task" && c.inFlight(item) != "" {
		return false
	}
	check := resettable
	if item.Kind == "plan" {
		check = resettablePlan
	}
	err := check(c.tx, item)
	if err == nil {
		return false
	}
	c.reopen(item, err.Error())
	c.tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
		fmt.Sprintf("%s was not dropped, as %s asked.", item.ID, d.DirectedBy()), err.Error(), ""), c.now)
	return true
}

// completes reports whether item is a plan with nothing left to drop: every
// task is done, as a one-shot's is once its merge lands, and that completes
// it.
func (c *changing) completes(item Item) bool {
	return item.Kind == "plan" && EffectiveDelivery(item) == DeliveryTask && tasksDone(c.tx.ItemsOfPlan(item.ID)) &&
		!slices.ContainsFunc(c.tx.ItemsOfPlan(item.ID), func(t Item) bool { return t.State == StateCancelled })
}

// undropped is item, whose work landed, without a drop or delete that applied
// before that was known. One that still waits stays, for the next pass to void
// and tell the operator (void).
func undropped(item Item) Item {
	if item.Dropped != nil && !item.Dropped.Pending {
		item.Dropped, item.Deleted = nil, nil
	}
	return item
}

// void ends the drop of item, whose merge landed first, and tells the
// operator: once for a plan and the task that delivered or completed it.
func (c *changing) void(item Item, d Drop) {
	item.Dropped = nil
	c.tx.PutItem(item)
	if item.Kind == "plan" && item.State != "done" || d.Plan != "" && c.tx.item(d.Plan).State == "done" {
		return
	}
	verb, how := "dropped", "merged"
	if d.Delete {
		verb = "deleted"
	}
	if item.Integrated != nil {
		how = "was integrated"
	}
	if item.Kind == "plan" {
		how = "was delivered"
	}
	lead := fmt.Sprintf("%s %s before it could be %s, so it is done.", item.ID, how, verb)
	detail := "The work landed while its merge was in flight. To undo it, revert the merged commit."
	c.tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric, lead, detail, ""), c.now)
}
