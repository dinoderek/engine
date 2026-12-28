package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// StateCancelled is the stored state of a dropped plan or task (StateWord).
// Only reopen, restore or an override to done moves an item out of it, or its
// merge landing.
const StateCancelled = "cancelled"

// Closed reports whether state is one no work follows: done or dropped.
func Closed(state string) bool { return state == "done" || state == StateCancelled }

// StateWord is state as people read it: a dropped item's is stored, and sent
// by the API, as cancelled.
func StateWord(state string) string {
	if state == StateCancelled {
		return "dropped"
	}
	return state
}

// changeOps are the operations that drop work, bring it back or hide it.
// Each takes one item or several (Request.IDs), in one transaction: when one
// item is refused, nothing changes.
var changeOps = []string{"drop", "reopen", "delete", "restore"}

// Change is what one of changeOps did to an item. State is where the item now
// stands: dropped, dropping, reopened, deleted, deleting or restored; Notes
// say what it stopped, withdrew and left waiting, a sentence each.
type Change struct {
	Item  string   `json:"item"`
	Name  string   `json:"name,omitempty"`
	State string   `json:"state"`
	Notes []string `json:"notes,omitempty"`
}

// idsField refuses a list of items on any operation but changeOps.
func idsField(r Request) error {
	switch {
	case len(r.IDs) == 0:
		return nil
	case !slices.Contains(changeOps, r.Op):
		return problem(400, "only %s take several items", strings.Join(changeOps, ", "))
	case r.ID != "":
		return problem(400, "name the items in ids or in id, not both")
	case r.Version != 0 && len(r.IDs) > 1:
		return problem(400, "a version goes with one item only")
	}
	return nil
}

// given refuses a version other than item's: one the request leaves out, 0,
// is not checked.
func given(r Request, item Item) error {
	if r.Version != 0 && r.Version != item.Version {
		return problem(409, "version is %d", item.Version)
	}
	return nil
}

// changing is one command's changes, or one pass's, to one item or several.
type changing struct {
	s   Service
	tx  *Tx
	a   Actor
	now time.Time
	// notes and state are each changed item's, order the items as changed.
	notes map[string][]string
	state map[string]string
	order []string
	// finals is the final task each plan of a changed item had before, "" for
	// none, of the plans it delivers (finalOf).
	finals map[string]string
}

func (s Service) changing(tx *Tx, a Actor) *changing {
	return &changing{s: s, tx: tx, a: a, now: s.now(), notes: map[string][]string{}, state: map[string]string{}, finals: map[string]string{}}
}

// set records that item id stands at state, and why.
func (c *changing) set(id, state string, notes ...string) {
	if _, ok := c.state[id]; !ok {
		c.order = append(c.order, id)
	}
	c.state[id] = state
	c.notes[id] = append(c.notes[id], notes...)
}

// changed reports whether this command changed id already, as a task its plan
// took with it.
func (c *changing) changed(id string) bool { return c.state[id] != "" }

// targets are the plans, tasks and initiatives r names, each once, plans first,
// so that a task named with its plan goes with it. A one-shot's task stands for its
// plan: the two always change together.
func (c *changing) targets(r Request) ([]Item, error) {
	ids := r.IDs
	if len(ids) == 0 {
		ids = []string{r.ID}
	}
	var out []Item
	for _, id := range ids {
		item, ok := c.tx.Item(id)
		switch {
		case !ok:
			return nil, problem(404, "unknown item %s", id)
		case item.Kind == "repo":
			return nil, problem(400, "%s is a repository: name plans and tasks", id)
		}
		if err := given(r, item); err != nil {
			return nil, err
		}
		if plan := Root(c.tx, item); plan.OneShot {
			item = plan
		}
		if !slices.ContainsFunc(out, func(o Item) bool { return o.ID == item.ID }) {
			out = append(out, item)
		}
	}
	slices.SortStableFunc(out, func(x, y Item) int { return cmp.Compare(rankOf(x), rankOf(y)) })
	return out, nil
}

func rankOf(item Item) int {
	switch item.Kind {
	case "plan":
		return 0
	case KindInitiative:
		return 2 // after the plans it holds
	}
	return 1
}

// each makes one change to every item r names, as it then stands, but those
// this command changed already. refuse says why one cannot be.
func (c *changing) each(r Request, refuse func(Item) error, change func(Item)) error {
	items, err := c.targets(r)
	if err != nil {
		return err
	}
	for _, item := range items {
		if c.changed(item.ID) {
			continue
		}
		item = c.tx.item(item.ID)
		if err := refuse(item); err != nil {
			return err
		}
		c.remember(item)
		change(item)
	}
	return nil
}

// response is the reply to a command that made c's changes: r's own item,
// when it names one, and what was done to each.
func (c *changing) response(r Request) Response {
	var out Response
	for _, id := range c.order {
		item := c.tx.item(id)
		out.Changes = append(out.Changes, Change{Item: id, Name: WorkName(c.tx.item(item.Repo), item), State: c.state[id], Notes: c.notes[id]})
	}
	if id := cmp.Or(r.ID, strings.Join(r.IDs, " ")); len(r.IDs) < 2 {
		item := c.tx.item(id)
		out.Item = &item
	}
	return out
}

// put stores item, changed by a command: a new version, told as kind.
func (c *changing) put(item Item, kind, text string) {
	item.Version++
	c.tx.PutItem(item)
	c.tx.AppendUpdate(c.a, Request{ID: item.ID}, kind, fmt.Sprintf("%s (version %d)", text, item.Version), c.now)
}

// waiters notes, on each of the items this command dropped or deleted, the
// work that waits on it, which stays waiting.
func (c *changing) waiters() {
	for _, id := range c.order {
		for _, w := range waitersOn(c.tx, c.tx.item(id)) {
			if !c.changed(w.ID) {
				c.notes[id] = append(c.notes[id], fmt.Sprintf("%s waits on it, and stays waiting.", w.ID))
			}
		}
	}
}

// waitersOn are the open plans and tasks that wait on item: those that name
// it, and, for a plan, the tasks elsewhere that need its delivery.
func waitersOn(tx *Tx, item Item) []Item {
	ids := []string{item.ID}
	if item.Kind == "plan" {
		for _, t := range tx.ItemsOfPlan(item.ID) {
			if t.Integrated != nil {
				ids = append(ids, t.ID)
			}
		}
	}
	out := slices.DeleteFunc(tx.DependantsOf(ids), func(d Item) bool { return Closed(d.State) || d.Plan == item.ID })
	for _, p := range tx.WaitingPlans() {
		if p.ID != item.ID && slices.ContainsFunc(p.After, func(id string) bool { return slices.Contains(ids, id) }) {
			out = append(out, p)
		}
	}
	return out
}

// finalOf is plan's final task while it is planned and to be delivered by one,
// or "".
func finalOf(tx *Tx, plan Item) string {
	if plan.State != "planned" || plan.Delivered != nil || EffectiveDelivery(plan) != DeliveryPlan {
		return ""
	}
	id, err := planAcceptance(tx, plan)
	if err != nil {
		return ""
	}
	return id
}

// remember keeps the final task item's plan has before item changes.
func (c *changing) remember(item Item) {
	if _, known := c.finals[item.Plan]; !known && item.Kind == "task" {
		c.finals[item.Plan] = finalOf(c.tx, c.tx.item(item.Plan))
	}
}

// newFinal tells the task that became plan's final one, as the changes left
// it, what it now has to do, and the one it took over from, if that is still
// open, that it no longer has to. It returns the reply's note, or "". A task
// this command changed itself, as a reopen does, needs no telling: its next
// session starts from its card.
func (c *changing) newFinal(plan Item) string {
	was, now := c.finals[plan.ID], finalOf(c.tx, plan)
	if now == "" || now == was {
		return ""
	}
	tell := func(id, text string) { c.tx.AppendUpdate(c.a, Request{ID: id}, "edited", text, c.now) }
	if old := c.tx.item(was); was != "" && old.Plan == plan.ID && !Closed(old.State) {
		tell(was, fmt.Sprintf("No longer the final task of %s: %s delivers it. Request this task's integration as the plan's other tasks do.", plan.ID, now))
	}
	if c.changed(now) {
		return ""
	}
	tell(now, fmt.Sprintf("Now the final task of %s, which it delivers. An integration does not finish it: once every other task is integrated, "+
		"run the full gate, then request the finalisation turn and the delivery.", plan.ID))
	return now + " is now the final task of " + plan.ID + ", and its session is told that it delivers the plan."
}

// incomplete notes, once for each open plan whose tasks this command
// changed, what the plan now lacks (planGap), or its new final task. A pass
// has no reply, so it tells the operator what is lacking.
func (c *changing) incomplete() {
	told := map[string]bool{}
	for _, id := range slices.Clone(c.order) {
		plan := c.tx.item(c.tx.item(id).Plan)
		if plan.ID == "" || told[plan.ID] || c.changed(plan.ID) {
			continue
		}
		told[plan.ID] = true
		if note := c.newFinal(plan); note != "" {
			c.notes[id] = append(c.notes[id], note)
		}
		gap := planGap(plan, c.tx.ItemsOfPlan(plan.ID))
		if gap == "" {
			continue
		}
		c.notes[id] = append(c.notes[id], plan.ID+" "+gap+".")
		if c.a.Role != "operator" && c.state[id] != "dropping" && c.state[id] != "deleting" {
			c.tx.AppendMessage(c.a, Request{ID: plan.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric, plan.ID+" cannot finish as it is.", plan.ID+" "+gap+".", ""), c.now)
		}
	}
}

// deadEnd is the first of ids, not among kept, that a new dependency or wait
// would wait on until it is reopened, or "": a dropped item, or a task
// integrated into a dropped plan's branch, whose delivery does not come. One
// already kept is the operator's earlier choice, and an indirect one blocks
// nothing new.
func deadEnd(tx *Tx, ids, kept []string) string {
	for _, id := range ids {
		dep, ok := tx.Item(id)
		if !ok || slices.Contains(kept, id) {
			continue
		}
		if dep.State == StateCancelled || dep.Integrated != nil && Root(tx, dep).State == StateCancelled {
			return id
		}
	}
	return ""
}

// stands is where item stands, as people read it.
func stands(item Item) string {
	if item.Deleted != nil {
		return "deleted"
	}
	return StateWord(item.State)
}
