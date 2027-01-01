package control

import "cmp"

const (
	endPlanning     = "planning-complete"
	OpPlanningOpen  = "plan-session-open"
	OpPlanningClose = "plan-session-close"
)

// Key is the storage key and the identity that survives conversation loss.
// Initiative records keep their original key and attempt pointer on Item.
func (k KeptSession) Key() string { return cmp.Or(k.Plan, k.Initiative) }

func (k KeptSession) current(in Item) string {
	if k.Plan != "" {
		return k.Current
	}
	return in.Attempt
}

func (at Attempt) sessionKey() string { return cmp.Or(at.Planning, at.Item) }

func (t *Tx) currentAttempt(item Item, at Attempt) bool {
	if as, ok := t.Assignment(at.Item); ok {
		return as.Attempt == at.ID && as.underWay()
	}
	if at.Planning == "" {
		return item.Attempt == at.ID
	}
	k, ok := t.KeptSession(at.Planning)
	return ok && k.Open && k.Current == at.ID && k.Initiative == item.ID && k.valid(t, item)
}

func (k KeptSession) valid(tx *Tx, in Item) bool {
	if in.Deleted != nil || in.State != InitiativeOpen {
		return false
	}
	if k.Plan == "" {
		return true
	}
	p := tx.item(k.Plan)
	return p.Deleted == nil && !Closed(p.State) && p.Initiative != nil && p.Initiative.ID == in.ID
}

func (s Service) planning(tx *Tx, a Actor, r Request) (Response, error) {
	if err := directs(tx, a); err != nil {
		return Response{}, err
	}
	own := initiativeSession(tx, a)
	id := r.ID
	if id == "" && own.ID != "" && r.Op == OpPlanningClose {
		id = tx.attempt(a.Attempt).Planning
	}
	p := tx.item(id)
	link := linkOf(tx, p)
	if p.Kind != "plan" || link == nil || own.ID != "" && own.ID != link.ID {
		return Response{}, problem(403, "name a plan of your initiative")
	}
	in := tx.item(link.ID)
	k, _ := tx.KeptSession(id)
	if r.Op == OpPlanningClose {
		if !k.Open || k.Initiative != in.ID {
			return Response{}, problem(409, "%s has no open planning session", id)
		}
		if k.Current == a.Attempt && a.Attempt != "" {
			s.endKept(tx, a, k, endPlanning, "planning session closed")
			endQuietOf(tx, k.Key())
			at := tx.attempt(a.Attempt)
			return Response{Attempt: &at}, nil
		}
		s.closeKept(tx, a, k, "planning session closed")
		return Response{Item: &p}, nil
	}
	if k.Open && !k.Halted {
		return Response{}, problem(409, "%s already has a planning session", id)
	}
	if p.State != "prepare" || p.ApprovedVersion != 0 || p.Deleted != nil || in.State != InitiativeOpen {
		return Response{}, problem(409, "planning requires an unapproved draft of an open initiative")
	}
	if k.Halted {
		k = s.endKept(tx, a, k, EndClosed, "reopened for planning")
	}
	k.Initiative, k.Plan = in.ID, id
	keepOpen(tx, p, k, 0)
	return Response{Item: &p}, nil
}

// Retire credentials in the same transaction as a drop, unlink or close.
// SessionWork also checks the links on every pass.
func (s Service) closeInvalidPlanning(tx *Tx, a Actor, r Request) {
	switch r.Op {
	case "delete", "cancel", OpPlanFinish, "edit":
		s.checkPlanning(tx, a, r.ID)
		for _, id := range r.IDs {
			s.checkPlanning(tx, a, id)
		}
	}
}

func (s Service) checkPlanning(tx *Tx, a Actor, id string) {
	if id == "" {
		return
	}
	switch id[0] {
	case 'n':
		if in := tx.item(id); in.Deleted != nil || in.State != InitiativeOpen {
			for _, p := range tx.PlansOfInitiative(id) {
				s.checkPlanning(tx, a, p.ID)
			}
		}
	case 'p':
		if k, ok := tx.KeptSession(id); ok && k.Open && !k.valid(tx, tx.item(k.Initiative)) {
			s.closeKept(tx, a, k, "planning ended")
		}
	}
}

// PlanningAddress announces each new app link once, including after a clear.
func (s Service) PlanningAddress(attempt, address string) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, _ Attempt, k *KeptSession) error {
		if k.Plan != "" && address != "" && address != k.Announced {
			k.Announced = address
			tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say",
				NoticeOf(NoticeSession, "The planning session for "+k.Name+" is open.", address, "engine plan session close "+k.Plan), s.now())
		}
		return nil
	})
}
