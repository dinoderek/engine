package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// droppedTask is a dropped task and its drop, with the service's clock.
func droppedTask(t *testing.T) (Service, Item, *time.Time) {
	t.Helper()
	s := service(t)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	call(t, s, op, Request{Op: "drop", ID: task.ID})
	return s, itemOf(t, s, task.ID), &now
}

func record(t *testing.T, s Service, task Item, p DropProgress) DropCleanup {
	t.Helper()
	if err := s.RecordDropCleanup(task.ID, task.Dropped.At, p); err != nil {
		t.Fatal(err)
	}
	return itemOf(t, s, task.ID).Dropped.CleanedUp()
}

func toClean(t *testing.T, s Service) (ids []string) {
	t.Helper()
	storeWrite(t, s, func(tx *Tx) {
		for _, i := range tx.DropsToClean(s.now()) {
			ids = append(ids, i.ID)
		}
	})
	return ids
}

// toldOf are the coordinator's messages to the operator on id.
func toldOf(t *testing.T, s Service, id string) (out []Update) {
	t.Helper()
	for _, u := range call(t, s, op, Request{Op: "updates", ID: id}).Updates {
		if u.Recipient == "operator" && u.Author == "coordinator" {
			out = append(out, u)
		}
	}
	return out
}

// A failed step is due again after a minute, the wait doubling to an hour with
// no end, and the operator hears of it once, at the tenth; a step that works
// starts the waits over.
func TestADropsCleanupWaitsLongerAfterEachFailure(t *testing.T) {
	t.Parallel()
	s, task, now := droppedTask(t)
	var waits []time.Duration
	for n := range 12 {
		if got := toClean(t, s); !slices.Equal(got, []string{task.ID}) {
			t.Fatalf("due before failure %d: %v", n+1, got)
		}
		c := record(t, s, task, DropProgress{Failure: "Host devbox does not answer."})
		waits = append(waits, c.Due.Sub(*now)/time.Minute)
		if told := toldOf(t, s, task.ID); len(told) != map[bool]int{true: 1}[n >= maxArchiveFailures-1] {
			t.Fatalf("after failure %d told %+v", n+1, told)
		}
		if got := toClean(t, s); len(got) != 0 {
			t.Fatalf("due at once after failure %d", n+1)
		}
		*now = c.Due
	}
	if want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 60, 60, 60, 60}; !slices.Equal(waits, want) {
		t.Errorf("waits %v, want %v", waits, want)
	}
	if c := record(t, s, task, DropProgress{Saved: "devbox"}); c.Failures != 0 || !c.Due.IsZero() || !slices.Equal(c.Saved, []string{"devbox"}) {
		t.Errorf("after a step that worked: %+v", c)
	}
}

// Once done, the cleanup is never due again, and what it left is told in one
// message; with nothing left, only the task's thread says so.
func TestADropsCleanupIsRecordedDoneOnce(t *testing.T) {
	t.Parallel()
	for _, left := range []string{"", "The worktree /wt/3 on host devbox was kept."} {
		s, task, _ := droppedTask(t)
		record(t, s, task, DropProgress{PRSettled: true, ClosedPR: "the PR"})
		record(t, s, task, DropProgress{Removed: "devbox", Left: left})
		for range 2 {
			if c := record(t, s, task, DropProgress{Done: true}); !c.Done || !c.PRSettled {
				t.Fatalf("cleanup %+v", c)
			}
		}
		if got := toClean(t, s); len(got) != 0 {
			t.Errorf("still due: %v", got)
		}
		told := toldOf(t, s, task.ID)
		if (len(told) == 1) != (left != "") || left != "" && !strings.Contains(told[0].Body, left) {
			t.Errorf("left %q: told %+v", left, told)
		}
		if n := kinds(t, s, task.ID, KindDropCleaned); len(n) != 1 {
			t.Errorf("%d cleaned updates", len(n))
		}
		if n := kinds(t, s, task.ID, KindDropPRClosed); len(n) != 1 {
			t.Errorf("%d PR updates", len(n))
		}
	}
}

// A step of a drop that a reopen ended records nothing, though the task was
// dropped again since.
func TestAStepOfAnEndedDropRecordsNothing(t *testing.T) {
	t.Parallel()
	s, task, now := droppedTask(t)
	call(t, s, op, Request{Op: "reopen", ID: task.ID})
	if got := toClean(t, s); len(got) != 0 {
		t.Fatalf("a reopened task is due: %v", got)
	}
	if err := s.RecordDropCleanup(task.ID, task.Dropped.At, DropProgress{Done: true}); err != nil || itemOf(t, s, task.ID).Dropped != nil {
		t.Fatalf("a reopened task took the step: %v", err)
	}
	if err := s.TellDropPush(task.ID, "lost"); err != nil || len(toldOf(t, s, task.ID)) != 0 {
		t.Fatalf("a reopened task's push was told: %v", err)
	}
	*now = now.Add(time.Hour)
	call(t, s, op, Request{Op: "drop", ID: task.ID})
	if c := record(t, s, task, DropProgress{Done: true}); c.Done {
		t.Error("the second drop took the first one's step")
	}
}
