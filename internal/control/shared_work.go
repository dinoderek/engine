package control

import (
	"reflect"
	"slices"
)

// sharedWork are the operations of accessWork that every session has alike, on
// any plan, task, initiative or assignment of its repository (sharedScope). A
// message is checked by itself, as it alone takes a recipient.
var sharedWork = []string{"create", "edit", "priority", "conversion-preview", "delivery", OpFinding, OpFindingClose,
	"run", "stop", "task-stop", "task-resume", "task-move", "task-wait", "drop", "reopen", "cancel", "task-cancel",
	OpFilePut, OpFileRemove, OpFileRestore, OpFileSupersede, OpFileUnsupersede, OpMeasureAdd, OpMeasureTarget, OpPageEdit, OpRules,
	OpAssignmentSpawn, OpAssignmentStop, OpAssignmentRetry}

// manages refuses anyone but the operator and a session, whose request
// sharedScope let through.
func manages(a Actor) error {
	if a.Role == "worker" {
		return nil
	}
	return operator(a)
}

// sharedScope refuses a session's request r, one of sharedWork, that names
// anything outside its repository, the repository itself, whose settings all
// its work shares, or what is deleted, or that writes to someone.
func sharedScope(tx *Tx, a Actor, r Request) error {
	if r.Recipient != "" || r.ReplyTo != 0 || r.RequiresReply || r.Parts != (Parts{}) {
		return problem(403, "a session writes to no one with %s: only a message takes a recipient", r.Op)
	}
	reads := reachOf(tx, a)
	for _, id := range append(namedItems(tx, a, r), r.Item.Repo) {
		if id != "" && !reads.item(tx.subject(id)) {
			return problem(403, "%s is outside this execution's scope", id)
		}
	}
	item := tx.item(r.ID)
	switch {
	case item.Kind == "repo":
		return problem(403, "only the operator changes a repository, its defaults and its gates")
	case item.Deleted != nil || Root(tx, item).Deleted != nil:
		return problem(409, "%s is deleted: only the operator restores it", item.ID)
	}
	return nil
}

// openWork refuses a session's change of item, a plan or a task, once its plan
// has ended or is about to be dropped.
func openWork(tx *Tx, a Actor, item Item) error {
	plan := Root(tx, item)
	if a.Role == "worker" && (Closed(plan.State) || plan.Dropped != nil) {
		return problem(409, "%s is %s: a session changes only the work of an open plan", plan.ID, stands(plan))
	}
	return nil
}

// plansItself reports whether a is the dispatched planner of plan, whose cards
// are the ones the operator's approval waits for.
func plansItself(tx *Tx, a Actor, plan Item) bool {
	return a.Role == "worker" && plan.Kind == "plan" && tx.attempt(a.Attempt).Item == plan.ID
}

// sessionCreates holds a session's new plan or task to what a card says, its
// place, priority, tier, needs, dependencies and delivery. The operator approved
// a begun plan without the card, so it grants no override, and asks no question
// that another card asks. A task that adds to its own plan has the rules of
// adder, and a planner writes its plan's cards.
func sessionCreates(tx *Tx, a Actor, i Item) error {
	if a.Role != "worker" {
		return nil
	}
	if card := (Item{Kind: i.Kind, Repo: i.Repo, Plan: i.Plan, Word: i.Word, Title: i.Title, Body: i.Body, Depends: i.Depends, Requires: i.Requires,
		Tier: i.Tier, Priority: i.Priority, Delivery: i.Delivery, Initiative: i.Initiative}); !reflect.DeepEqual(i, card) {
		return problem(403, "a session sets only what a card says, its place, priority, tier, needs, dependencies and delivery: a pin and an API key are the operator's")
	}
	plan := tx.item(i.Plan)
	if _, own := planTask(tx, a, i.Plan); i.Kind != "task" || own || !begun(plan) || plansItself(tx, a, plan) {
		return nil
	}
	if line := overridesLine(i.Body); line != "" {
		return problem(403, "only the operator agrees an override: add the card without the section %q opens", line)
	}
	return wellFormed(tx, Item{Kind: "task", Plan: i.Plan}, i)
}

// sessionEdits holds a session's edit of old to what a session may change: not
// the host of an initiative's session or a card's API key, nor an override of
// what the operator approved. A plan that ended
// takes its result and its lesson, and nothing else.
func sessionEdits(tx *Tx, a Actor, r Request, old Item) error {
	switch {
	case a.Role != "worker":
		return nil
	case old.Kind == KindInitiative:
		if slices.Contains(r.Set, fieldHost) || r.Item.Host != "" {
			return problem(403, "only the operator chooses the host of an initiative's session")
		}
		return nil
	case recordsOutcome(r):
		return nil // link refuses it on a plan that has not ended
	}
	if err := openWork(tx, a, old); err != nil {
		return err
	}
	// An edit that names no fields replaces them all, the key too.
	now := editedFields(r, old)
	if slices.Contains(r.Set, "api_key_name") || now.APIKeyName != old.APIKeyName {
		return problem(403, "only the operator chooses a card's API key")
	}
	if changesInitiative(tx, r, old) {
		if err := sessionRelinks(tx, a, r, old); err != nil {
			return err
		}
	}
	plan := Root(tx, old)
	if !begun(plan) {
		return nil
	}
	plans := old.Kind == "task" && plansItself(tx, a, plan)
	if !plans || !tx.wroteAlone(plan, old) {
		if err := keepsOverrides(old, r); err != nil {
			return err
		}
	}
	if plans {
		return nil
	}
	return wellFormed(tx, old, now)
}

// wroteAlone reports whether only planners of plan wrote its card: what another
// wrote there may be an override the operator agreed.
func (t *Tx) wroteAlone(plan, card Item) bool {
	_, other := fetch[Update](t, "SELECT data FROM updates WHERE item=? AND kind IN ('created','edited') AND author NOT IN (SELECT id FROM attempts WHERE item=?) LIMIT 1", card.ID, plan.ID)
	return !other
}

// changesInitiative reports whether edit r names another initiative for old
// than the one it is in, or none.
func changesInitiative(tx *Tx, r Request, old Item) bool {
	var is, want string
	if link := linkOf(tx, old); link != nil {
		is = link.ID
	}
	if r.Item.Initiative != nil {
		want = r.Item.Initiative.ID
	}
	return want != is && (want != "" || slices.Contains(r.Set, fieldInitiative))
}
