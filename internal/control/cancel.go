package control

import (
	"fmt"
	"slices"
	"time"
)

// StateCancelled is the state of a plan the operator dropped, and of each of
// its tasks that was not done when it was. Nothing moves an item out of it.
const StateCancelled = "cancelled"

// Closed reports whether state is one no work follows: done or cancelled.
func Closed(state string) bool { return state == "done" || state == StateCancelled }

// cancel drops plan r.ID for good: the plan and each of its tasks not yet
// done move to cancelled, its coordination stops and any wait it had ends.
// Only the operator cancels, and only a plan that nothing still writes to,
// merges, asks about or holds a turn for, and that no other plan's open task
// depends on (cancellable). A task's place in a merge or integration queue,
// or in the wait for the finalisation turn, is given up. Its PR, branch and
// worktree are left to the operator.
func (s Service) cancel(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	plan, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	if plan.Kind != "plan" {
		return Response{}, problem(400, "only a plan is cancelled")
	}
	if r.Version != plan.Version {
		return Response{}, problem(409, "version is %d", plan.Version)
	}
	tasks := tx.ItemsOfPlan(plan.ID)
	if err := cancellable(tx, plan, tasks); err != nil {
		return Response{}, err
	}
	now := s.now()
	why := "its plan " + plan.ID + " was cancelled"
	for _, t := range tasks {
		if Closed(t.State) {
			continue
		}
		withdraw(tx, a, t, why, now)
		leaveFinal(tx, a, t, why, now)
		t.State = StateCancelled
		t.Version++
		tx.PutItem(t)
		tx.AppendUpdate(a, Request{ID: t.ID}, "cancel", fmt.Sprintf("%s: %s (version %d)", StateCancelled, why, t.Version), now)
	}
	plan.State, plan.Coordinating, plan.After, plan.AfterNotice, plan.AfterSince = StateCancelled, false, nil, "", time.Time{}
	plan.Version++
	tx.PutItem(plan)
	tx.AppendUpdate(a, r, "cancel", fmt.Sprintf("%s (version %d)", StateCancelled, plan.Version), now)
	return Response{Item: &plan}, nil
}

// cancellable refuses a cancel of plan, with tasks, that would strand work:
// one already closed, under way, waiting on the operator, with a head the
// coordinator is merging, holding its repository's finalisation turn, or that
// another plan's open task depends on, which would then never start: a task
// integrated into the plan's branch counts, as its delivery never comes.
func cancellable(tx *Tx, plan Item, tasks []Item) error {
	if Closed(plan.State) {
		return problem(409, "%s is already %s", plan.ID, plan.State)
	}
	if active(tx, plan) {
		return problem(409, "%s has an execution under way; stop it before cancelling the plan", plan.ID)
	}
	repo := tx.item(plan.Repo)
	var open []string
	for _, it := range append([]Item{plan}, tasks...) {
		if it.Integrated != nil && it.State == "done" {
			open = append(open, it.ID) // its dependants outside wait for the plan's delivery
		}
		if Closed(it.State) {
			continue
		}
		open = append(open, it.ID)
		if q := OwnQuestion(tx, it.ID); q > 0 {
			return problem(409, "question %d on %s is open; resolve it before cancelling the plan", q, it.ID)
		}
		if e, ok := tx.QueueEntry(it.ID); ok && e.Phase == QueueCheck {
			return problem(409, "%s is being merged; let it finish before cancelling the plan", it.ID)
		}
		if holder := tx.turnOf(repo, it.ID).Holder; holder != nil && holder.Task == it.ID {
			return problem(409, "%s holds its repository's finalisation turn; release it before cancelling the plan", it.ID)
		}
	}
	for _, d := range tx.DependantsOf(open) {
		if d.Plan != plan.ID && !Closed(d.State) {
			return problem(409, "%s in plan %s depends on this plan; change or finish it before cancelling", d.ID, d.Plan)
		}
	}
	return nil
}

// deadEnd is the first of ids, not among kept, that a new dependency or wait
// would wait on for ever, or "": a cancelled item, or a task integrated into
// a cancelled plan's branch, whose delivery never comes. One already kept is
// the operator's earlier choice, and an indirect one blocks nothing new.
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
