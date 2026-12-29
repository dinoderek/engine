package control

import (
	"slices"
	"strings"
)

// EditFields are the plan and task fields an edit's Request.Set may name.
var EditFields = []string{"title", "body", "depends", "requires", "harness", "tier", "api_key_name", "plan", "alone",
	fieldInitiative, fieldIdea, fieldOrder, fieldResult, fieldLesson, fieldHost}

// fieldHost is the field of an initiative that says where its session is kept.
const fieldHost = "host"

func setField(r Request) error {
	if r.Set == nil {
		return nil
	}
	if r.Op != "edit" {
		return problem(400, "only an edit takes set")
	}
	for _, f := range r.Set {
		if !slices.Contains(EditFields, f) {
			return problem(400, "an edit cannot set %q: its fields are %s", f, strings.Join(EditFields, ", "))
		}
	}
	return nil
}

// editVersion checks the version an edit of old names. The operator may leave
// it out, unless the edit replaces the body: two such edits would lose one.
func editVersion(a Actor, r Request, old Item) error {
	if r.Version == 0 && a.Role == "operator" && r.Set != nil && !slices.Contains(r.Set, "body") {
		return nil
	}
	if r.Version != old.Version {
		return problem(409, "version is %d", old.Version)
	}
	return nil
}

// editedFields is the card r asks for: r.Item, with old's value for every
// field r.Set leaves out. Without a Set, r.Item replaces every field.
func editedFields(r Request, old Item) Item {
	item := r.Item
	if r.Set == nil {
		return item
	}
	keep := func(field string) bool { return !slices.Contains(r.Set, field) }
	if keep("title") {
		item.Title = old.Title
	}
	if keep("body") {
		item.Body = old.Body
	}
	if keep("depends") {
		item.Depends = old.Depends
	}
	if keep("requires") {
		item.Requires = old.Requires
	}
	if keep("harness") {
		item.Harness = old.Harness
	}
	if keep("tier") {
		item.Tier = old.Tier
	}
	if keep("api_key_name") {
		item.APIKeyName = old.APIKeyName
	}
	return item
}

// noHost refuses a session's host on an item that keeps none.
func noHost(r Request) error {
	if r.Item.Host != "" || slices.Contains(r.Set, fieldHost) {
		return problem(400, "only an initiative keeps its session on a host of its own")
	}
	return nil
}

// editable reports whether a may edit item now. The operator may at any
// time but while a launch is in flight, and so may the session of the item's
// initiative; any other worker only while no execution of
// the item, or of a plan's tasks, is live, so none rewrites its own card.
func editable(tx *Tx, a Actor, item Item) error {
	if directs(tx, a) != nil && active(tx, item) {
		return problem(409, "only the operator, or its initiative's session, edits a card while its execution is active")
	}
	if item.State == StateCancelled {
		return problem(409, "%s is dropped", item.ID)
	}
	return launchPinned(tx, item, "the edit")
}

// editedCard checks the title and body an edit gives old.
func editedCard(tx *Tx, old, item Item) error {
	if strings.TrimSpace(item.Title) == "" {
		return problem(400, "title is required")
	}
	if item.Body == old.Body {
		return nil
	}
	old.Body = item.Body
	return plannedCard(tx, old)
}

// plannedCard refuses a task of a planned plan without the sections its
// card needs: a pass places nothing while a card of the plan fails lint.
func plannedCard(tx *Tx, item Item) error {
	if item.Kind != "task" || Root(tx, item).State != "planned" {
		return nil
	}
	if issues := CardProblems(item.Body); len(issues) > 0 {
		return problem(400, "the card has %s", strings.Join(issues, " and "))
	}
	return nil
}

// launchPinned refuses to change item's version while its host starts its
// session: CheckDispatch pins it until the host answers.
func launchPinned(tx *Tx, item Item, what string) error {
	if at, _ := tx.Attempt(item.Attempt); at.State == "dispatching" && at.Launching {
		return problem(409, "launch in progress, retry %s after the host answers", what)
	}
	return nil
}
