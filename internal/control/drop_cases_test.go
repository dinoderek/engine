package control

import (
	"slices"
	"strings"
	"testing"
)

// dropCase puts a planned, running plan's task in one state. session is set
// when an execution of it is live; says is what the reply to a drop names.
type dropCase struct {
	set  func(t *testing.T, s Service, task Item) (session bool)
	says []string
}

func dropCases() map[string]dropCase {
	return map[string]dropCase{
		"todo": {set: func(*testing.T, Service, Item) bool { return false }},
		"running": {set: func(t *testing.T, s Service, task Item) bool {
			_, out := dispatch(t, s, task)
			launched(t, s, out.Attempt.ID)
			return true
		}, says: []string{"Stopped its session on devbox: once its branch is pushed, its PR is closed and its worktree removed."}},
		"needs-human": {set: func(t *testing.T, s Service, task Item) bool {
			worker, out := dispatch(t, s, task)
			launched(t, s, out.Attempt.ID)
			call(t, s, worker, Request{Op: "ask", ID: task.ID, Body: "Which way?"})
			return true
		}, says: []string{"Stopped its session", "Withdrew question "}},
		"queued": {set: func(t *testing.T, s Service, task Item) bool {
			queued(t, s, task)
			return true
		}, says: []string{"Stopped its session", "Withdrew its merge request."}},
		"turn-holding": {set: func(t *testing.T, s Service, task Item) bool {
			_, out := dispatch(t, s, task)
			launched(t, s, out.Attempt.ID)
			storeWrite(t, s, func(tx *Tx) {
				putFinal(tx, tx.item(task.Repo), Finalisation{Holder: &FinalTurn{Task: task.ID, Plan: task.Plan}})
			})
			return true
		}, says: []string{"Stopped its session", "Gave up its finalisation turn."}},
		"held": {set: func(t *testing.T, s Service, task Item) bool {
			_, out := dispatch(t, s, task)
			launched(t, s, out.Attempt.ID)
			call(t, s, op, Request{Op: "task-stop", ID: task.ID})
			return false
		}},
		"failed": {set: func(t *testing.T, s Service, task Item) bool {
			editItem(t, s.Store, task.ID, func(i *Item) { i.State = "failed" })
			return false
		}},
	}
}

// queued has task's session launched, in review, with its merge request in
// the queue.
func queued(t *testing.T, s Service, task Item) Actor {
	t.Helper()
	worker, out := dispatch(t, s, task)
	launched(t, s, out.Attempt.ID)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: out.Item.Version, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	return worker
}

// changeOf is what out says happened to id.
func changeOf(t *testing.T, out Response, id string) Change {
	t.Helper()
	i := slices.IndexFunc(out.Changes, func(c Change) bool { return c.Item == id })
	if i < 0 {
		t.Fatalf("no change of %s in %+v", id, out.Changes)
	}
	return out.Changes[i]
}

// wantLeft checks that a dropped task kept nothing in flight.
func wantLeft(t *testing.T, s Service, id string, session bool) {
	t.Helper()
	inTx(t, s, func(tx *Tx) {
		it := tx.item(id)
		if it.State != StateCancelled || it.Dropped == nil || it.Dropped.Pending {
			t.Errorf("%s after the drop: %+v, drop %+v", id, it, it.Dropped)
		}
		if _, queued := tx.QueueEntry(id); queued || inTurn(tx, it) {
			t.Errorf("%s kept its queue place or turn", id)
		}
		for u := range tx.OpenQuestions(0, id) {
			t.Errorf("%s keeps question %d", id, u.ID)
		}
		if at, ok := tx.Attempt(it.Attempt); ok && at.State != "ended" || session && at.Reason != EndStopped {
			t.Errorf("%s's attempt: %+v", id, at)
		}
	})
}

func wantNotes(t *testing.T, c Change, says []string) {
	t.Helper()
	for _, want := range says {
		if !strings.Contains(strings.Join(c.Notes, "\n"), want) {
			t.Errorf("%s's notes %q lack %q", c.Item, c.Notes, want)
		}
	}
}

func TestATaskInAnyStateIsDroppedAndReopened(t *testing.T) {
	t.Parallel()
	for name, tc := range dropCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, plan := repoPlan(t, s)
			task, waits := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
			editItem(t, s.Store, waits.ID, func(i *Item) { i.Depends = []string{task.ID} })
			approve(t, s, plan)
			runPlan(t, s, plan.ID)
			session := tc.set(t, s, task)
			before := itemOf(t, s, task.ID)

			// The name works as the ID does, and no version is needed.
			out := call(t, s, op, Request{Op: "drop", ID: before.Name, Body: "Not needed"})
			if out.Item == nil || out.Item.ID != task.ID || out.Item.Version <= before.Version {
				t.Fatalf("reply item %+v", out.Item)
			}
			c := changeOf(t, out, task.ID)
			if c.State != "dropped" || c.Name != before.Name {
				t.Errorf("change %+v", c)
			}
			wantNotes(t, c, append(tc.says, waits.ID+" waits on it, and stays waiting."))
			wantLeft(t, s, task.ID, session)
			wantDropped(t, s, before, session)
			wantReopened(t, s, before)
		})
	}
}

// wantDropped checks the record of a drop of before alone, and that its plan
// goes on.
func wantDropped(t *testing.T, s Service, before Item, session bool) {
	t.Helper()
	d := itemOf(t, s, before.ID).Dropped
	if d.State != before.State && !session || d.By != "operator" || d.Why != "Not needed" || d.Plan != "" {
		t.Errorf("drop record %+v, before %+v", d, before)
	}
	if p := itemOf(t, s, before.Plan); p.State != "approved" || !p.Coordinating {
		t.Errorf("the rest of the plan does not go on: %+v", p)
	}
	if p := refused(t, s, Request{Op: "drop", ID: before.ID}); p.Status != 409 || !strings.Contains(p.Message, "already dropped") {
		t.Errorf("a second drop: %+v", p)
	}
}

// wantReopened reopens the dropped task and checks that it goes on from the
// attempt that ran it, or is still held.
func wantReopened(t *testing.T, s Service, before Item) {
	t.Helper()
	back := changeOf(t, call(t, s, op, Request{Op: "reopen", ID: before.ID}), before.ID)
	got := itemOf(t, s, before.ID)
	if back.State != "reopened" || got.State != "todo" || got.Dropped != nil || got.Attempt != before.Attempt || got.Held != before.Held {
		t.Fatalf("reopened %+v as %+v", back, got)
	}
	if before.Held {
		wantNotes(t, back, []string{"engine task resume " + before.ID})
		return
	}
	if _, again := dispatch(t, s, got); again.Item.State != "running" {
		t.Errorf("the reopened task does not run: %+v", again.Item)
	}
}

func TestAPlanIsDroppedWithATaskInAnyStateAndReopenedWithIt(t *testing.T) {
	t.Parallel()
	for name, tc := range dropCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, plan := repoPlan(t, s)
			task, alone, done := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
			plan = approve(t, s, plan)
			runPlan(t, s, plan.ID)
			call(t, s, op, Request{Op: "drop", ID: alone.ID})
			complete(t, s, done.ID, "Built")
			session := tc.set(t, s, task)

			out := call(t, s, op, Request{Op: "drop", ID: plan.ID, Body: "Changed course"})
			wantNotes(t, changeOf(t, out, plan.ID), []string{"Dropped with it: " + task.ID + "."})
			wantNotes(t, changeOf(t, out, task.ID), tc.says)
			wantLeft(t, s, task.ID, session)
			if d := itemOf(t, s, task.ID).Dropped; d.Plan != plan.ID {
				t.Errorf("the task's record names no plan: %+v", d)
			}
			if p := itemOf(t, s, plan.ID); p.State != StateCancelled || p.Coordinating || p.Dropped.State != "approved" {
				t.Errorf("dropped plan %+v, record %+v", p, p.Dropped)
			}
			if p := refused(t, s, Request{Op: "reopen", ID: task.ID}); p.Status != 409 || !strings.Contains(p.Message, "reopen the plan") {
				t.Errorf("a task of a dropped plan reopened: %+v", p)
			}

			out = call(t, s, op, Request{Op: "reopen", ID: plan.ID})
			wantNotes(t, changeOf(t, out, plan.ID), []string{"Reopened with it: " + task.ID + ".", "engine run " + plan.ID})
			back := itemOf(t, s, plan.ID)
			if back.State != "approved" || back.ApprovedVersion != plan.ApprovedVersion || back.Coordinating || back.Dropped != nil {
				t.Errorf("reopened plan %+v", back)
			}
			for id, want := range map[string]string{task.ID: "todo", alone.ID: StateCancelled, done.ID: "done"} {
				if got := itemOf(t, s, id); got.State != want {
					t.Errorf("%s is %s after the plan's reopening, want %s", id, got.State, want)
				}
			}
		})
	}
}

func TestDroppingAPlanEndsItsPlannersSession(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, plan := repoPlan(t, s)
	plan = approve(t, s, plan)
	runPlan(t, s, plan.ID)
	planner, out := dispatch(t, s, plan)
	launched(t, s, out.Attempt.ID)
	call(t, s, planner, Request{Op: "ask", ID: plan.ID, Body: "One task or two?"})
	c := changeOf(t, call(t, s, op, Request{Op: "drop", ID: plan.ID}), plan.ID)
	wantNotes(t, c, []string{"Stopped its session on devbox", "Withdrew question "})
	at := attemptOf(t, s, out.Attempt.ID)
	if at.State != "ended" || at.Reason != EndStopped {
		t.Fatalf("the planner's attempt %+v", at)
	}
	reject(t, s, planner, Request{Op: "say", ID: plan.ID, Body: "still here"}, 403)
	inTx(t, s, func(tx *Tx) {
		left := tx.UncoordinatedLeft()
		if len(left) != 1 || left[0].ID != at.ID {
			t.Errorf("no pass releases the planner's window: %+v", left)
		}
	})
}

// A command that names several items changes all of them or none.
func TestSeveralItemsAreDroppedTogetherOrNotAtAll(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	one, two, done := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	other := approvedPlan(t, s, repo.ID, "Other")
	inOther := newTask(t, s, repo.ID, other.ID)
	approve(t, s, plan)
	_, live := dispatch(t, s, one)
	launched(t, s, live.Attempt.ID)
	complete(t, s, done.ID, "Built")

	before := mustSnapshot(t, s)
	for name, r := range map[string]struct {
		r      Request
		status int
		says   string
	}{
		"a done task":        {Request{Op: "drop", IDs: []string{one.ID, two.ID, done.ID}}, 409, done.ID + " is already done"},
		"an unknown item":    {Request{Op: "drop", IDs: []string{one.ID, "t999"}}, 404, "t999"},
		"a repository":       {Request{Op: "drop", IDs: []string{one.ID, repo.ID}}, 400, repo.ID},
		"a version of two":   {Request{Op: "drop", IDs: []string{one.ID, two.ID}, Version: 1}, 400, "one item"},
		"an old version":     {Request{Op: "drop", ID: one.ID, Version: 1}, 409, "version is "},
		"id and ids":         {Request{Op: "drop", ID: one.ID, IDs: []string{two.ID}}, 400, "not both"},
		"another operation":  {Request{Op: "task-stop", IDs: []string{one.ID, two.ID}}, 400, "several items"},
		"one is not dropped": {Request{Op: "reopen", IDs: []string{one.ID, two.ID}}, 409, "not dropped"},
	} {
		p := refused(t, s, r.r)
		if p.Status != r.status || !strings.Contains(p.Message, r.says) {
			t.Errorf("%s: HTTP %d %s, want %d naming %q", name, p.Status, p.Message, r.status, r.says)
		}
	}
	if after := mustSnapshot(t, s); fingerprint(after) != fingerprint(before) {
		t.Fatal("a refused command changed records")
	}

	out := call(t, s, op, Request{Op: "drop", IDs: []string{inOther.ID, two.Name, other.ID, two.ID}})
	if got := []string{out.Changes[0].Item, out.Changes[1].Item, out.Changes[2].Item}; len(out.Changes) != 3 || out.Item != nil ||
		!slices.Equal(got, []string{inOther.ID, other.ID, two.ID}) {
		t.Fatalf("changes %+v", out.Changes)
	}
	if d := itemOf(t, s, inOther.ID).Dropped; d.Plan != other.ID {
		t.Errorf("a task named with its plan goes with it: %+v", d)
	}
	call(t, s, op, Request{Op: "reopen", IDs: []string{two.ID, other.ID}})
	if got := itemOf(t, s, inOther.ID); got.State != "todo" {
		t.Errorf("reopened with its plan: %+v", got)
	}
}

// A one-shot's task and its managed plan always change together, by either.
func TestAOneShotChangesAsOne(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	task := *call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "Fix it", Word: "fix", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	for _, step := range []struct {
		op, by, state string
		hidden        bool
	}{
		{"drop", task.ID, StateCancelled, false}, {"reopen", task.Plan, "todo", false}, {"delete", task.Plan, StateCancelled, true}, {"restore", task.ID, "todo", false},
	} {
		call(t, s, op, Request{Op: step.op, ID: step.by})
		got, plan := itemOf(t, s, task.ID), itemOf(t, s, task.Plan)
		if got.State != step.state || (got.Deleted != nil) != step.hidden || (plan.Deleted != nil) != step.hidden || (plan.State == StateCancelled) != (step.state == StateCancelled) {
			t.Fatalf("after %s of %s: task %+v, plan %+v", step.op, step.by, got, plan)
		}
		if read := call(t, s, op, Request{Op: "get", ID: task.Plan}).Item; read.DisplayTask != task.ID {
			t.Errorf("after %s the plan shows task %q", step.op, read.DisplayTask)
		}
	}
}

// A one-shot stopped as its work merged has a done task and an open plan. It is
// not dropped, by either: a run finishes it.
func TestAOneShotWhoseWorkMergedIsNotDropped(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	task := *call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "Fix it", Word: "fix", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	call(t, s, op, Request{Op: "stop", ID: task.Plan})
	edit(t, s.Store, func(tx *Tx) {
		merged := tx.item(task.ID)
		merged.State = "done"
		tx.PutItem(merged)
	})
	for _, id := range []string{task.ID, task.Plan} {
		_, err := s.Execute(op, Request{Op: "drop", ID: id, Key: Secret()})
		if err == nil || !strings.Contains(err.Error(), "engine run "+task.Plan+" finishes it") {
			t.Errorf("a drop of %s: %v", id, err)
		}
	}
	if plan := itemOf(t, s, task.Plan); Closed(plan.State) {
		t.Errorf("the plan is %s", plan.State)
	}
}

func TestTheCoordinatorChangesNoWorkAndNoSessionRestoresIt(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	for _, id := range []string{w.running.ID, w.idle.ID} {
		for _, operation := range []string{"drop", "reopen", "restore", "cancel", "task-cancel"} {
			reject(t, w.s, coordinatorActor, Request{Op: operation, ID: id}, 403)
		}
		for _, a := range []Actor{w.worker, w.planner} {
			reject(t, w.s, a, Request{Op: "restore", ID: id}, 403)
		}
	}
	reject(t, w.s, op, Request{Op: "cancel", ID: w.idle.ID}, 400)
	reject(t, w.s, op, Request{Op: "task-cancel", ID: w.plan.ID}, 400)
}

// A plan dropped before drops were recorded reopens to its state then, with
// every task its drop took: no task could be dropped by itself.
func TestAPlanDroppedWithoutARecordReopens(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	call(t, s, op, Request{Op: "drop", ID: plan.ID})
	for _, id := range []string{plan.ID, task.ID} {
		editItem(t, s.Store, id, func(i *Item) { i.Dropped = nil })
	}
	call(t, s, op, Request{Op: "reopen", ID: plan.ID})
	if p, got := itemOf(t, s, plan.ID), itemOf(t, s, task.ID); p.State != "approved" || got.State != "todo" {
		t.Fatalf("reopened plan %+v, task %+v", p, got)
	}
}
