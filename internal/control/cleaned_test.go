package control

import (
	"slices"
	"strings"
	"testing"
)

func TestCleanedNeedsTheTasksOwnExecutionAndADoneTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, a, _ := reviewed(t, s)
	cleaned := Request{Op: "cleaned", ID: task.ID}
	reject(t, s, a, cleaned, 409)
	if err := s.RecordMerged(task.ID, good().PR, "merged", 0, nil); err != nil {
		t.Fatal(err)
	}
	reject(t, s, op, cleaned, 403)
	reject(t, s, a, Request{Op: "cleaned", ID: "t99"}, 403)

	first := call(t, s, a, cleaned).Updates[0]
	if first.Kind != Cleaned || first.Left != "" || first.Body != "Cleaned up after the merge." || first.Item != task.ID {
		t.Fatalf("cleaned = %+v", first)
	}
	again := call(t, s, a, Request{Op: "cleaned", ID: task.ID, Body: "the db volume"}).Updates[0]
	if again.Left != "the db volume" || again.Body != "Cleaned up after the merge, but left: the db volume" {
		t.Fatalf("cleaned --left = %+v", again)
	}
	var newest Update
	var ok bool
	edit(t, s.Store, func(tx *Tx) {
		newest, ok = CleanedUp(tx, task.ID)
		if _, other := CleanedUp(tx, "t99"); other {
			t.Error("a task with no report has one")
		}
	})
	if !ok || newest.ID != again.ID {
		t.Fatalf("CleanedUp = %+v %v, want the newest report", newest, ok)
	}
	if got := call(t, s, op, Request{Op: "get", ID: task.ID}).Item.State; got != "done" {
		t.Fatalf("the task is %s after its report, want done", got)
	}
}

// What a session left on its host is on the task's thread and addressed to no
// one: the operator's inbox, and so Telegram, never carries it.
func TestWhatCleanupLeftIsOnTheThreadNotInTheInbox(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, a, _ := reviewed(t, s)
	if err := s.RecordMerged(task.ID, good().PR, "merged", 0, nil); err != nil {
		t.Fatal(err)
	}
	left := call(t, s, a, Request{Op: "cleaned", ID: task.ID, Body: "the db volume"}).Updates[0]
	if left.Recipient != "" || left.Notice != NoticeCleanup {
		t.Fatalf("the report %+v, want no recipient and the cleanup kind", left)
	}
	thread := call(t, s, op, Request{Op: "updates", ID: task.ID}).Updates
	if !slices.ContainsFunc(thread, func(u Update) bool { return u.ID == left.ID && u.Left == "the db volume" }) {
		t.Errorf("the thread %+v lacks the report", thread)
	}
	for _, u := range call(t, s, op, Request{Op: "inbox"}).Updates {
		if u.ID == left.ID || u.Notice == NoticeCleanup || strings.Contains(u.Body, "the db volume") {
			t.Errorf("the inbox carries the leftover: %+v", u)
		}
	}
}
