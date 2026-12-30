package control

import (
	"slices"
	"testing"
)

func TestAWorkerReadsItsRepositoryAndNoInbox(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	upstream := newTask(t, s, repo.ID, plan.ID)
	own := newTask(t, s, repo.ID, plan.ID)
	other := newTask(t, s, repo.ID, plan.ID)
	own = *call(t, s, op, Request{Op: "edit", ID: own.ID, Version: own.Version, Item: Item{Title: "Dependent", Depends: []string{upstream.ID}}}).Item
	approve(t, s, plan)
	_, up := dispatch(t, s, upstream)
	call(t, s, op, Request{Op: "state", ID: upstream.ID, Version: up.Item.Version, State: "done"})
	a, _ := dispatch(t, s, own)
	told := call(t, s, op, Request{Op: "say", ID: other.ID, Body: "Other task's message", Recipient: "operator"}).Updates[0]
	call(t, s, op, Request{Op: "say", Body: "Private system message", Recipient: "operator"})
	mine := call(t, s, a, Request{Op: "say", Body: "My status", Recipient: "operator"}).Updates[0]
	call(t, s, op, Request{Op: "reply", ReplyTo: mine.ID, Body: "Acknowledged by operator"})
	stranger := newTask(t, s, repo.ID, approvedPlan(t, s, repo.ID, "Another plan").ID)
	reject(t, s, a, Request{Op: "inbox"}, 403)
	for _, id := range []string{own.ID, other.ID, upstream.ID, plan.ID, repo.ID, stranger.ID, stranger.Plan} {
		call(t, s, a, Request{Op: "get", ID: id})
	}
	feed := call(t, s, a, Request{Op: "updates"}).Updates
	if slices.ContainsFunc(feed, func(u Update) bool { return u.Body == "Private system message" }) {
		t.Fatal("worker read a message to the operator on no item")
	}
	if !slices.ContainsFunc(feed, func(u Update) bool { return u.ID == told.ID }) {
		t.Fatal("worker reads no thread of a sibling")
	}
	if !slices.Contains(idsOf(call(t, s, a, Request{Op: "list"}).Items), stranger.ID) {
		t.Fatal("worker does not list another plan's task")
	}
}

func TestStoppedCoordinationCannotReserveNewAttempt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	call(t, s, op, Request{Op: "stop", ID: plan.ID})
	if _, err := s.Dispatch(task, "devbox", "claude", "", "stale-action"); err == nil {
		t.Fatal("stopped plan dispatched")
	}
	st, _ := s.Store.snapshot()
	if len(st.Attempts) != 0 {
		t.Fatal("stopped plan reserved execution")
	}
	reject(t, s, op, Request{Op: "state", ID: task.ID, Version: task.Version, State: "running"}, 409)
}
