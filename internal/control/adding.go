package control

import (
	"fmt"
	"slices"
	"strings"
)

// addedTitle is the most characters of an added task's title, which opens the
// operator's notice.
const addedTitle = 200

// planTask is the task whose session a is, when it is one of plan's. Such a
// session adds tasks to its plan, and changes none of the others.
func planTask(tx *Tx, a Actor, plan string) (Item, bool) {
	if a.Role != "worker" || plan == "" {
		return Item{}, false
	}
	own := tx.item(tx.attempt(a.Attempt).Item)
	return own, own.Kind == "task" && own.Plan == plan
}

// waitersField refuses the tasks that wait for an addition on any operation
// but a creation; adder refuses them on all but a running task's.
func waitersField(r Request) error {
	if r.Waiters != nil && r.Op != "create" {
		return problem(400, "only the creation of a task takes waiters")
	}
	return nil
}

// adder is the task whose session adds r's card to its plan, or none for
// anyone else's creation. The plan was approved without the card, so the task
// has to be at work and the card complete, and what only the operator grants
// stays the operator's: a pin, an API key and an override.
func adder(tx *Tx, a Actor, r Request) (Item, error) {
	item := r.Item
	own, ok := planTask(tx, a, item.Plan)
	if !ok || item.Kind != "task" {
		if r.Waiters != nil {
			return Item{}, problem(400, "only a running task says which tasks wait for the one it adds: give the others their depends")
		}
		return Item{}, nil
	}
	at := tx.attempt(a.Attempt)
	switch {
	case at.State == "dispatching":
		return Item{}, problem(409, "%s's session is not recorded as started yet: try again in a minute", own.ID)
	case OwnQuestion(tx, own.ID) > 0:
		return Item{}, problem(409, "%s has an open question: add the task once it is answered", own.ID)
	case own.State != "running" && own.State != "in-review":
		return Item{}, problem(409, "%s is %s: only a running task adds one", own.ID, StateWord(own.State))
	case own.Dropped != nil || own.PlanMove != nil:
		return Item{}, problem(409, "%s is about to be dropped or moved, so it adds nothing", own.ID)
	case item.Harness != "" || r.PinReason != "" || item.APIKeyName != "":
		return Item{}, problem(403, "only the operator pins a harness or selects an API key: add the task without")
	case r.Recipient != "" || r.RequiresReply || r.ReplyTo != 0:
		return Item{}, problem(400, "a new task carries no message: ask or tell on %s", own.ID)
	case len(item.Body) > MaxRepairBody || strings.ContainsRune(item.Body, 0):
		return Item{}, problem(400, "a card is at most %d bytes of text", MaxRepairBody)
	case overridesLine(item.Body) != "":
		return Item{}, problem(403, "only the operator agrees an override: add the card without the section %q opens", overridesLine(item.Body))
	}
	if err := shortLine("a title", item.Title, addedTitle); err != nil {
		return Item{}, err
	}
	if problems := CardProblems(item.Body); len(problems) > 0 {
		return Item{}, problem(400, "the card has %s", strings.Join(problems, " and "))
	}
	return own, soleOwner(tx, item)
}

// soleOwner refuses a card with an open question another card of its plan
// already asks: lint would hold the whole plan for it.
func soleOwner(tx *Tx, item Item) error {
	asks := OpenQuestions(item.Body)
	for _, t := range tx.ItemsOfPlan(item.Plan) {
		if t.State == StateCancelled || t.ID == item.ID {
			continue
		}
		for _, q := range OpenQuestions(t.Body) {
			if slices.Contains(asks, q) {
				return problem(400, "open question %q is also on %s: give it one owner card", q, t.ID)
			}
		}
	}
	return nil
}

// linkAdded checks what added waits for. When own added it, it also makes the
// tasks own named wait for it, or, when it named none, those that wait for own
// itself: what they need may now be in added.
func (s Service) linkAdded(tx *Tx, a Actor, own, added Item, named []string) error {
	if err := validateGraph(tx, added, nil); err != nil || own.ID == "" {
		return err
	}
	waiters, err := waitersFor(tx, own, added, named)
	if err != nil {
		return err
	}
	for _, t := range waiters {
		kept := t.Depends
		t.Depends = append(slices.Clone(kept), added.ID)
		t.Version++
		tx.PutItem(t)
		if err := validateGraph(tx, t, kept); err != nil {
			return problem(400, "%s cannot wait for the task you add: %v", t.ID, err)
		}
		tx.AppendUpdate(a, Request{ID: t.ID}, "edited", fmt.Sprintf("Now depends on %s, which %s added to the plan.", added.ID, own.ID), s.now())
	}
	return nil
}

func waitersFor(tx *Tx, own, added Item, named []string) ([]Item, error) {
	var out []Item
	if named == nil {
		for _, t := range tx.ItemsOfPlan(own.Plan) {
			if t.ID != added.ID && slices.Contains(t.Depends, own.ID) && unstarted(tx, t) && !waitsOn(tx, t, []string{added.ID}) {
				out = append(out, t)
			}
		}
		return out, nil
	}
	for i, id := range named {
		t := tx.item(id)
		switch {
		case slices.Contains(named[:i], id):
			continue
		case id == own.ID:
			return nil, problem(400, "add the task first, then wait for it with engine task wait %s", id)
		case t.Kind != "task" || t.Plan != own.Plan || id == added.ID:
			return nil, problem(400, "%s is no other task of %s", id, own.Plan)
		case !unstarted(tx, t):
			return nil, problem(409, "%s is %s, so it cannot wait for the task you add", id, StateWord(t.State))
		}
		out = append(out, t)
	}
	return out, nil
}

// unstarted reports whether t has no session and is to have one.
func unstarted(tx *Tx, t Item) bool {
	return (t.State == "todo" || t.State == "failed") && !active(tx, t) && t.Dropped == nil && t.PlanMove == nil
}

// tellAdded tells the operator that own, or the session of the plan's
// initiative, added a task to their approved plan, on the plan's thread, which
// its other tasks read too. It returns what the adding session is told:
// nothing, when anyone else added it.
func (s Service) tellAdded(tx *Tx, a Actor, own, added Item) string {
	who := own.ID
	if who == "" {
		if added.Kind != "task" || initiativeSession(tx, a).ID == "" || !begun(tx.item(added.Plan)) {
			return ""
		}
		who = "The session of " + sessionName(tx, a)
	}
	var waiters []string
	for _, t := range tx.ItemsOfPlan(added.Plan) {
		if slices.Contains(t.Depends, added.ID) && !Closed(t.State) {
			waiters = append(waiters, t.ID)
		}
	}
	starts := "It starts without another approval"
	if len(added.Depends) > 0 {
		starts += ", after " + strings.Join(added.Depends, ", ")
	}
	waits := "No task waits for it."
	if len(waiters) > 0 {
		waits = "What waits for it: " + strings.Join(waiters, ", ") + "."
	}
	detail := starts + ". " + waits
	tx.AppendMessage(coordinatorActor, Request{ID: added.Plan, Recipient: "operator"}, "say", NoticeOf(NoticeSession,
		fmt.Sprintf("%s added %s to %s: %s", who, added.ID, added.Plan, added.Title), detail, "engine task show "+added.ID), s.now())
	return detail
}
