package control

import (
	"reflect"
	"strings"
	"testing"
)

func TestARestoreBringsBackTheStateBeforeTheDelete(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	open, dropped, removed := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	call(t, s, op, Request{Op: "drop", ID: dropped.ID, Body: "Not now"})
	call(t, s, op, Request{Op: "delete", ID: removed.ID})
	listed := func() []string { return idsOf(call(t, s, op, Request{Op: "list", State: "task", ID: plan.ID}).Items) }
	if got := listed(); !reflect.DeepEqual(got, []string{open.ID, dropped.ID}) {
		t.Fatalf("tasks %v", got)
	}
	ids := []string{plan.ID, open.ID, dropped.ID, removed.ID}
	before := map[string]Item{}
	for _, id := range ids {
		before[id] = itemOf(t, s, id)
	}

	out := call(t, s, op, Request{Op: "delete", ID: plan.ID, Body: "A mistake"})
	if c := changeOf(t, out, plan.ID); c.State != "deleted" || out.Item.Deleted == nil {
		t.Fatalf("change %+v, item %+v", c, out.Item)
	}
	if got := call(t, s, op, Request{Op: "list", State: "plan"}).Items; len(got) != 0 {
		t.Fatalf("a deleted plan is listed: %v", idsOf(got))
	}
	if got := itemOf(t, s, plan.ID); got.Deleted.By != "operator" || got.Deleted.Why != "A mistake" || got.State != StateCancelled {
		t.Fatalf("a read of the plan's ID: %+v", got)
	}
	for _, r := range []Request{{Op: "delete", ID: plan.ID}, {Op: "reopen", ID: plan.ID}, {Op: "drop", ID: plan.ID}, {Op: "run", ID: plan.ID}, {Op: "restore", ID: open.ID}} {
		if p := refused(t, s, r); p.Status != 409 || !strings.Contains(p.Message, "deleted") && r.Op != "run" {
			t.Errorf("%s of %s: %+v", r.Op, r.ID, p)
		}
	}

	wantNotes(t, changeOf(t, call(t, s, op, Request{Op: "restore", ID: plan.ID}), plan.ID), []string{"Restored with it: " + open.ID + ", " + dropped.ID + "."})
	for _, id := range ids {
		got, want := itemOf(t, s, id), before[id]
		got.Version, want.Version = 0, 0
		if fingerprint(got) != fingerprint(want) {
			t.Errorf("%s after the restore:\n got %+v\nwant %+v", id, got, want)
		}
	}
	c := changeOf(t, call(t, s, op, Request{Op: "delete", ID: dropped.ID}), dropped.ID)
	if c.State != "deleted" {
		t.Fatalf("change %+v", c)
	}
	wantNotes(t, changeOf(t, call(t, s, op, Request{Op: "restore", ID: dropped.ID}), dropped.ID), []string{"stays dropped"})
	reject(t, s, op, Request{Op: "restore", ID: dropped.ID}, 409)
}

// A deleted task whose plan was dropped meanwhile comes back dropped, and its
// plan's reopening brings it on.
func TestATaskRestoredIntoADroppedPlanReturnsWithIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	call(t, s, op, Request{Op: "delete", ID: task.ID})
	call(t, s, op, Request{Op: "drop", ID: plan.ID})
	wantNotes(t, changeOf(t, call(t, s, op, Request{Op: "restore", ID: task.ID}), task.ID), []string{"It stays dropped: "})
	call(t, s, op, Request{Op: "reopen", ID: plan.ID})
	if got := itemOf(t, s, task.ID); got.State != "todo" {
		t.Fatalf("reopened with its plan: %+v", got)
	}
}

func TestMergedAndIntegratedWorkIsNotDeleted(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	merged, open := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	complete(t, s, merged.ID, "Built")
	d := newDelivering(t)
	d.land(t, d.review(t, d.one), d.one, evidence('a', 'b'))
	for id, on := range map[string]Service{merged.ID: s, plan.ID: s, d.one.ID: d.s, d.plan.ID: d.s} {
		if p := refused(t, on, Request{Op: "delete", ID: id}); p.Status != 409 || !strings.Contains(p.Message, "merged work") {
			t.Errorf("deleting %s: %+v", id, p)
		}
	}
	reject(t, s, op, Request{Op: "delete", IDs: []string{open.ID, merged.ID}}, 409)
	if got := itemOf(t, s, open.ID); got.Deleted != nil || got.State != "todo" {
		t.Errorf("a refused delete changed %+v", got)
	}
}

// A task still open may have a commit on its plan's branch, after a sync. The
// history a delivery needs runs through it, so it is dropped and not deleted,
// and the plan still delivers.
func TestATaskWithACommitOnTheBranchIsDroppedNotDeleted(t *testing.T) {
	t.Parallel()
	for _, final := range []bool{false, true} {
		d := newDelivering(t)
		target, last := d.two, d.acc
		if final {
			target = d.acc
			d.land(t, d.review(t, d.one), d.one, evidence('a', 'b'))
			d.land(t, d.review(t, d.two), d.two, evidence('b', 'c'))
			d.land(t, d.review(t, d.acc), d.acc, taskSync('c', 'd'))
		} else {
			d.land(t, d.review(t, d.two), d.two, taskSync('a', 'b'))
			d.land(t, d.review(t, d.one), d.one, evidence('b', 'd'))
		}
		for _, id := range []string{target.ID, d.plan.ID} {
			if p := refused(t, d.s, Request{Op: "delete", ID: id}); p.Status != 409 || !strings.Contains(p.Message, "drop") {
				t.Errorf("deleting %s: %+v", id, p)
			}
		}
		launched(t, d.s, d.item(t, target.ID).Attempt)
		call(t, d.s, op, Request{Op: "drop", ID: target.ID})
		if final {
			last = taskAfter(t, d.s, d.repo.ID, d.plan.ID, d.one.ID, d.two.ID)
		} else {
			last = *call(t, d.s, op, Request{Op: "edit", ID: d.acc.ID, Set: []string{"depends"}, Item: Item{Depends: []string{d.one.ID}}}).Item
		}
		a, _ := dispatch(t, d.s, last)
		call(t, d.s, a, finalTurn(last.ID))
		d.inReview(t, a, last.ID)
		req := call(t, d.s, a, finalRequest(last.ID, 'd', fullGate('d'))).Updates[0]
		if err := d.s.RecordDelivered(last.ID, req.ID, sha('d'), sha('8'), nil); err != nil {
			t.Fatal(err)
		}
		if plan := d.item(t, d.plan.ID); plan.State != "done" || plan.Delivered == nil {
			t.Errorf("the plan %+v", plan)
		}
	}
}

// A task restored while the final task integrates stays dropped, and changes
// nothing for the final task, which still delivers.
func TestARestoreLeavesAnIntegratingFinalTaskToDeliver(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	call(t, d.s, op, Request{Op: "delete", ID: d.two.ID})
	call(t, d.s, op, Request{Op: "edit", ID: d.acc.ID, Set: []string{"depends"}, Item: Item{Depends: []string{d.one.ID}}})
	d.land(t, d.review(t, d.one), d.one, evidence('a', 'b'))
	a := d.review(t, d.acc)
	ev := fullGate('c')
	ev.Base = sha('b')
	req := call(t, d.s, a, integrate(d.acc.ID, ev)).Updates[0]
	back := changeOf(t, call(t, d.s, op, Request{Op: "restore", ID: d.two.ID}), d.two.ID)
	wantNotes(t, back, []string{"It stays dropped: "})
	if two := d.item(t, d.two.ID); two.State != StateCancelled || two.Dropped.Plan != "" {
		t.Errorf("the restored task %+v", two)
	}
	// A reopened plan may leave a task dropped that had gone with it.
	storeWrite(t, d.s, func(tx *Tx) {
		two := tx.item(d.two.ID)
		two.Dropped.Plan = d.plan.ID
		tx.PutItem(two)
	})
	if err := d.s.RecordIntegrated(d.acc.ID, req.ID, sha('b'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.acc.ID); got.State != "in-review" || got.Integrated != nil {
		t.Fatalf("the final task %+v", got)
	}
	call(t, d.s, a, finalTurn(d.acc.ID))
	if got := d.holder(t); got != d.acc.ID {
		t.Errorf("the turn is %q's", got)
	}
}

// While a task is deleted, its plan may come to be waited on by the very work
// the task waits on. Opening it would then close a cycle, so it stays dropped.
func TestARestoreOrReopenThatClosesACycleLeavesTheTaskDropped(t *testing.T) {
	t.Parallel()
	for _, withPlan := range []bool{false, true} {
		s := service(t)
		repo, p := repoPlan(t, s)
		q := newPlan(t, s, repo.ID, "")
		far := newTask(t, s, repo.ID, q.ID)
		newTask(t, s, repo.ID, p.ID)
		a := taskAfter(t, s, repo.ID, p.ID, far.ID)
		approve(t, s, p)
		approve(t, s, q)
		wait := Request{Op: "run", ID: q.ID, Item: Item{After: []string{p.ID}}}
		if got := refused(t, s, wait); !strings.Contains(got.Message, "cycle") && !strings.Contains(got.Message, "waits") {
			t.Fatalf("a cycle: %+v", got)
		}
		call(t, s, op, Request{Op: "delete", ID: a.ID})
		call(t, s, op, wait)
		var c Change
		if withPlan {
			call(t, s, op, Request{Op: "drop", ID: p.ID})
			call(t, s, op, Request{Op: "restore", ID: a.ID})
			c = changeOf(t, call(t, s, op, Request{Op: "reopen", ID: p.ID}), p.ID)
			wantNotes(t, c, []string{a.ID + " stays dropped: "})
		} else {
			c = changeOf(t, call(t, s, op, Request{Op: "restore", ID: a.ID}), a.ID)
		}
		wantNotes(t, c, []string{"stays dropped: ", "cycle"})
		if got := itemOf(t, s, a.ID); got.State != StateCancelled || got.Deleted != nil {
			t.Errorf("the restored task %+v", got)
		}
		if got := refused(t, s, Request{Op: "reopen", ID: a.ID}); got.Status != 409 || !strings.Contains(got.Message, "cycle") {
			t.Errorf("reopened: %+v", got)
		}
	}
}

// A session deletes nothing, but for a planner's own card that never ran.
func TestAPlannerDeletesOnlyItsOwnUndispatchedCards(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	other := approvedPlan(t, w.s, w.repo.ID, "Other")
	foreign := newTask(t, w.s, w.repo.ID, other.ID)
	stopped := newTask(t, w.s, w.repo.ID, w.plan.ID)
	_, ran := dispatch(t, w.s, stopped)
	launched(t, w.s, ran.Attempt.ID)
	call(t, w.s, op, Request{Op: "task-stop", ID: stopped.ID})
	call(t, w.s, op, Request{Op: "task-resume", ID: stopped.ID})
	for name, c := range map[string]struct {
		a  Actor
		id string
	}{
		"a worker, its own task":        {w.worker, w.running.ID},
		"a worker, another task":        {w.worker, w.idle.ID},
		"the coordinator":               {coordinatorActor, w.idle.ID},
		"a planner, its plan":           {w.planner, w.plan.ID},
		"a planner, a running task":     {w.planner, w.running.ID},
		"a planner, a task that ran":    {w.planner, stopped.ID},
		"a planner, another plan's one": {w.planner, foreign.ID},
	} {
		if _, err := w.s.Execute(c.a, Request{Op: "delete", ID: c.id, Key: Secret()}); err == nil || !strings.Contains(err.Error(), "only the operator deletes") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := call(t, w.s, w.planner, Request{Op: "delete", ID: w.idle.ID, Body: "Split differently"}); got.Item.Deleted == nil {
		t.Fatalf("the planner's own card: %+v", got.Item)
	}
	reject(t, w.s, w.planner, Request{Op: "restore", ID: w.idle.ID}, 403)
}
