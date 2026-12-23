package control

import "fmt"

// A plan's final PR merged while behind the default branch: who may allow
// it, and what outlives its queue entry.

// UnreadMerge is a permission a merge call of a plan's final PR went out
// with, whose outcome was still unknown when its request left the queue. The
// next request of the same PR and head reads that outcome back first.
type UnreadMerge struct {
	PR       string `json:"pr"`
	Head     string `json:"head"`
	Rule     int    `json:"rule,omitempty"`
	Approval int    `json:"approval,omitempty"`
}

// planApprovable refuses an approval for item, a task of plan, which is in
// plan delivery, unless it covers what the plan's final request can merge:
// its acceptance task's PR at the plan's recorded tip, by a method whose
// landed commit shows the base it landed on.
func planApprovable(tx *Tx, item, plan Item, head string) error {
	acceptance, err := planAcceptance(tx, plan)
	if err != nil || acceptance != item.ID {
		return problem(409, "%s is in plan delivery: only its acceptance task has a PR to merge", plan.ID)
	}
	if in := plan.Integration; in == nil || in.Tip != head {
		return problem(409, "%s is not %s's recorded tip: only the integrated tip can be approved", head, plan.ID)
	}
	if req, ok := PendingMerge(tx, item.ID); ok && req.Merge != nil && req.Merge.Method == "rebase" {
		return problem(409, "%s's delivery is a rebase, which never merges while behind: its landed commit cannot show the base it landed on", plan.ID)
	}
	return nil
}

// keepUnread keeps on its plan what a final request's entry, about to leave
// the queue, knows of a merge call with no known outcome.
func (t *Tx) keepUnread(task string) {
	e, ok := t.QueueEntry(task)
	if !ok || e.Plan != "" || e.PendingRule == 0 && e.PendingApproval == 0 {
		return
	}
	plan := Root(t, t.item(task))
	if EffectiveDelivery(plan) != DeliveryPlan || plan.Integration == nil || plan.Delivered != nil {
		return
	}
	in := *plan.Integration
	in.Unread = &UnreadMerge{PR: e.PR, Head: e.Head, Rule: e.PendingRule, Approval: e.PendingApproval}
	plan.Integration = &in
	t.PutItem(plan)
}

// SettleFinal drops the permission e's call of a final merge went out with,
// once its host has answered that it made no merge: from the entry that
// holds the same merge now, and from the plan, if its request left the queue
// during the call.
func (s Service) SettleFinal(e QueueEntry) error {
	if e.PendingRule == 0 && e.PendingApproval == 0 {
		return nil
	}
	return s.write(func(tx *Tx) error {
		if cur, ok := tx.QueueEntry(e.Task); ok && cur.PR == e.PR && cur.Head == e.Head {
			cur.PendingRule, cur.PendingApproval = 0, 0
			tx.PutQueueEntry(cur)
		}
		plan := Root(tx, tx.item(e.Task))
		if in := plan.Integration; in != nil && in.Unread != nil && in.Unread.PR == e.PR && in.Unread.Head == e.Head {
			settled := *in
			settled.Unread = nil
			plan.Integration = &settled
			tx.PutItem(plan)
		}
		return nil
	})
}

// takeUnread moves onto e, a new final request's entry, the permission of an
// earlier call for the same merge whose outcome was never read.
func (t *Tx) takeUnread(plan Item, e *QueueEntry) {
	if plan.Integration == nil || plan.Integration.Unread == nil {
		return
	}
	in := *plan.Integration
	if u := in.Unread; u.PR == e.PR && u.Head == e.Head {
		e.PendingRule, e.PendingApproval = u.Rule, u.Approval
	}
	in.Unread = nil
	plan.Integration = &in
	t.PutItem(plan)
}

// text says how b's PR merged while behind its base.
func (b MergedBehind) text() string {
	by := fmt.Sprintf("the operator's approval (update %d)", b.Approval)
	if b.Rule != 0 {
		by = fmt.Sprintf("the relaxed rule (repository version %d)", b.Rule)
	}
	text := fmt.Sprintf("It was %d commits behind %s, on %s.", b.Commits, b.Base, by)
	if b.Commits == 0 {
		text = fmt.Sprintf("It was current with %s when checked, allowed behind on %s.", b.Base, by)
	}
	if b.Parent != "" && b.Parent != b.Base {
		text += fmt.Sprintf(" The base moved after that check: it landed on %s.", b.Parent)
	}
	return text
}
