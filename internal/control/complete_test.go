package control

import (
	"strings"
	"testing"
)

func TestAPlanInTaskDeliveryFinishesWithoutItsDroppedTasks(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	built, extra := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	done := func() Request {
		return Request{Op: "state", ID: plan.ID, Version: itemOf(t, s, plan.ID).Version, State: "done"}
	}
	call(t, s, op, Request{Op: "state", ID: plan.ID, Version: itemOf(t, s, plan.ID).Version, State: "planned"})

	out := call(t, s, op, Request{Op: "drop", IDs: []string{built.ID, extra.ID}})
	wantNotes(t, changeOf(t, out, built.ID), []string{plan.ID + " has every task dropped"})
	reject(t, s, op, done(), 409)
	call(t, s, op, Request{Op: "reopen", ID: built.ID})
	reject(t, s, op, done(), 409)
	complete(t, s, built.ID, "Built")
	if got := call(t, s, op, done()).Item; got.State != "done" {
		t.Fatalf("the plan is %s", got.State)
	}
	if p := refused(t, s, Request{Op: "reopen", ID: extra.ID}); p.Status != 409 || !strings.Contains(p.Message, "is done") {
		t.Errorf("a task of a done plan reopened: %+v", p)
	}
}

func TestAPlanInPlanDeliveryDeliversWithoutItsDroppedTasks(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	c := changeOf(t, call(t, d.s, op, Request{Op: "drop", ID: d.two.ID}), d.two.ID)
	wantNotes(t, c, []string{d.acc.ID + " waits on it, and stays waiting."})
	call(t, d.s, op, Request{Op: "edit", ID: d.acc.ID, Set: []string{"depends"}, Item: Item{Depends: []string{d.one.ID}}})
	a := d.review(t, d.one)
	d.land(t, a, d.one, evidence('a', 'b'))
	final, _ := dispatch(t, d.s, d.acc)
	call(t, d.s, final, finalTurn(d.acc.ID))
	d.inReview(t, final, d.acc.ID)
	req := call(t, d.s, final, finalRequest(d.acc.ID, 'b', fullGate('b'))).Updates[0]
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('b'), sha('8'), nil); err != nil {
		t.Fatal(err)
	}
	if plan := d.item(t, d.plan.ID); plan.State != "done" || plan.Delivered == nil {
		t.Fatalf("the plan %+v", plan)
	}
}

// Dropping the final task holds only the delivery: the other tasks go on, and
// the operator is told what the plan lacks.
func TestDroppingTheFinalTaskHoldsOnlyTheDelivery(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	c := changeOf(t, call(t, d.s, op, Request{Op: "drop", ID: d.acc.ID}), d.acc.ID)
	wantNotes(t, c, []string{d.plan.ID + " has no single final task, so its delivery waits: 2 tasks are terminal"})
	d.land(t, d.review(t, d.one), d.one, evidence('a', 'b'))
	d.land(t, d.review(t, d.two), d.two, evidence('b', 'c'))
	if plan := d.item(t, d.plan.ID); plan.State != "planned" || !plan.Coordinating {
		t.Fatalf("the plan %+v", plan)
	}
	// Even one integrated task left is no final task.
	var gap string
	inTx(t, d.s, func(tx *Tx) {
		tasks := []Item{tx.item(d.one.ID), tx.item(d.acc.ID)}
		gap = planGap(tx.item(d.plan.ID), tasks)
	})
	if !strings.Contains(gap, "every task left is integrated") {
		t.Errorf("gap %q", gap)
	}
	pending := call(t, d.s, op, Request{Op: "summary"}).Summary.Pending
	if len(pending) != 1 || !strings.Contains(strings.Join(pending[0].Waiting, "\n"), "no single final task") {
		t.Errorf("the summary does not say what the delivery waits for: %+v", pending)
	}
	back := call(t, d.s, op, Request{Op: "reopen", ID: d.acc.ID})
	if notes := changeOf(t, back, d.acc.ID).Notes; len(notes) != 0 {
		t.Errorf("reopened with %q", notes)
	}
	// The operator may instead add a new final task.
	call(t, d.s, op, Request{Op: "drop", ID: d.acc.ID})
	if added := taskAfter(t, d.s, d.repo.ID, d.plan.ID, d.one.ID, d.two.ID); added.State != "todo" {
		t.Errorf("added %+v", added)
	}
	inTx(t, d.s, func(tx *Tx) { gap = planGap(tx.item(d.plan.ID), tx.ItemsOfPlan(d.plan.ID)) })
	if gap != "" {
		t.Errorf("after a new final task: %q", gap)
	}
}

func TestATaskIsNotReopenedWhileTheFinalTaskDelivers(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	call(t, d.s, op, Request{Op: "drop", ID: d.two.ID})
	storeWrite(t, d.s, func(tx *Tx) {
		putFinal(tx, tx.item(d.repo.ID), Finalisation{Holder: &FinalTurn{Task: d.acc.ID, Plan: d.plan.ID}})
	})
	if p := refused(t, d.s, Request{Op: "reopen", ID: d.two.ID}); p.Status != 409 || !strings.Contains(p.Message, "engine task stop "+d.acc.ID) {
		t.Fatalf("reopened while %s delivers: %+v", d.acc.ID, p)
	}
}

// Setting a plan planned, and a session's edits, still need the final task.
func TestAPlanStillNeedsOneFinalTaskToBePlanned(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	taskAfter(t, s, repo.ID, plan.ID)
	extra := taskAfter(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	planned := Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}
	reject(t, s, op, planned, 409)
	call(t, s, op, Request{Op: "drop", ID: extra.ID})
	if got := call(t, s, op, planned).Item; got.State != "planned" {
		t.Fatalf("a dropped task still counts as terminal: %+v", got)
	}
}

// Dropping the final task of a chain makes the task before it the final one:
// the reply says so, and its session is told, whether or not it has requested
// its integration, which then does not finish it. A reopen hands that back.
func TestDroppingAChainsFinalTaskTellsTheNewOne(t *testing.T) {
	t.Parallel()
	for _, queued := range []bool{false, true} {
		s := service(t)
		d := &delivering{s: s, repo: gatedRepo(t, s, DeliveryPlan)}
		d.plan = newPlan(t, s, d.repo.ID, "")
		d.one = taskAfter(t, s, d.repo.ID, d.plan.ID)
		d.two = taskAfter(t, s, d.repo.ID, d.plan.ID, d.one.ID)
		d.acc = taskAfter(t, s, d.repo.ID, d.plan.ID, d.two.ID)
		d.plan = approve(t, s, d.plan)
		call(t, s, op, Request{Op: "state", ID: d.plan.ID, Version: d.plan.Version, State: "planned"})
		call(t, s, op, Request{Op: "run", ID: d.plan.ID})
		if err := s.RecordBranch(d.plan.ID, sha('a'), sha('a')); err != nil {
			t.Fatal(err)
		}
		d.land(t, d.review(t, d.one), d.one, evidence('a', 'b'))
		a := d.review(t, d.two)
		var req Update
		if queued {
			req = call(t, s, a, integrate(d.two.ID, evidence('b', 'c'))).Updates[0]
		}
		c := changeOf(t, call(t, s, op, Request{Op: "drop", ID: d.acc.ID}), d.acc.ID)
		wantNotes(t, c, []string{d.two.ID + " is now the final task of " + d.plan.ID})
		wantEdited(t, s, d.two.ID, "Now the final task of "+d.plan.ID)
		if queued {
			if err := s.RecordIntegrated(d.two.ID, req.ID, sha('b'), "pushed"); err != nil {
				t.Fatal(err)
			}
		} else {
			reject(t, s, a, integrate(d.two.ID, evidence('b', 'c')), 409)
		}
		if got := d.item(t, d.two.ID); got.State != "in-review" {
			t.Errorf("the new final task is %s", got.State)
		}
		back := changeOf(t, call(t, s, op, Request{Op: "reopen", ID: d.acc.ID}), d.acc.ID)
		if len(back.Notes) != 0 {
			t.Errorf("reopened with %q", back.Notes)
		}
		wantEdited(t, s, d.two.ID, "No longer the final task of "+d.plan.ID)
	}
}

// An operator's edit that gives a plan a final task again tells that task.
func TestAnEditThatMakesAFinalTaskTellsIt(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.review(t, d.two)
	call(t, d.s, op, Request{Op: "drop", ID: d.acc.ID})
	edit := func(depends ...string) string {
		return call(t, d.s, op, Request{Op: "edit", ID: d.two.ID, Set: []string{"depends"}, Item: Item{Depends: depends}}).Next
	}
	if next := edit(d.one.ID); !strings.Contains(next, d.two.ID+" is now the final task of "+d.plan.ID) {
		t.Errorf("the edit replied %q", next)
	}
	wantEdited(t, d.s, d.two.ID, "Now the final task of "+d.plan.ID)
	if next := edit(); !strings.Contains(next, "no single final task") {
		t.Errorf("the edit back replied %q", next)
	}
}

// wantEdited checks that id's newest edit, which wakes its session, says text.
func wantEdited(t *testing.T, s Service, id, text string) {
	t.Helper()
	inTx(t, s, func(tx *Tx) {
		if u, ok := tx.LatestUpdate(id, "edited"); !ok || !strings.HasPrefix(u.Body, text) {
			t.Errorf("%s was told %q, want %q", id, u.Body, text)
		}
	})
}

// A planned plan whose tasks are all deleted cannot finish, in either mode.
func TestAPlanWithEveryTaskDeletedSaysSo(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{DeliveryTask, DeliveryPlan} {
		s := service(t)
		repo, plan := repoPlan(t, s)
		if mode == DeliveryPlan {
			s = service(t)
			repo = gatedRepo(t, s, mode)
			plan = newPlan(t, s, repo.ID, "")
		}
		task := taskAfter(t, s, repo.ID, plan.ID)
		plan = approve(t, s, plan)
		call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"})
		call(t, s, op, Request{Op: "run", ID: plan.ID})
		c := changeOf(t, call(t, s, op, Request{Op: "delete", ID: task.ID}), task.ID)
		wantNotes(t, c, []string{plan.ID + " has no task left"})
		pending := call(t, s, op, Request{Op: "summary"}).Summary.Pending
		if len(pending) != 1 || !strings.Contains(strings.Join(pending[0].Waiting, "\n"), "has no task left") {
			t.Errorf("%s: the summary %+v", mode, pending)
		}
	}
}
