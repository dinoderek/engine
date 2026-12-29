package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// HeldByInitiative is Item.HeldBy for a stop by the session of the task's
// initiative, which resumes it, as the operator does.
const HeldByInitiative = "initiative"

// tells allows a message on the initiative, and on any plan or task of its
// repository.
func tells(tx *Tx, own Item, r Request) error {
	item, _ := tx.Item(r.ID)
	if item.ID == own.ID || (item.Kind == "plan" || item.Kind == "task") && item.Repo == own.Repo && item.Deleted == nil {
		return nil
	}
	return problem(403, "the session of %s tells %s, or a plan or task of its repository", own.ID, own.ID)
}

// ofWork refuses a read of plans and tasks that names the initiative.
func ofWork(_ *Tx, own Item, r Request) error {
	if r.ID == own.ID {
		return problem(400, "%s is an initiative: %s takes none", own.ID, r.Op)
	}
	return nil
}

// begun reports whether plan was approved, so that a change of it takes
// effect with no further approval.
func begun(plan Item) bool { return plan.State != "prepare" || plan.ApprovedVersion != 0 }

// changeable is the plan of id, an open plan or idea of the initiative own or
// a card of one, approved or not.
func changeable(tx *Tx, own Item, id string) (Item, error) {
	plan, err := planOf(tx, own, id)
	if err != nil {
		return Item{}, err
	}
	if Closed(plan.State) || plan.Dropped != nil {
		return Item{}, problem(403, "%s is %s: the session of an initiative changes only an open plan", plan.ID, stands(plan))
	}
	return plan, nil
}

// addsCard allows a card in an open plan of the initiative own. The operator
// approved a begun one without it, so it grants no override, and asks no
// question that another card asks.
func addsCard(tx *Tx, own Item, card Item) error {
	plan, err := changeable(tx, own, card.Plan)
	if err != nil || !begun(plan) {
		return err
	}
	if line := overridesLine(card.Body); line != "" {
		return problem(403, "only the operator agrees an override: add the card without the section %q opens", line)
	}
	return wellFormed(tx, Item{Kind: "task", Plan: card.Plan}, card)
}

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

// tasksOwn allows a stop, a resume or a move of a task of a plan of the
// initiative own. It must say why it stops or moves one, a hold of the
// operator's stays theirs to lift, and so do a harness and a move off a host
// that cannot be read.
func tasksOwn(tx *Tx, own Item, r Request) error {
	if _, err := planOf(tx, own, r.ID); err != nil {
		return err
	}
	task := tx.item(r.ID)
	switch {
	case task.Kind != "task":
		return problem(403, "%s is no task", r.ID)
	case r.Op == "task-resume" && task.Held && task.HeldBy == "":
		return problem(403, "the operator stopped %s, or had its session stop it: only they resume it", task.ID)
	case r.Move != nil && (r.Move.Harness != "" || r.Move.Confirm):
		return problem(403, "the session of %s moves a task with --host and --why only: --harness and --yes require the operator", own.ID)
	case r.Op != "task-resume" && strings.TrimSpace(r.Body) == "":
		return problem(400, "say why with --why: the operator is told")
	case r.Op == "task-stop":
		if at := pendingMove(tx, task); at.ID != "" && (at.Director == "" || at.MoveHarness != "") {
			return problem(409, "the operator moved %s, and it has not started there yet: a stop would lose where they sent it", task.ID)
		}
	}
	return nil
}

// pendingMove is the attempt of task whose move, by the operator or the
// session of its initiative, no session has started from yet, or none.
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

// director is the initiative whose session the actor named name is, or "".
func (t *Tx) director(name string) string {
	if item := t.item(t.attempt(name).Item); item.Kind == KindInitiative {
		return item.ID
	}
	return ""
}

// directorText names who directs work, as updates say it: the session of an
// initiative, or, for none, the operator.
func directorText(initiative string) string {
	if initiative == "" {
		return "the operator"
	}
	return "the session of " + initiative
}

// DirectedBy is who stopped, dropped or moved the task of attempt at, but its
// own session or recovery.
func (at Attempt) DirectedBy() string { return directorText(at.Director) }

// sessionName is the display name of the initiative whose session a is, or of
// the plan it prepares.
func sessionName(tx *Tx, a Actor) string {
	item := tx.item(tx.attempt(a.Attempt).sessionKey())
	return WorkName(tx.item(item.Repo), item)
}

// tellDirected tells the operator, on the plan's thread, what the session of
// its initiative did to a begun plan or a task of one. It tells nothing when
// anyone else did it, or before the approval, which covers it. did's lead goes
// on from the session's name.
func (s Service) tellDirected(tx *Tx, a Actor, plan Item, did Parts) {
	if initiativeSession(tx, a).ID == "" || !begun(plan) {
		return
	}
	tx.AppendMessage(coordinatorActor, Request{ID: plan.ID, Recipient: "operator"}, "say",
		NoticeOf(NoticeSession, fmt.Sprintf("The session of %s %s.", sessionName(tx, a), did.Lead), did.Detail, did.Next), s.now())
}

// tellEdited tells the operator which fields of old, a plan or a card of plan,
// an edit by the session of its initiative changed.
func (s Service) tellEdited(tx *Tx, a Actor, plan, old, now Item) {
	var fields []string
	for _, f := range []struct {
		name    string
		changed bool
	}{{"title", old.Title != now.Title}, {"text", old.Body != now.Body}, {"dependencies", !slices.Equal(old.Depends, now.Depends)},
		{"needs", !slices.Equal(old.Requires, now.Requires)}, {"tier", old.Tier != now.Tier}} {
		if f.changed {
			fields = append(fields, f.name)
		}
	}
	if len(fields) == 0 {
		return
	}
	what := "edited " + now.ID
	if now.ID != plan.ID {
		what += " of " + plan.ID
	}
	s.tellDirected(tx, a, plan, Parts{Lead: what, Detail: "Changed: " + strings.Join(fields, ", ") + ". It takes effect without another approval.", Next: "engine " + now.Kind + " show " + now.ID})
}

// tellDropped tells the operator of each card of a begun plan that c, a drop
// by the session of its initiative, took. A plan it dropped was never approved.
func (c *changing) tellDropped(why string) {
	for _, id := range c.order {
		item := c.tx.item(id)
		plan := c.tx.item(item.Plan)
		if item.Kind != "task" || plan.Dropped != nil {
			continue
		}
		did := "dropped "
		if c.state[id] == "dropping" {
			did = "is dropping "
		}
		c.s.tellDirected(c.tx, c.a, plan, Parts{Lead: did + id + " of " + item.Plan, Detail: "Why: " + why, Next: "engine reopen " + id})
	}
}
