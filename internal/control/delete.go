package control

import (
	"fmt"
	"strings"
	"time"
)

// Deletion marks an item deleted: no list shows it, and a read by its ID
// says so. Its records stay, and restore brings it back.
type Deletion struct {
	By  string    `json:"by"`
	Why string    `json:"why,omitempty"`
	At  time.Time `json:"at"`
	// Plan is the plan a task was deleted with: restoring that plan restores
	// the task, and none deleted by itself.
	Plan string `json:"plan,omitempty"`
	// Dropped is set when the delete dropped the item, which was open: its
	// restore reopens it.
	Dropped bool `json:"dropped,omitempty"`
}

// deleted selects the deleted items' rows. It never parses a row that is
// not JSON, as waiting does not.
const deleted = "CASE WHEN json_valid(data) THEN json_extract(data, '$.deleted') END IS NOT NULL"

// live is the condition that the item whose ID is in column is not deleted.
// Every query that lists items, or records of items, carries it; a read of
// one item by its ID does not. column names its table where items has a column
// of that name too.
func live(column string) string {
	return "NOT EXISTS (SELECT 1 FROM items d INDEXED BY items_deleted WHERE d.id=" + column + " AND " + deleted + ")"
}

// liveUpdate is live for a row of updates: neither the item it is about nor
// the task that asked it is deleted. liveRun is live for one of gate_runs,
// which may name no task.
var (
	liveUpdate = live("item") + " AND " + live("task")
	liveRun    = live("COALESCE(json_extract(gate_runs.data,'$.task'),'')")
)

// NoticeItem is the item a notice about item is written on: a deleted item's
// messages are in no list, so its plan, or its repository once that is deleted
// too, carries it.
func NoticeItem(tx *Tx, item Item) string {
	if item.Deleted == nil {
		return item.ID
	}
	return above(tx, item, false)
}

// above is the plan of item, unless there is none or it goes too, or else
// its repository.
func above(tx *Tx, item Item, planGoes bool) string {
	if plan := tx.item(item.Plan); !planGoes && plan.ID != "" && plan.Deleted == nil {
		return plan.ID
	}
	return item.Repo
}

// deletedWith are the tasks deleted with plan, by ID.
func (t *Tx) deletedWith(plan string) []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE plan=?1 AND "+deleted+
		" AND json_extract(data, '$.deleted.plan')=?1"+byNumber, plan)
}

// TasksOf are the tasks of plan as a read of that plan alone shows them: a
// deleted plan's are those deleted with it.
func (t *Tx) TasksOf(plan Item) []Item {
	if plan.Deleted != nil {
		return t.deletedWith(plan.ID)
	}
	return t.ItemsOfPlan(plan.ID)
}

// remove deletes the plans and tasks r names: each is dropped first when it
// is open, then marked deleted, a plan with all its tasks. Merged work, and a
// plan that holds any, is refused. The operator may delete anything else; a
// planner only a card of its own plan that was never dispatched.
func (s Service) remove(tx *Tx, a Actor, r Request) (Response, error) {
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	c := s.changing(tx, a)
	d := Drop{By: a.Name, Why: why, At: c.now, Delete: true}
	refuse := func(item Item) error {
		if err := ownCard(tx, a, item); err != nil {
			return err
		}
		return deletable(tx, item)
	}
	err = c.each(r, refuse, func(item Item) {
		if item.Kind == KindInitiative {
			c.deleteInitiative(item, Deletion{By: d.By, Why: d.Why, At: d.At})
			return
		}
		if item.State == StateCancelled {
			c.mark(item, Deletion{By: d.By, Why: d.Why, At: d.At})
			return
		}
		c.drop(item, d) // which deletes it once dropped
	})
	if err != nil {
		return Response{}, err
	}
	c.waiters()
	c.incomplete()
	return c.response(r), nil
}

// ownCard refuses a delete by any session but a planner's of a card of its
// own plan that no session ever ran.
func ownCard(tx *Tx, a Actor, item Item) error {
	if a.Role == "operator" {
		return nil
	}
	owner := executionOwner(tx, a)
	if a.Role != "worker" || owner.Kind != "plan" || item.Kind != "task" || item.Plan != owner.ID {
		return problem(403, "only the operator deletes %s: a planner deletes only its own plan's cards", item.ID)
	}
	if item.State != "todo" || len(tx.AttemptsFor(item.ID)) > 0 {
		return problem(403, "only the operator deletes %s: it was dispatched, or is %s", item.ID, StateWord(item.State))
	}
	return nil
}

func deletable(tx *Tx, item Item) error {
	if item.Deleted != nil {
		return problem(409, "%s is already deleted", item.ID)
	}
	switch id := landedWork(tx, item); {
	case id == "":
		return nil
	case id != item.ID:
		return problem(409, "%s holds merged work, %s: drop it instead", item.ID, id)
	case item.State == "done":
		return problem(409, "%s is done: merged work is not deleted", item.ID)
	}
	return problem(409, "%s has a commit on its plan's branch: it can be dropped, not deleted", item.ID)
}

// landedWork is item, or the first of its tasks, that is done or has a commit
// on its plan's branch, or "". An open task has one after a sync, or as the
// final task: the branch's recorded history, which a delivery needs, runs
// through it (missingAncestry).
func landedWork(tx *Tx, item Item) string {
	items := []Item{item}
	if item.Kind == "plan" {
		if u, ok := tx.LatestUpdate(item.ID, "retained-integration"); ok {
			return tx.update(u.ReplyTo).Item
		}
		items = append(items, tx.ItemsOfPlan(item.ID)...)
	}
	for _, i := range items {
		integrated, _ := tx.LatestUpdate(i.ID, KindIntegrated)
		moved, _ := tx.LatestUpdate(i.ID, planMoved)
		if integrated.ID > moved.ID || i.State == "done" {
			return i.ID
		}
	}
	return ""
}

// unhide shows plan's tasks deleted with it again: work of one landed, and no
// deleted plan holds any. They stay dropped.
func (t *Tx) unhide(plan string) {
	for _, task := range t.deletedWith(plan) {
		task.Deleted = nil
		t.PutItem(task)
	}
}

// mark marks item, which is dropped, deleted, and a plan's tasks with it.
func (c *changing) mark(item Item, m Deletion) {
	if item.Kind == "plan" {
		with := m
		with.Plan = item.ID
		for _, t := range c.tx.ItemsOfPlan(item.ID) {
			t.Deleted = &with
			c.put(t, "deleted", because("deleted with its plan "+item.ID, m.Why))
			c.set(t.ID, "deleted")
		}
	}
	item.Deleted = &m
	c.put(item, "deleted", because("deleted", m.Why))
	c.set(item.ID, "deleted")
	if item.Initiative != nil {
		reorder(c.tx, item.Initiative.ID)
	}
}

// finishDelete marks item deleted once the drop d, which its delete asked
// for, applied. An item whose work landed while the drop waited stays dropped,
// and the operator is told.
func (c *changing) finishDelete(item Item, d Drop) {
	id := landedWork(c.tx, item)
	if id == "" {
		c.mark(item, Deletion{By: d.By, Why: d.Why, At: d.At, Dropped: true})
		return
	}
	c.tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
		fmt.Sprintf("%s is dropped, not deleted: work of %s landed first.", item.ID, id), "Work that is merged, or on a plan's branch, is not deleted. A plan's delivery carries what is on its branch.", ""), c.now)
}

// restore brings back the deleted plans and tasks r names, each as it was
// before its delete: one the delete itself dropped is open again, one dropped
// before stays dropped. A plan brings back the tasks deleted with it.
func (s Service) restore(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	c := s.changing(tx, a)
	if err := c.each(r, c.restorable, func(item Item) { c.restore(item, why) }); err != nil {
		return Response{}, err
	}
	c.incomplete()
	return c.response(r), nil
}

func (c *changing) restorable(item Item) error {
	if item.Deleted == nil {
		return problem(409, "%s is not deleted", item.ID)
	}
	if plan := c.tx.item(item.Plan); plan.Deleted != nil {
		return problem(409, "%s's plan %s is deleted too: restore the plan", item.ID, plan.ID)
	}
	return nil
}

func (c *changing) restore(item Item, why string) {
	if item.Kind == KindInitiative {
		c.restoreInitiative(item, why)
		return
	}
	was := *item.Deleted
	var with []string
	if item.Kind == "plan" {
		for _, t := range c.tx.deletedWith(item.ID) {
			c.unmark(t, because("restored with its plan "+item.ID, why))
			c.set(t.ID, "restored")
			with = append(with, t.ID)
		}
	}
	c.unmark(item, because("restored", why))
	if len(with) > 0 {
		c.set(item.ID, "restored", "Restored with it: "+strings.Join(with, ", ")+".")
	}
	item = c.tx.item(item.ID)
	if !was.Dropped {
		c.set(item.ID, "restored", "It was dropped before it was deleted, and stays dropped.")
		return
	}
	if err := c.hosted(item); err != nil {
		if c.tx.item(item.Plan).Dropped != nil {
			// Its plan's reopening brings it back too.
			d := *item.Dropped
			d.Plan = item.Plan
			item.Dropped = &d
			c.tx.PutItem(item)
		}
		c.set(item.ID, "restored", "It stays dropped: "+err.Error()+".")
		return
	}
	c.reopen(item, why)
	c.set(item.ID, "restored")
}

func (c *changing) unmark(item Item, text string) {
	item.Deleted = nil
	c.put(item, "restored", text)
	if item.Kind == "task" {
		c.s.carded(c.tx, c.a, item.Plan)
	}
	if item.Initiative != nil {
		place(c.tx, c.tx.item(item.ID))
	}
}
