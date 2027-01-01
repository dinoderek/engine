package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// HeldByInitiative is Item.HeldBy for a stop by a session that directs the
// task, such as that of its initiative, and not by the task's own.
const HeldByInitiative = "initiative"

// HeldByAsked is Item.HeldBy for such a stop when the operator had just spoken
// to the session (asked): they, or that session (Attempt.Director), resume it.
const HeldByAsked = "asked"

// asked reports whether the operator lately spoke to the session a, which may
// then be doing what they said.
func (s Service) asked(tx *Tx, a Actor) bool {
	return a.Role == "worker" && operatorSpokeOf(tx, executionOwner(tx, a), tx.attempt(a.Attempt), s.now())
}

// tells allows a message on any initiative, plan, task or assignment of the
// repository.
func tells(tx *Tx, own Item, r Request) error {
	item := tx.subject(r.ID)
	if item.ID != "" && item.Kind != "repo" && item.Repo == own.Repo && item.Deleted == nil {
		return nil
	}
	return problem(403, "the session of %s writes on an initiative, a plan, a task or an assignment of its repository", own.ID)
}

// begun reports whether plan was approved, so that a change of it takes
// effect with no further approval.
func begun(plan Item) bool { return plan.State != "prepare" || plan.ApprovedVersion != 0 }

// wellFormed checks what of now, the title and text old gets in a begun plan,
// differs: nobody reads it before it takes effect.
func wellFormed(tx *Tx, old, now Item) error {
	if now.Title != old.Title {
		if err := shortLine("a title", now.Title, addedTitle); err != nil {
			return err
		}
	}
	if old.Kind != "task" || now.Body == old.Body {
		return nil
	}
	if len(now.Body) > MaxRepairBody || strings.ContainsRune(now.Body, 0) {
		return problem(400, "a card is at most %d bytes of text", MaxRepairBody)
	}
	return soleOwner(tx, Item{ID: old.ID, Plan: old.Plan, Body: now.Body})
}

// keepsOverrides refuses another text for what the operator approved when the
// old or the new one has an Overrides section, which only they agree: a comment
// or a fence anywhere in it can change what that section says.
func keepsOverrides(old Item, r Request) error {
	if r.Set != nil && !slices.Contains(r.Set, "body") || r.Item.Body == old.Body {
		return nil
	}
	if line := cmp.Or(overridesLine(old.Body), overridesLine(r.Item.Body)); line != "" {
		return problem(403, "only the operator changes, adds or removes overrides, or a text that has them, as %q opens", line)
	}
	return nil
}

// pendingMove is the attempt of task whose move, by the operator or a session
// that directs it, no session has started from yet, or none.
func pendingMove(tx *Tx, task Item) Attempt {
	for _, at := range slices.Backward(tx.AttemptsFor(task.ID)) {
		switch {
		case at.Moved() || at.Ending == EndMoved:
			if at.Recovery != "" || at.SelfMoved() {
				return Attempt{}
			}
			return at
		case at.Window != "":
			return Attempt{}
		}
	}
	return Attempt{}
}

// director is the task, plan, initiative or assignment whose session the actor
// named name is, or "" for the operator and the coordinator.
func (t *Tx) director(name string) string { return t.attempt(name).sessionKey() }

// directorText names who directs work, as updates say it: the session of the
// item id, or, for none, the operator.
func directorText(id string) string {
	if id == "" {
		return "the operator"
	}
	return "the session of " + id
}

// DirectedBy is who stopped, dropped or moved the task of attempt at, but its
// own session or recovery.
func (at Attempt) DirectedBy() string { return directorText(at.Director) }

// sessionName is the display name of the task, plan or initiative whose session
// a is, or of the plan it prepares, or the ID of its assignment, which has none.
func sessionName(tx *Tx, a Actor) string {
	key := tx.attempt(a.Attempt).sessionKey()
	if assignmentRef.MatchString(key) {
		return key
	}
	item := tx.item(key)
	return WorkName(tx.item(item.Repo), item)
}

// tellDirected tells the operator, on the plan's thread, what a session did to
// a begun plan or a task of one. It tells nothing when anyone else did it, or
// before the approval, which covers it. did's lead goes on from the session's
// name.
func (s Service) tellDirected(tx *Tx, a Actor, plan Item, did Parts) {
	if a.Role != "worker" || !begun(plan) {
		return
	}
	tx.AppendMessage(coordinatorActor, Request{ID: plan.ID, Recipient: "operator"}, "say",
		NoticeOf(NoticeSession, fmt.Sprintf("The session of %s %s.", sessionName(tx, a), did.Lead), did.Detail, did.Next), s.now())
}

// tellEdited tells the operator which fields of old, a plan or a card of plan,
// a session's edit changed. The plan's own planner writes its cards untold, but
// for their priority and one at work.
func (s Service) tellEdited(tx *Tx, a Actor, plan, old, now Item) {
	var fields []string
	for _, f := range []struct {
		name    string
		changed bool
	}{{"title", old.Title != now.Title}, {"text", old.Body != now.Body}, {"dependencies", !slices.Equal(old.Depends, now.Depends)},
		{"needs", !slices.Equal(old.Requires, now.Requires)}, {"tier", old.Tier != now.Tier}, {"priority", old.Priority != now.Priority}, {"delivery", old.Delivery != now.Delivery}} {
		if f.changed {
			fields = append(fields, f.name)
		}
	}
	writes := now.Kind == "task" && old.Priority == now.Priority && plansItself(tx, a, plan) && !active(tx, now)
	if len(fields) == 0 || writes {
		return
	}
	what := "edited " + now.ID
	if now.ID != plan.ID {
		what += " of " + plan.ID
	}
	s.tellDirected(tx, a, plan, Parts{Lead: what, Detail: "Changed: " + strings.Join(fields, ", ") + ". It takes effect without another approval.", Next: "engine " + now.Kind + " show " + now.ID})
}

// tellChanged tells the operator of each approved plan, and each card of a
// begun one, that c, a session's drop or reopening, changed by itself: a card
// that goes with its plan is told of with it. next undoes the change.
func (c *changing) tellChanged(why, next string) {
	for _, id := range c.order {
		item := c.tx.item(id)
		plan, on := Root(c.tx, item), id
		switch {
		case item.Kind == "plan" && item.ApprovedVersion == 0, item.Kind == "task" && c.changed(plan.ID):
			continue
		case item.Kind == "task":
			on += " of " + plan.ID
		}
		did, detail := c.state[id]+" ", ""
		if did == "dropping " {
			did = "is dropping "
		}
		if why != "" {
			detail = "Why: " + why
		}
		c.s.tellDirected(c.tx, c.a, plan, Parts{Lead: did + on, Detail: detail, Next: next + " " + id})
	}
}
