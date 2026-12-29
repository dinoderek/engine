package control

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

// serverOwned reports whether item, to be created, sets a field that only the
// server writes, or one of a repository's on anything else.
func serverOwned(item Item) bool {
	return item.FollowUps || item.ID != "" || item.Version != 0 ||
		item.Attempt != "" || item.Coordinating || item.ApprovedVersion != 0 || item.State != "" || readOnly(item) || item.Held || item.HeldBy != "" || item.PinReason != "" || item.Result != "" || item.SessionStop != nil ||
		!item.StoppedAt.IsZero() || item.PR != "" || item.Kind != "repo" && (item.Slug != "" || item.Remote != "") || len(item.After) > 0 || item.AfterNotice != "" || !item.AfterSince.IsZero()
}

func (s Service) create(tx *Tx, a Actor, r Request) (Response, error) {
	item := r.Item
	if item.Priority != "" {
		p, err := priorityChange(a, item.Kind, item.Priority)
		if err != nil {
			return Response{}, err
		}
		item.Priority = p
	}
	if strings.TrimSpace(item.Title) == "" {
		return Response{}, problem(400, "title is required")
	}
	if item.Kind == KindInitiative {
		return s.createInitiative(tx, a, r)
	}
	if err := noHost(r); err != nil {
		return Response{}, err
	}
	if serverOwned(item) {
		return Response{}, problem(400, "server-owned fields cannot be set on creation")
	}
	if err := validateCreation(tx, a, item); err != nil {
		return Response{}, err
	}
	own, err := adder(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	if err := cmp.Or(s.checkAPIKey(item), plannedCard(tx, item)); err != nil {
		return Response{}, err
	}
	if item.Kind == "repo" {
		item.Instructions = nonblankInstructions(item.Instructions)
		if r.PinReason != "" {
			return Response{}, problem(400, "only plans and tasks take --pin-reason")
		}
	} else {
		reason, err := cardPinReason(a, "", item.Harness, r.PinReason)
		if err != nil {
			return Response{}, err
		}
		r.PinReason, item.PinReason = reason, reason
	}
	item.ID = tx.NextID(map[string]string{"repo": "r", "plan": "p", "task": "t"}[item.Kind])
	item.Version = 1
	item.State = map[string]string{"repo": "active", "plan": "prepare", "task": "todo"}[item.Kind]
	if item.Kind == "plan" {
		if err := freezeDelivery(tx, &item); err != nil {
			return Response{}, err
		}
	}
	link := item.Initiative
	item.Initiative = nil
	tx.PutItem(item)
	if err := s.linkAdded(tx, a, own, item, r.Waiters); err != nil {
		return Response{}, err
	}
	joined, err := s.joinAcceptance(tx, a, item)
	if err != nil {
		return Response{}, err
	}
	r.ID = item.ID
	tx.AppendUpdate(a, r, "created", item.Title, s.now())
	out := Response{Updates: joined, Next: s.tellAdded(tx, a, own, item)}
	if item.Kind == "task" {
		s.carded(tx, a, item.Plan)
	}
	if link != nil {
		if item, err = s.link(tx, a, item, linkFields(*link), *link); err != nil {
			return Response{}, err
		}
	}
	out.Item = &item
	return out, nil
}

func (s Service) edit(tx *Tx, a Actor, r Request) (Response, error) {
	old, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	if !workerItem(tx, a, r.ID) {
		return Response{}, problem(403, "cannot edit another execution's item")
	}
	if old.Kind == KindInitiative {
		return s.editInitiative(tx, a, r, old)
	}
	if err := noHost(r); err != nil {
		return Response{}, err
	}
	if r.Item.Initiative != nil || slices.ContainsFunc(r.Set, isLinkField) {
		return s.editLink(tx, a, r, old)
	}
	if slices.Contains(r.Set, "plan") || slices.Contains(r.Set, "alone") {
		return s.movePlan(tx, a, r, old)
	}
	if err := editVersion(a, r, old); err != nil {
		return Response{}, err
	}
	if old.PlanMove != nil {
		return Response{}, problem(409, "a plan move is pending")
	}
	if old.Kind == "repo" {
		if r.PinReason != "" || r.Set != nil {
			return Response{}, problem(400, "only plans and tasks take --pin-reason or set")
		}
		return s.editRepo(tx, a, r, old)
	}
	if r.Item.Instructions != nil {
		return Response{}, problem(400, "instructions require a repository")
	}
	if err := editable(tx, a, old); err != nil {
		return Response{}, err
	}
	was, kept := old, old.Depends
	old, err := s.patchCard(tx, a, &r, old)
	if err != nil {
		return Response{}, err
	}
	old.Version++
	c := s.changing(tx, a)
	c.remember(old)
	tx.PutItem(old)
	if err := validateGraph(tx, old, kept); err != nil {
		return Response{}, err
	}
	if !slices.Equal(kept, old.Depends) {
		if err := acceptanceGuard(tx, a, Root(tx, old)); err != nil {
			return Response{}, err
		}
	}
	tx.AppendUpdate(a, r, "edited", old.Body, s.now())
	out := Response{Item: &old}
	s.tellEdited(tx, a, Root(tx, old), was, old)
	if plan := Root(tx, old); directs(tx, a) == nil && old.Kind == "task" && !slices.Equal(kept, old.Depends) {
		out.Next = c.newFinal(plan)
		if gap := planGap(plan, tx.ItemsOfPlan(plan.ID)); gap != "" {
			out.Next = plan.ID + " " + gap + "."
		}
	}
	return out, nil
}

// checkAPIKey checks a task's named API key, when it has one: only a task
// selects one, and the fleet config must allow it for the task's harness.
func (s Service) checkAPIKey(item Item) error {
	if item.APIKeyName == "" {
		return nil
	}
	if item.Kind != "task" {
		return problem(400, "only a task selects an api key")
	}
	if s.CheckAPIKey == nil {
		return problem(400, "api key %q: this server reads no api key declarations", item.APIKeyName)
	}
	err := s.CheckAPIKey(item.APIKeyName, item.Harness)
	var p *Problem
	if err == nil || errors.As(err, &p) {
		return err
	}
	return problem(400, "%v", err)
}

func active(tx *Tx, item Item) bool {
	at, ok := tx.Attempt(item.Attempt)
	if ok && at.State != "ended" {
		return true
	}
	if item.Kind == "plan" {
		for _, child := range tx.ItemsOfPlan(item.ID) {
			at, ok = tx.Attempt(child.Attempt)
			if ok && at.State != "ended" {
				return true
			}
		}
	}
	return false
}

func validateGraph(tx *Tx, item Item, kept []string) error {
	if item.Kind != "task" && len(item.Depends) > 0 {
		return problem(400, "only tasks have dependencies")
	}
	if id := deadEnd(tx, item.Depends, kept); id != "" {
		return problem(400, "%s is dropped, or its plan is: reopen it first", id)
	}
	seen := map[string]bool{}
	stack := slices.Clone(item.Depends)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == item.ID {
			return problem(400, "dependency cycle")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		dep, ok := tx.Item(id)
		if !ok || dep.Kind != "task" || dep.Repo != item.Repo {
			return problem(400, "dependency must be a task in this repository")
		}
		stack = append(stack, dep.Depends...)
	}
	// A dependency on a task whose plan waits, in turn, on this task's plan
	// would never start.
	if len(item.Depends) > 0 && waitsOn(tx, item, item.Depends) {
		return problem(400, "dependency cycle through a plan that waits")
	}
	if item.Tier != "" && !slices.Contains([]string{"deep", "standard", "light"}, item.Tier) {
		return problem(400, "invalid tier")
	}
	return nil
}

func (s Service) patchCard(tx *Tx, a Actor, r *Request, old Item) (Item, error) {
	item := editedFields(*r, old)
	if err := editedCard(tx, old, item); err != nil {
		return Item{}, err
	}
	// Identity, approval and execution state cannot be replaced by a card edit.
	if item.Priority != "" {
		p, err := priorityChange(a, old.Kind, item.Priority)
		if err != nil {
			return Item{}, err
		}
		old.Priority = p
	}
	reason, err := cardPinReason(a, old.Harness, item.Harness, r.PinReason)
	if err != nil {
		return Item{}, err
	}
	r.PinReason = reason
	if old.Harness != item.Harness {
		old.PinReason = ""
		if item.Harness != "" {
			old.PinReason = reason
		}
	}

	old.Title, old.Body, old.Depends, old.Requires = item.Title, item.Body, item.Depends, item.Requires
	old.Harness, old.Tier, old.APIKeyName = item.Harness, item.Tier, item.APIKeyName
	if err := s.checkAPIKey(old); err != nil {
		return Item{}, err
	}
	return old, nil
}
