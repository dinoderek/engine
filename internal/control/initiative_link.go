package control

import (
	"fmt"
	"slices"
	"strings"
)

// OpPlanFinish finishes an idea that was done outside engine, with its pull
// request, result and lesson.
const OpPlanFinish = "plan-finish"

// InitiativeLink is a plan's place in its initiative. It is not part of the
// plan's card: changing it, in any state of the plan, bumps no version, so an
// approval or a launch in flight stands.
type InitiativeLink struct {
	ID string `json:"id"`
	// Name is the initiative's, in responses only.
	Name string `json:"name,omitempty"`
	// Order is the plan's place among the initiative's plans, from 1.
	Order int `json:"order,omitempty"`
	// Idea is set on a plan in prepare that is only an idea: it is not
	// approved or run, waits for no one, and holds no card.
	Idea bool `json:"idea,omitempty"`
	// Result and Lesson are what an ended plan gave and taught.
	Result string `json:"result,omitempty"`
	Lesson string `json:"lesson,omitempty"`
}

// The fields of a plan's link that an edit's Request.Set may name.
const (
	fieldInitiative = "initiative"
	fieldIdea       = "idea"
	fieldOrder      = "order"
	fieldResult     = "result"
	fieldLesson     = "lesson"
)

func isLinkField(f string) bool {
	return slices.Contains([]string{fieldInitiative, fieldIdea, fieldOrder, fieldResult, fieldLesson}, f)
}

// linkFields are the fields a new plan's link sets.
func linkFields(l InitiativeLink) []string {
	out := []string{fieldInitiative}
	for f, set := range map[string]bool{fieldIdea: l.Idea, fieldOrder: l.Order != 0, fieldResult: l.Result != "", fieldLesson: l.Lesson != ""} {
		if set {
			out = append(out, f)
		}
	}
	return out
}

// plan is l once its plan is no idea.
func (l *InitiativeLink) plan() *InitiativeLink {
	if l == nil || !l.Idea {
		return l
	}
	out := *l
	out.Idea = false
	return &out
}

// linkOf is item's link, nil when it has none or its initiative is deleted.
func linkOf(tx *Tx, item Item) *InitiativeLink {
	if item.Initiative == nil {
		return nil
	}
	if in, ok := tx.Item(item.Initiative.ID); !ok || in.Deleted != nil {
		return nil
	}
	return item.Initiative
}

// initiativeOf is the initiative that the plan of owner, a task or a plan,
// belongs to, or "".
func initiativeOf(tx *Tx, owner Item) string {
	if link := linkOf(tx, Root(tx, owner)); link != nil {
		return link.ID
	}
	return ""
}

// isIdea reports whether item is a plan that is only an idea.
func isIdea(tx *Tx, item Item) bool {
	link := linkOf(tx, item)
	return link != nil && link.Idea && item.State == "prepare"
}

// noIdea refuses op on an idea.
func noIdea(tx *Tx, item Item, op string) error {
	if !isIdea(tx, item) {
		return nil
	}
	return problem(409, "%s is an idea, which takes no %s: make it a plan with engine plan edit %s --idea=false, or by adding its first card", item.ID, op, item.ID)
}

// carded makes plan, which has a card now, no idea.
func (s Service) carded(tx *Tx, a Actor, plan string) {
	item := tx.item(plan)
	if item.Initiative == nil || !item.Initiative.Idea {
		return
	}
	item.Initiative = item.Initiative.plan()
	tx.PutItem(item)
	tx.AppendUpdate(a, Request{ID: plan}, "initiative", "no longer an idea: it has a card", s.now())
}

// editLink makes an edit that sets fields of a plan's link, with those of its
// card, if any, checked as an edit of the card alone is.
func (s Service) editLink(tx *Tx, a Actor, r Request, old Item) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	fields, card := []string{}, []string{}
	for _, f := range r.Set {
		if isLinkField(f) {
			fields = append(fields, f)
		} else {
			card = append(card, f)
		}
	}
	switch {
	case old.Kind != "plan":
		return Response{}, problem(400, "only a plan belongs to an initiative")
	case old.Deleted != nil:
		return Response{}, problem(409, "%s is deleted", old.ID)
	case len(fields) == 0:
		return Response{}, problem(400, "an edit names the fields of a plan's initiative that it sets")
	case len(card) == 0 && r.PinReason != "":
		return Response{}, problem(400, "a pin reason requires a harness")
	}
	if err := editVersion(a, r, old); err != nil {
		return Response{}, err
	}
	var want InitiativeLink
	if r.Item.Initiative != nil {
		want = *r.Item.Initiative
	}
	out := Response{Item: &old}
	if len(card) > 0 {
		r.Set, r.Item.Initiative = card, nil
		var err error
		if out, err = s.edit(tx, a, r); err != nil {
			return Response{}, err
		}
	}
	item, err := s.link(tx, a, *out.Item, fields, want)
	if err != nil {
		return Response{}, err
	}
	out.Item = &item
	return out, nil
}

// link sets fields of plan item's link to want's, and returns item as stored.
func (s Service) link(tx *Tx, a Actor, item Item, fields []string, want InitiativeLink) (Item, error) {
	var link InitiativeLink
	if l := linkOf(tx, item); l != nil {
		link = *l
	}
	was := link.ID
	has := func(f string) bool { return slices.Contains(fields, f) }
	if has(fieldInitiative) && want.ID == "" {
		if len(fields) > 1 {
			return item, problem(400, "a plan that leaves its initiative takes no order, result or lesson, and is no idea")
		}
		return s.unlink(tx, a, item, link)
	}
	if has(fieldInitiative) && want.ID != was {
		in, ok := tx.Item(want.ID)
		switch {
		case !ok || in.Kind != KindInitiative:
			return item, problem(404, "unknown initiative %s", want.ID)
		case in.Deleted != nil:
			return item, problem(409, "%s is deleted", in.ID)
		case in.Repo != item.Repo:
			return item, problem(400, "%s and %s are in different repositories", item.ID, in.ID)
		}
		link.ID, link.Order = in.ID, 0
	}
	if link.ID == "" {
		return item, problem(409, "%s belongs to no initiative: name one with --initiative", item.ID)
	}
	if has(fieldIdea) {
		if err := ideable(tx, item); want.Idea && err != nil {
			return item, err
		}
		link.Idea = want.Idea
	}
	if err := outcome(&link, item, fields, want); err != nil {
		return item, err
	}
	if has(fieldOrder) {
		if want.Order < 1 {
			return item, problem(400, "an order is 1 or more")
		}
		link.Order = want.Order
	}
	item.Initiative = &link
	item = place(tx, item)
	if was != "" && was != link.ID {
		reorder(tx, was)
	}
	tx.AppendUpdate(a, Request{ID: item.ID}, "initiative", item.Initiative.text(), s.now())
	return item, nil
}

// unlink takes item out of its initiative. The update keeps the result and
// lesson it had there.
func (s Service) unlink(tx *Tx, a Actor, item Item, link InitiativeLink) (Item, error) {
	if link.ID == "" {
		return item, problem(409, "%s belongs to no initiative", item.ID)
	}
	item.Initiative = nil
	tx.PutItem(item)
	reorder(tx, link.ID)
	tx.AppendUpdate(a, Request{ID: item.ID}, "initiative", "left: "+link.text(), s.now())
	return item, nil
}

// ideable refuses to make item an idea unless it is a plan in prepare that
// never had a card.
func ideable(tx *Tx, item Item) error {
	if item.State != "prepare" || len(tx.ItemsOfPlan(item.ID)) > 0 {
		return problem(409, "%s is no idea: only a plan in prepare without cards is", item.ID)
	}
	return nil
}

// outcome sets link's result and lesson, which only an ended plan has.
func outcome(link *InitiativeLink, item Item, fields []string, want InitiativeLink) error {
	for field, to := range map[string]struct {
		dst *string
		v   string
	}{fieldResult: {&link.Result, want.Result}, fieldLesson: {&link.Lesson, want.Lesson}} {
		if !slices.Contains(fields, field) {
			continue
		}
		if !Closed(item.State) {
			return problem(409, "%s is %s: only a finished or dropped plan has a %s", item.ID, item.State, field)
		}
		v, err := remark("a "+field, to.v)
		if err != nil {
			return err
		}
		*to.dst = v
	}
	return nil
}

// text is l in one paragraph.
func (l InitiativeLink) text() string {
	out := fmt.Sprintf("%s, plan %d", l.ID, l.Order)
	if l.Idea {
		out = fmt.Sprintf("%s, idea %d", l.ID, l.Order)
	}
	if l.Result != "" {
		out += "\nResult: " + l.Result
	}
	if l.Lesson != "" {
		out += "\nLesson: " + l.Lesson
	}
	return out
}

// place stores item at its link's order among its initiative's plans, before
// the one that has it, or last for 0, and renumbers the others from 1. No
// plan's version changes.
func place(tx *Tx, item Item) Item {
	plans := slices.DeleteFunc(tx.PlansOfInitiative(item.Initiative.ID), func(p Item) bool { return p.ID == item.ID })
	at := len(plans)
	if n := item.Initiative.Order; n > 0 {
		at = min(n-1, at)
	}
	link := *item.Initiative
	link.Order, link.Name = at+1, ""
	item.Initiative = &link
	tx.PutItem(item)
	renumber(tx, slices.Insert(plans, at, item))
	return item
}

// reorder closes the gaps in the order of initiative's plans.
func reorder(tx *Tx, initiative string) { renumber(tx, tx.PlansOfInitiative(initiative)) }

func renumber(tx *Tx, plans []Item) {
	for i, p := range plans {
		if p.Initiative.Order != i+1 {
			link := *p.Initiative
			link.Order = i + 1
			p.Initiative = &link
			tx.PutItem(p)
		}
	}
}

// finishIdea ends an idea whose work was done outside engine: it is done,
// with the pull request, result and lesson r gives.
func (s Service) finishIdea(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown plan")
	}
	if err := given(r, item); err != nil {
		return Response{}, err
	}
	if item.Deleted != nil || !isIdea(tx, item) {
		return Response{}, problem(409, "%s is no idea: engine finishes a plan when its work is delivered", item.ID)
	}
	if !completionPR(r.Item.PR, tx.item(item.Repo).Slug) {
		return Response{}, problem(400, "a GitHub PR URL for this repository is required")
	}
	want := r.Item.Initiative
	if want == nil || strings.TrimSpace(want.Result) == "" || strings.TrimSpace(want.Lesson) == "" {
		return Response{}, problem(400, "an idea is finished with its result and its lesson")
	}
	item.State, item.PR = "done", r.Item.PR
	item.Initiative = item.Initiative.plan()
	item.Version++
	if err := outcome(item.Initiative, item, []string{fieldResult, fieldLesson}, *want); err != nil {
		return Response{}, err
	}
	tx.PutItem(item)
	tx.AppendUpdate(a, Request{ID: item.ID}, OpPlanFinish, fmt.Sprintf("done outside engine: %s (version %d)\n%s", item.PR, item.Version, item.Initiative.text()), s.now())
	return Response{Item: &item}, nil
}

// nameLink gives i's link, in a response, its initiative's name, and drops it
// while that initiative is deleted. links holds the initiatives read so far.
func nameLink(tx *Tx, i *Item, links map[string]Item) {
	if i.Initiative == nil {
		return
	}
	in, ok := links[i.Initiative.ID]
	if !ok {
		in = tx.item(i.Initiative.ID)
		links[i.Initiative.ID] = in
	}
	if in.ID == "" || in.Deleted != nil {
		i.Initiative = nil
		return
	}
	link := *i.Initiative
	link.Name = WorkName(tx.item(in.Repo), in)
	i.Initiative = &link
}
