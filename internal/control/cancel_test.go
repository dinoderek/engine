package control

import (
	"slices"
	"strings"
	"testing"
)

func TestCancellingAPlanCancelsItsUnfinishedTasksForGood(t *testing.T) {
	s := service(t)
	repo, plan := repoPlan(t, s)
	open := newTask(t, s, repo.ID, plan.ID)
	merged := newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	plan = *call(t, s, op, Request{Op: "run", ID: plan.ID}).Item
	merged = *call(t, s, op, Request{Op: "complete-external", ID: merged.ID, Version: merged.Version, Item: Item{PR: externalPR(repo.Slug)}}).Item

	reject(t, s, op, Request{Op: "cancel", ID: plan.ID, Version: plan.Version - 1}, 409)
	got := *call(t, s, op, Request{Op: "cancel", ID: plan.ID, Version: plan.Version}).Item
	if got.State != StateCancelled || got.Coordinating || got.Version != plan.Version+1 {
		t.Fatalf("cancelled plan: %+v", got)
	}
	if read := itemOf(t, s, plan.ID); read.Status != StateCancelled {
		t.Fatalf("a cancelled plan's status is %q", read.Status)
	}
	task := itemOf(t, s, open.ID)
	if task.State != StateCancelled || task.Version != open.Version+1 {
		t.Fatalf("its open task: %+v", task)
	}
	if done := itemOf(t, s, merged.ID); done.State != "done" || done.Version != merged.Version {
		t.Fatalf("its done task changed: %+v", done)
	}
	updates := call(t, s, op, Request{Op: "updates", ID: task.ID}).Updates
	if last := updates[len(updates)-1]; last.Kind != "cancel" || !strings.Contains(last.Body, plan.ID+" was cancelled") {
		t.Fatalf("the task's update: %+v", last)
	}

	for name, r := range map[string]Request{
		"cancel again":    {Op: "cancel", ID: got.ID, Version: got.Version},
		"run":             {Op: "run", ID: got.ID},
		"edit the plan":   {Op: "edit", ID: got.ID, Version: got.Version, Item: Item{Title: "Back", Body: "Again"}},
		"edit its task":   {Op: "edit", ID: task.ID, Version: task.Version, Item: Item{Title: "Back", Body: "Again"}},
		"move its task":   {Op: "state", ID: task.ID, Version: task.Version, State: "running"},
		"fail its task":   {Op: "state", ID: task.ID, Version: task.Version, State: "failed"},
		"dispatch a task": {Op: "claim", ID: task.ID, Body: "devbox", State: "claude"},
	} {
		if p := refused(t, s, r); p.Status != 409 {
			t.Errorf("%s: HTTP %d %s, want 409", name, p.Status, p.Message)
		}
	}
	if p := refused(t, s, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "More", Body: "## Outcome\nWorks"}}); p.Status != 400 {
		t.Errorf("a task in a cancelled plan: HTTP %d %s", p.Status, p.Message)
	}
}

func TestOnlyTheOperatorCancelsAPlanWithNothingUnderWayOrAsked(t *testing.T) {
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	if p := refused(t, s, Request{Op: "cancel", ID: task.ID, Version: task.Version}); p.Status != 400 {
		t.Errorf("cancelling a task: HTTP %d", p.Status)
	}
	reject(t, s, op, Request{Op: "cancel", ID: "p999", Version: 1}, 404)

	question := call(t, s, op, Request{Op: "ask", ID: plan.ID, Body: "Which way?"}).Updates[0].ID
	if p := refused(t, s, Request{Op: "cancel", ID: plan.ID, Version: plan.Version}); p.Status != 409 || !strings.Contains(p.Message, "question") {
		t.Errorf("cancelling with a question open: HTTP %d %s", p.Status, p.Message)
	}
	call(t, s, op, Request{Op: "resolve", ReplyTo: question, Body: "This way"})

	worker, _ := dispatch(t, s, task)
	reject(t, s, worker, Request{Op: "cancel", ID: plan.ID, Version: plan.Version}, 403)
	if p := refused(t, s, Request{Op: "cancel", ID: plan.ID, Version: plan.Version}); p.Status != 409 || !strings.Contains(p.Message, "under way") {
		t.Errorf("cancelling with an execution under way: HTTP %d %s", p.Status, p.Message)
	}
}

func TestAPlanWaitingOnACancelledPlanIsToldItWillNotStart(t *testing.T) {
	s := service(t)
	repo, _ := repoPlan(t, s)
	dropped := approvedPlan(t, s, repo.ID, "Dropped")
	w := approvedPlan(t, s, repo.ID, "Waiter")
	runPlan(t, s, w.ID, dropped.ID)
	call(t, s, op, Request{Op: "cancel", ID: dropped.ID, Version: dropped.Version})
	if got := startWaiting(t, s); len(got) != 0 {
		t.Fatalf("started %v on a cancelled plan", got)
	}
	notes := afterNotes(t, s, w.ID)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, dropped.ID+" was cancelled") {
		t.Fatalf("notes: %+v", notes)
	}
}

// storeWrite applies fn to s's records, as a coordinator or earlier request
// would have left them.
func storeWrite(t *testing.T, s Service, fn func(*Tx)) {
	t.Helper()
	if err := s.Store.Write(t.Context(), func(tx *Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestCancelRefusesAMergingHeadATurnHolderAndAnotherPlansDependant(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(tx *Tx, repo, task Item)
		want string
	}{
		"a head being merged": {func(tx *Tx, repo, task Item) {
			tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: repo.ID, Request: 1, Phase: QueueCheck})
		}, "being merged"},
		"the finalisation turn's holder": {func(tx *Tx, repo, task Item) {
			putFinal(tx, repo, Finalisation{Holder: &FinalTurn{Task: task.ID}})
		}, "finalisation turn"},
		"another plan's open dependant": {func(tx *Tx, repo, task Item) {
			other := tx.NextID("p")
			tx.PutItem(Item{ID: other, Kind: "plan", Repo: repo.ID, Title: "Other", State: "prepare", Version: 1})
			tx.PutItem(Item{ID: tx.NextID("t"), Kind: "task", Repo: repo.ID, Plan: other, Title: "Later", State: "todo", Version: 1, Depends: []string{task.ID}})
		}, "depends on this plan"},
	} {
		t.Run(name, func(t *testing.T) {
			s := service(t)
			repo, plan := repoPlan(t, s)
			task := newTask(t, s, repo.ID, plan.ID)
			plan = approve(t, s, plan)
			storeWrite(t, s, func(tx *Tx) { tc.set(tx, tx.item(repo.ID), task) })
			if p := refused(t, s, Request{Op: "cancel", ID: plan.ID, Version: plan.Version}); p.Status != 409 || !strings.Contains(p.Message, tc.want) {
				t.Fatalf("HTTP %d %s, want 409 naming %q", p.Status, p.Message, tc.want)
			}
		})
	}
}

func TestCancellingGivesUpQueuePlacesAndEndsTheCancelledPlansOwnWait(t *testing.T) {
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	other := approvedPlan(t, s, repo.ID, "Other")
	plan = approve(t, s, plan)
	plan = runPlan(t, s, plan.ID, other.ID)
	storeWrite(t, s, func(tx *Tx) {
		tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: repo.ID, Request: 1, Phase: QueueWaiting})
		p := tx.item(plan.ID)
		p.AfterNotice = "stuck"
		tx.PutItem(p)
	})
	got := *call(t, s, op, Request{Op: "cancel", ID: plan.ID, Version: plan.Version}).Item
	if got.After != nil || got.AfterNotice != "" || got.Coordinating {
		t.Fatalf("the cancelled plan still waits: %+v", got)
	}
	storeWrite(t, s, func(tx *Tx) {
		if _, queued := tx.QueueEntry(task.ID); queued {
			t.Error("the cancelled task kept its merge queue place")
		}
	})
	updates := call(t, s, op, Request{Op: "updates", ID: task.ID}).Updates
	if !slices.ContainsFunc(updates, func(u Update) bool { return u.Kind == MergeWithdrawn }) {
		t.Fatalf("no withdrawal on the task: %+v", updates)
	}
	cancelled := itemOf(t, s, task.ID)
	for name, r := range map[string]Request{
		"resume":   {Op: "task-resume", ID: task.ID},
		"move":     {Op: "task-move", ID: task.ID, Move: &MoveRequest{}},
		"priority": {Op: "priority", ID: task.ID, Version: cancelled.Version, Item: Item{Priority: "P0"}},
	} {
		if p := refused(t, s, r); p.Status != 409 || !strings.Contains(p.Message, "cancelled") {
			t.Errorf("%s of a cancelled task: HTTP %d %s", name, p.Status, p.Message)
		}
	}
}
