package control

import (
	"fmt"
	"strings"
	"time"
)

// Drop is the record of a dropped item, or, while Pending, of a drop that a
// merge or launch in flight holds back.
type Drop struct {
	// State is the item's state before the drop, which a reopened plan
	// returns to.
	State string `json:"state,omitempty"`
	By    string `json:"by"`
	// Director is the item whose session asked for it (DirectedBy).
	Director string `json:"director,omitempty"`
	// Asked is set when the operator had just spoken to that session: only
	// they, or that session, reopen the item.
	Asked bool      `json:"asked,omitempty"`
	Why   string    `json:"why,omitempty"`
	At    time.Time `json:"at"`
	// Plan is the plan a task was dropped with: reopening that plan brings
	// the task back, and no task dropped by itself.
	Plan string `json:"plan,omitempty"`
	// Pending is set until the drop applies (ApplyDrops), and Delete when a
	// delete asked for it, and follows it.
	Pending bool `json:"pending,omitempty"`
	Delete  bool `json:"delete,omitempty"`
	// Cleanup is how far a dropped task's cleanup is (RecordDropCleanup).
	Cleanup *DropCleanup `json:"cleanup,omitempty"`
}

// because is text with the drop's reason, when it has one.
func (d Drop) because(text string) string { return because(text, d.Why) }

// drop stops and drops the plans and tasks r names. A plan takes its open
// tasks with it. Sessions stop as engine task stop stops them (halt), so the
// coordinator pushes each branch before it closes the window, then cleans up
// (RecordDropCleanup). An item with a
// merge or launch in flight is dropped once that ends (ApplyDrops). Work
// waiting on a dropped item stays waiting.
func (s Service) drop(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	c := s.changing(tx, a)
	d := Drop{By: a.Name, Director: tx.director(a.Name), Asked: s.asked(tx, a), Why: why, At: c.now}
	if err := c.each(r, c.droppable, func(item Item) { c.drop(item, d) }); err != nil {
		return Response{}, err
	}
	c.waiters()
	c.incomplete()
	c.tellChanged(why, "engine reopen")
	return c.response(r), nil
}

// cancelOne is the drop of one item by the older operations: cancel, which
// takes a plan, and task-cancel, which takes a task.
func (s Service) cancelOne(tx *Tx, a Actor, r Request, kind string) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	if item, ok := tx.Item(r.ID); ok && item.Kind != kind {
		return Response{}, problem(400, "%s is a %s, not a %s: engine drop takes either", item.ID, item.Kind, kind)
	}
	return s.drop(tx, a, r)
}

// droppable refuses to drop an item no longer open, or already on its way, and
// a one-shot whose work merged before its plan could finish.
func (c *changing) droppable(item Item) error {
	switch {
	case item.Deleted != nil:
		return problem(409, "%s is deleted", item.ID)
	case Closed(item.State):
		return problem(409, "%s is already %s", item.ID, StateWord(item.State))
	case item.Dropped != nil:
		return problem(409, "%s is already to be dropped, once its merge or launch ends", item.ID)
	case item.OneShot && c.completes(item):
		return problem(409, "%s's work is done: engine run %s finishes it", item.ID, item.ID)
	}
	return nil
}

func (c *changing) drop(item Item, d Drop) {
	if item.Kind == "plan" {
		c.dropPlan(item, d)
		return
	}
	c.dropTask(item, d)
}

// dropPlan drops plan's planner session and every open task, then plan
// itself. While one of them has a merge or launch in flight, plan stays
// coordinated to see it end, and starts nothing.
func (c *changing) dropPlan(plan Item, d Drop) {
	waits := c.inFlight(plan)
	d.Plan = plan.ID
	var with []string
	for _, t := range c.tx.ItemsOfPlan(plan.ID) {
		if Closed(t.State) {
			continue
		}
		own := d
		if t.Dropped != nil {
			own = *t.Dropped // a drop or delete of its own, still waiting
		}
		if on := c.dropTask(t, own); on != "" {
			waits = t.ID + "'s " + strings.TrimPrefix(on, "its ")
			continue
		}
		with = append(with, t.ID)
	}
	d.Plan = ""
	plan = c.tx.item(plan.ID)                        // a task that left a queue may have changed it
	if plan.SessionStop != nil && d.Director == "" { // what a session stopped, the operator now ends
		plan.SessionStop = nil
		c.tx.PutItem(plan)
	}
	if waits != "" {
		c.await(plan, d, waits)
		return
	}
	notes := c.halt(&plan, d, "plan")
	if len(with) > 0 {
		notes = append(notes, "Dropped with it: "+strings.Join(with, ", ")+".")
	}
	notes = append(notes, c.endFinished(plan, d)...)
	if plan.Coordinating {
		plan.StoppedAt = c.now
		c.tx.dropCauses(plan.ID)
	}
	if d.Director != "" && plan.SessionStop == nil && approved(c.tx, plan) && !operatorHalted(c.tx, plan) {
		plan.SessionStop = &SessionStop{By: d.By, At: c.now, After: plan.After, SessionAfter: plan.SessionAfter, Asked: d.Asked}
	}
	plan.Coordinating, plan.After, plan.SessionAfter = false, nil, nil
	c.close(plan, d, notes, d.because("dropped"))
}

// endFinished ends the sessions still open of plan's done tasks, which only a
// coordinated plan's pass closes after their cleanup, and says so. The tasks
// stay done.
func (c *changing) endFinished(plan Item, d Drop) (notes []string) {
	for _, t := range c.tx.ItemsOfPlan(plan.ID) {
		at, _ := c.tx.Attempt(t.Attempt)
		if t.State != "done" || at.State != "running" {
			continue
		}
		at.State, at.Ended, at.Reason = "ended", c.now, EndStopped
		c.tx.PutAttempt(at)
		c.tx.AppendUpdate(c.a, Request{ID: t.ID}, "execution-ended", d.because(EndStopped+": "+d.DirectedBy()+" dropped its plan"), c.now)
		notes = append(notes, fmt.Sprintf("Closed the session of %s, which is done, on %s: check there for anything it had yet to clean up.", t.ID, at.Host))
	}
	return notes
}

// dropTask drops task, or, while its merge or launch is in flight, records
// the drop and returns what it waits for.
func (c *changing) dropTask(task Item, d Drop) (waits string) {
	if waits = c.inFlight(task); waits != "" {
		c.await(task, d, waits)
		return waits
	}
	text := "dropped"
	if d.Plan != "" {
		text = "dropped with its plan " + d.Plan
	}
	c.close(task, d, c.halt(&task, d, "task"), d.because(text))
	return ""
}

// close stores item, stopped, as dropped, and deletes it when a delete asked
// for the drop.
func (c *changing) close(item Item, d Drop, notes []string, text string) {
	d.State, d.Pending = item.State, false
	item.State, item.Dropped, item.AfterNotice, item.AfterSince = StateCancelled, &d, "", time.Time{}
	c.put(item, "dropped", text)
	c.set(item.ID, "dropped", notes...)
	c.s.planEnded(c.tx, c.tx.item(item.ID))
	if d.Delete && d.Plan == "" {
		c.finishDelete(c.tx.item(item.ID), d)
	}
}

// DirectedBy is who asked for the drop, as its reasons say it, also once a pass
// applies it: the operator, too, where no record says.
func (d *Drop) DirectedBy() string {
	if d == nil {
		return directorText("")
	}
	return directorText(d.Director)
}

// halt ends item's session, takes it out of its queues and turn and
// withdraws its questions, and says what it did. item is as stored, with the
// state and hold it had.
func (c *changing) halt(item *Item, d Drop, kind string) (notes []string) {
	who := d.DirectedBy() + " dropped the " + kind
	state, held, heldBy := item.State, item.Held, item.HeldBy
	entry, queued := c.tx.QueueEntry(item.ID)
	turn := item.Kind == "task" && inTurn(c.tx, *item)
	var withdrawn []Update
	if at, ok := c.tx.Attempt(item.Attempt); ok && at.State != "ended" && at.Ending != EndStopped {
		out := c.s.halt(c.tx, c.a, *item, at, cause{who: who, why: d.Why, director: d.Director, dropped: true})
		*item, withdrawn = *out.Item, out.Updates[1:]
		next := "the worktree is kept"
		if kind == "task" {
			next = "once its branch is pushed, its PR is closed and its worktree removed"
		}
		notes = append(notes, fmt.Sprintf("Stopped its session on %s: %s.", at.Host, next))
	} else {
		withdraw(c.tx, c.a, *item, who, c.now)
		leaveFinal(c.tx, c.a, *item, who, c.now)
		withdrawn = c.s.withdrawQuestions(c.tx, *item, who)
	}
	item.State, item.Held, item.HeldBy = state, held, heldBy
	if queued {
		request := "merge"
		if entry.Plan != "" {
			request = "integration"
		}
		notes = append(notes, "Withdrew its "+request+" request.")
	}
	if check := c.unknownOutcome(*item, entry); check != "" {
		notes = append(notes, check)
		c.tellCheck(*item, check, d)
	}
	if turn {
		notes = append(notes, "Gave up its finalisation turn.")
	}
	for _, u := range withdrawn {
		notes = append(notes, fmt.Sprintf("Withdrew question %d.", u.ReplyTo))
	}
	return notes
}

// unknownOutcome asks the operator to check the last host call for item, whose
// queue entry was entry, when how it ended is not known, or is "". No other
// call is made to find out: it could land what was dropped.
func (c *changing) unknownOutcome(item Item, entry QueueEntry) string {
	if entry.Task != "" && entry.Plan == "" && entry.unanswered() {
		return fmt.Sprintf("The outcome of the last merge call for %s is not known, so check whether it merged.", entry.PR)
	}
	if in := Root(c.tx, item).Integration; in != nil && in.Call != nil && in.Call.Task == item.ID {
		return fmt.Sprintf("The outcome of its last integration call is not known, so check whether %s holds %s.", in.Branch, in.Call.Head)
	}
	return ""
}

// tellCheck tells the operator check of item, which a pass drops: a command's
// reply says it.
func (c *changing) tellCheck(item Item, check string, d Drop) {
	if c.a.Role == "operator" {
		return
	}
	on, verb := item.ID, "dropped"
	if d.Delete {
		on, verb = above(c.tx, item, d.Plan != ""), "deleted"
	}
	c.tx.AppendMessage(c.a, Request{ID: on, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
		fmt.Sprintf("%s is %s, but its work may have landed.", item.ID, verb), check, ""), c.now)
}
