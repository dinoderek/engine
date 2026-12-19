package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCancellingAPlanCancelsItsUnfinishedTasksForGood(t *testing.T) {
	t.Parallel()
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

	if p := refused(t, s, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}); !strings.Contains(p.Message, "not dispatchable") {
		t.Errorf("dispatching a cancelled task: HTTP %d %s", p.Status, p.Message)
	}
	for name, r := range map[string]Request{
		"cancel again":    {Op: "cancel", ID: got.ID, Version: got.Version},
		"run":             {Op: "run", ID: got.ID},
		"edit the plan":   {Op: "edit", ID: got.ID, Version: got.Version, Item: Item{Title: "Back", Body: "Again"}},
		"edit its task":   {Op: "edit", ID: task.ID, Version: task.Version, Item: Item{Title: "Back", Body: "Again"}},
		"move its task":   {Op: "state", ID: task.ID, Version: task.Version, State: "running"},
		"fail its task":   {Op: "state", ID: task.ID, Version: task.Version, State: "failed"},
		"dispatch a task": {Op: "claim", ID: task.ID, Body: "devbox", State: "claude"},
		"stop the plan":   {Op: "stop", ID: got.ID},
	} {
		if p := refused(t, s, r); p.Status != 409 {
			t.Errorf("%s: HTTP %d %s, want 409", name, p.Status, p.Message)
		}
	}
	other := approvedPlan(t, s, repo.ID, "Other")
	for name, r := range map[string]Request{
		"a task in a cancelled plan":       {Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "More", Body: "## Outcome\nWorks"}},
		"a dependency on a cancelled task": {Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: other.ID, Title: "Later", Body: "## Outcome\nWorks", Depends: []string{task.ID}}},
		"a wait on a cancelled plan":       {Op: "run", ID: other.ID, Item: Item{After: []string{plan.ID}}},
	} {
		if p := refused(t, s, r); p.Status != 400 {
			t.Errorf("%s: HTTP %d %s, want 400", name, p.Status, p.Message)
		}
	}
}

func TestOnlyTheOperatorCancelsAPlanWithNothingUnderWayOrAsked(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
		"another plan's dependant on an integrated task": {func(tx *Tx, repo, task Item) {
			done := tx.item(task.ID)
			done.State, done.Integrated = "done", &TaskIntegration{}
			tx.PutItem(done)
			other := tx.NextID("p")
			tx.PutItem(Item{ID: other, Kind: "plan", Repo: repo.ID, Title: "Other", State: "prepare", Version: 1})
			tx.PutItem(Item{ID: tx.NextID("t"), Kind: "task", Repo: repo.ID, Plan: other, Title: "Later", State: "todo", Version: 1, Depends: []string{task.ID}})
		}, "depends on this plan"},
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
	t.Parallel()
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

func TestACancelledTasksTimelineEndsAtItsLastEvent(t *testing.T) {
	t.Parallel()
	ends := map[string]Timeline{}
	for _, state := range []string{"todo", StateCancelled} {
		s := service(t)
		task, _ := timelineFixture(t, s)
		edit(t, s.Store, func(tx *Tx) {
			item := tx.item(task.ID)
			item.State = state
			tx.PutItem(item)
		})
		s.Now = func() time.Time { return minute(10000) }
		ends[state] = *call(t, s, op, Request{Op: "timeline", ID: task.ID}).Timeline
	}
	open, cancelled := ends["todo"].Phases, ends[StateCancelled].Phases
	if last := open[len(open)-1]; !last.To.Equal(minute(10000)) {
		t.Fatalf("an unfinished task's timeline ends at %v, want the read time", last.To)
	}
	if last := cancelled[len(cancelled)-1]; !last.To.Before(minute(10000)) || last.Phase == PhaseGap {
		t.Fatalf("a cancelled task's timeline runs on to the read: %+v", last)
	}
}

func TestCancellingLeavesTheFinalisationWaitAndTellsAWaiterOnAnIntegratedTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	integrated := newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	w := approvedPlan(t, s, repo.ID, "Waiter")
	runPlan(t, s, w.ID, integrated.ID)
	storeWrite(t, s, func(tx *Tx) {
		putFinal(tx, tx.item(repo.ID), Finalisation{Waiting: []FinalTurn{{Task: task.ID, Plan: plan.ID}}})
		done := tx.item(integrated.ID)
		done.State, done.Integrated = "done", &TaskIntegration{}
		tx.PutItem(done)
	})
	call(t, s, op, Request{Op: "cancel", ID: plan.ID, Version: plan.Version})
	storeWrite(t, s, func(tx *Tx) {
		if f := Final(tx.item(repo.ID)); len(f.Waiting) != 0 {
			t.Errorf("the cancelled task still waits for the turn: %+v", f.Waiting)
		}
	})
	updates := call(t, s, op, Request{Op: "updates", ID: task.ID}).Updates
	if !slices.ContainsFunc(updates, func(u Update) bool { return u.Kind == KindFinalReleased }) {
		t.Fatalf("no release of the turn wait: %+v", updates)
	}
	startWaiting(t, s)
	notes := afterNotes(t, s, w.ID)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, integrated.ID+"'s plan "+plan.ID+" was cancelled") {
		t.Fatalf("notes: %+v", notes)
	}
}

func TestACancelledTasksVanishedAttemptIsNoLongerDispatchedAgain(t *testing.T) {
	t.Parallel()
	tx := blank(t)
	for _, state := range []string{"in-review", StateCancelled} {
		tx.PutItem(Item{ID: "t1", Kind: "task", Repo: "r1", State: state, Attempt: "a1"})
		tx.PutAttempt(Attempt{ID: "a1", Item: "t1", State: "ended", Reason: EndVanished})
		if got, want := Vanished(tx, tx.item("t1")), state != StateCancelled; got != want {
			t.Errorf("a %s task's vanished attempt: Vanished %t, want %t", state, got, want)
		}
	}
}

func TestOnlyANewDirectDependencyOnWorkThatCanNeverBeDoneIsRefused(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	cancelledTask := newTask(t, s, repo.ID, plan.ID)
	done := taskAfter(t, s, repo.ID, plan.ID, cancelledTask.ID)
	integrated := newTask(t, s, repo.ID, plan.ID)
	other := approvedPlan(t, s, repo.ID, "Other")
	keeper := taskAfter(t, s, repo.ID, other.ID, cancelledTask.ID)
	storeWrite(t, s, func(tx *Tx) {
		for id, in := range map[string]*TaskIntegration{done.ID: nil, integrated.ID: {}, keeper.ID: nil} {
			it := tx.item(id)
			it.State, it.Integrated = "done", in
			tx.PutItem(it)
		}
	})
	plan = itemOf(t, s, plan.ID)
	call(t, s, op, Request{Op: "cancel", ID: plan.ID, Version: plan.Version})

	// A done dependency whose own dependency was cancelled blocks nothing.
	through := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: other.ID, Title: "Through", Body: "## Outcome\nWorks", Depends: []string{done.ID}}}).Item
	call(t, s, op, Request{Op: "edit", ID: through.ID, Version: through.Version, Item: Item{Title: "Through, edited", Body: "## Outcome\nWorks", Depends: []string{done.ID}}})
	// A dependency kept from before the cancel is the operator's earlier choice.
	keeper = itemOf(t, s, keeper.ID)
	call(t, s, op, Request{Op: "edit", ID: keeper.ID, Version: keeper.Version, Item: Item{Title: "Kept", Body: "## Outcome\nWorks", Depends: keeper.Depends}})

	for name, r := range map[string]Request{
		"a new dependency on a cancelled task":         {Op: "edit", ID: through.ID, Version: through.Version + 1, Item: Item{Title: "T", Body: "B", Depends: []string{done.ID, cancelledTask.ID}}},
		"a new dependency on an integrated task":       {Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: other.ID, Title: "Later", Body: "## Outcome\nWorks", Depends: []string{integrated.ID}}},
		"a wait on a cancelled plan's integrated task": {Op: "run", ID: other.ID, Item: Item{After: []string{integrated.ID}}},
	} {
		if p := refused(t, s, r); p.Status != 400 || !strings.Contains(p.Message, "can never be done") {
			t.Errorf("%s: HTTP %d %s", name, p.Status, p.Message)
		}
	}
}

func TestACancelledTasksSessionWorkIsDone(t *testing.T) {
	t.Parallel()
	if !workDone(Item{Kind: "task", State: StateCancelled}) || workDone(Item{Kind: "task", State: "todo"}) {
		t.Fatal("a cancelled task's session still has work, or a todo one has none")
	}
}

func TestACancelledPlansDeliveryIsFixed(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, _ := repoPlanIn(t, s, repo.ID)
	storeWrite(t, s, func(tx *Tx) {
		p.State = StateCancelled
		tx.PutItem(p)
	})
	if c := previewMode(t, s, p); !strings.Contains(strings.Join(c.Blockers, " "), "fixed after") {
		t.Fatalf("a cancelled plan's conversion: %+v", c)
	}
}
