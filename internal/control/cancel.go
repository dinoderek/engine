package control

import "fmt"

// StateCancelled is the state of a plan the operator dropped, and of each of
// its tasks that was not done when it was. Nothing moves an item out of it.
const StateCancelled = "cancelled"

// Closed reports whether state is one no work follows: done or cancelled.
func Closed(state string) bool { return state == "done" || state == StateCancelled }

// cancel drops plan r.ID for good: the plan and each of its tasks not yet
// done move to cancelled, its coordination stops and any wait it had ends.
// Only the operator cancels, and only a plan with no execution under way, no
// open question on it or a task, and no hold on its repository's
// finalisation turn, so nothing still writes, waits on the operator or keeps
// a turn from others. A task's place in a merge or integration queue, or in
// the wait for the finalisation turn, is given up.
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
	plan.State, plan.Coordinating, plan.After, plan.AfterNotice = StateCancelled, false, nil, ""
	plan.Version++
	tx.PutItem(plan)
	tx.AppendUpdate(a, r, "cancel", fmt.Sprintf("%s (version %d)", StateCancelled, plan.Version), now)
	return Response{Item: &plan}, nil
}

// cancellable refuses a cancel of plan, with tasks, that would strand work:
// one already closed, under way, waiting on the operator, or holding its
// repository's finalisation turn.
func cancellable(tx *Tx, plan Item, tasks []Item) error {
	if Closed(plan.State) {
		return problem(409, "%s is already %s", plan.ID, plan.State)
	}
	if active(tx, plan) {
		return problem(409, "%s has an execution under way; stop it before cancelling the plan", plan.ID)
	}
	holder := Final(tx.item(plan.Repo)).Holder
	for _, it := range append([]Item{plan}, tasks...) {
		if Closed(it.State) {
			continue
		}
		if q := OwnQuestion(tx, it.ID); q > 0 {
			return problem(409, "question %d on %s is open; resolve it before cancelling the plan", q, it.ID)
		}
		if holder != nil && holder.Task == it.ID {
			return problem(409, "%s holds its repository's finalisation turn; release it before cancelling the plan", it.ID)
		}
	}
	return nil
}
