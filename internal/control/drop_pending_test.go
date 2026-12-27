package control

import (
	"slices"
	"strings"
	"testing"
)

// merging has task's merge under way: its result is not known.
func merging(t *testing.T, s Service, task Item) {
	t.Helper()
	queued(t, s, task)
	storeWrite(t, s, func(tx *Tx) {
		e, _ := tx.QueueEntry(task.ID)
		e.Phase = QueueCheck
		tx.PutQueueEntry(e)
	})
}

// applyDrops runs the coordinator's pass over recorded drops.
func applyDrops(t *testing.T, s Service) []string {
	t.Helper()
	applied, err := s.ApplyDrops()
	if err != nil {
		t.Fatal(err)
	}
	return applied
}

// wantIdle checks that a pass over recorded drops applies and changes nothing.
func wantIdle(t *testing.T, s Service) {
	t.Helper()
	before := mustSnapshot(t, s)
	if got := applyDrops(t, s); len(got) != 0 || fingerprint(mustSnapshot(t, s)) != fingerprint(before) {
		t.Errorf("a pass with nothing to do applied %v, or changed records", got)
	}
}

// toOperator are the messages about id the operator reads.
func toOperator(t *testing.T, s Service, id string) []Update {
	t.Helper()
	return slices.DeleteFunc(call(t, s, op, Request{Op: "updates", ID: id}).Updates, func(u Update) bool {
		return u.Item != id || u.Recipient != "operator"
	})
}

func TestADropDuringAMergeAppliesOnceTheMergeEnds(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"task", "plan"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, plan := repoPlan(t, s)
			task, other := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
			approve(t, s, plan)
			runPlan(t, s, plan.ID)
			merging(t, s, task)
			target := map[string]string{"task": task.ID, "plan": plan.ID}[by]
			before := itemOf(t, s, task.ID)

			c := changeOf(t, call(t, s, op, Request{Op: "drop", ID: target, Body: "Not needed"}), target)
			wantNotes(t, c, []string{"It will be dropped when ", " merge ends."})
			if got := itemOf(t, s, task.ID); c.State != "dropping" || got.State != "in-review" || got.Version != before.Version || !got.Dropped.Pending {
				t.Fatalf("change %+v left the task %+v", c, got)
			}
			// Nothing starts meanwhile, and the drop is recorded once.
			if by == "plan" {
				reject(t, s, op, Request{Op: "claim", ID: other.ID, Body: "devbox", State: "claude"}, 409)
			}
			if p := refused(t, s, Request{Op: "drop", ID: target}); p.Status != 409 || !strings.Contains(p.Message, "already to be dropped") {
				t.Errorf("a repeated drop: %+v", p)
			}
			storeWrite(t, s, func(tx *Tx) { // the merge was refused; the task is back in the queue
				e, _ := tx.QueueEntry(task.ID)
				e.Phase = QueueWaiting
				tx.PutQueueEntry(e)
			})
			if got := applyDrops(t, s); !slices.Contains(got, target) || !slices.Contains(got, task.ID) {
				t.Fatalf("applied %v, want %s and %s", got, target, task.ID)
			}
			wantLeft(t, s, task.ID, true)
			if d := itemOf(t, s, target).Dropped; d.By != "operator" || d.Why != "Not needed" {
				t.Errorf("drop record %+v", d)
			}
			wantIdle(t, s)
		})
	}
}

func TestADropWhoseMergeLandsIsVoidAndToldOnce(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"drop", "delete"} {
		s := service(t)
		repo, plan := repoPlan(t, s)
		task := newTask(t, s, repo.ID, plan.ID)
		approve(t, s, plan)
		merging(t, s, task)
		call(t, s, op, Request{Op: operation, ID: task.ID})
		storeWrite(t, s, func(tx *Tx) { // the merge call's own reply records it done
			it := tx.item(task.ID)
			it.State = "done"
			tx.PutItem(it)
			tx.DeleteQueueEntry(task.ID)
		})
		for range 3 {
			if got := applyDrops(t, s); len(got) != 0 {
				t.Errorf("%s: applied %v", operation, got)
			}
		}
		if got := itemOf(t, s, task.ID); got.State != "done" || got.Dropped != nil || got.Deleted != nil {
			t.Errorf("%s: the merged task %+v", operation, got)
		}
		if told := toOperator(t, s, task.ID); len(told) != 1 || !strings.Contains(told[0].Body, task.ID+" merged before it could be ") {
			t.Errorf("%s: told %+v", operation, told)
		}
	}
}

// A one-shot whose merge lands is complete, so its plan's drop is void too,
// and the operator hears of the two once.
func TestADroppedOneShotWhoseMergeLandsIsToldOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	task := *call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "Fix it", Word: "fix", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	merging(t, s, task)
	call(t, s, op, Request{Op: "drop", ID: task.ID})
	storeWrite(t, s, func(tx *Tx) {
		it := tx.item(task.ID)
		it.State = "done"
		tx.PutItem(it)
		tx.DeleteQueueEntry(task.ID)
	})
	applyDrops(t, s)
	applyDrops(t, s)
	if plan := itemOf(t, s, task.Plan); plan.State == StateCancelled || plan.Dropped != nil {
		t.Errorf("its plan %+v", plan)
	}
	if told := append(toOperator(t, s, task.ID), toOperator(t, s, task.Plan)...); len(told) != 1 {
		t.Errorf("told %d times: %+v", len(told), told)
	}
}

func TestADropDuringALaunchAppliesOnceItsOutcomeIsKnown(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, s Service, at string){
		"the window opened": func(t *testing.T, s Service, at string) { launched(t, s, at) },
		"the operator reconciled it": func(t *testing.T, s Service, at string) {
			call(t, s, op, Request{Op: "attempt-reconcile", ID: at, Body: "no window"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			s.Reconcile = func(string) error { return nil }
			task, at := dispatching(t, s)
			c := changeOf(t, call(t, s, op, Request{Op: "drop", ID: task.ID}), task.ID)
			wantNotes(t, c, []string{"when its launch " + at.ID + " ends", "engine attempt reconcile " + at.ID})
			if got := applyDrops(t, s); len(got) != 0 {
				t.Fatalf("applied %v while the launch is unresolved", got)
			}
			end(t, s, at.ID)
			if got := applyDrops(t, s); !slices.Equal(got, []string{task.ID}) {
				t.Fatalf("applied %v", got)
			}
			wantLeft(t, s, task.ID, false)
			if got := applyDrops(t, s); len(got) != 0 {
				t.Errorf("a repeated pass applied %v", got)
			}
		})
	}
}

func TestAWaitingDropIsCalledOffByAReopen(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := dispatching(t, s)
	call(t, s, op, Request{Op: "drop", ID: task.ID})
	c := changeOf(t, call(t, s, op, Request{Op: "reopen", ID: task.ID}), task.ID)
	wantNotes(t, c, []string{"Its drop is called off."})
	launched(t, s, at.ID)
	if got := applyDrops(t, s); len(got) != 0 {
		t.Fatalf("applied %v", got)
	}
	if got := itemOf(t, s, task.ID); got.State != "running" || got.Dropped != nil {
		t.Errorf("the task %+v", got)
	}
}

func TestADeleteDuringALaunchDeletesOnceItApplies(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := dispatching(t, s)
	c := changeOf(t, call(t, s, op, Request{Op: "delete", ID: task.Plan}), task.Plan)
	if c.State != "deleting" {
		t.Fatalf("change %+v", c)
	}
	launched(t, s, at.ID)
	if got := applyDrops(t, s); !slices.Contains(got, task.Plan) || !slices.Contains(got, task.ID) {
		t.Fatalf("applied %v", got)
	}
	for _, id := range []string{task.ID, task.Plan} {
		if it := itemOf(t, s, id); it.Deleted == nil || it.State != StateCancelled {
			t.Errorf("%s: %+v", id, it)
		}
	}
	call(t, s, op, Request{Op: "restore", ID: task.Plan})
	if it := itemOf(t, s, task.ID); it.Deleted != nil || it.State != "todo" {
		t.Errorf("restored %+v", it)
	}
}

// An integration the coordinator pushes holds its task's drop back as a
// merge does.
func TestADropDuringAnIntegrationWaitsForIt(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.review(t, d.one)
	launched(t, d.s, itemOf(t, d.s, d.one.ID).Attempt)
	storeWrite(t, d.s, func(tx *Tx) {
		p := tx.item(d.plan.ID)
		p.Integration.Call = &BranchCall{Task: d.one.ID}
		tx.PutItem(p)
	})
	c := changeOf(t, call(t, d.s, op, Request{Op: "drop", ID: d.one.ID}), d.one.ID)
	wantNotes(t, c, []string{"when its integration ends"})
	wantIdle(t, d.s)
	storeWrite(t, d.s, func(tx *Tx) {
		p := tx.item(d.plan.ID)
		p.Integration.Call = nil
		tx.PutItem(p)
	})
	if got := applyDrops(t, d.s); !slices.Equal(got, []string{d.one.ID}) {
		t.Fatalf("applied %v", got)
	}
}

// A stopped plan's drop applies with an integrate call still recorded. If the
// call turns out to have landed, the task is done, and shown again.
func TestAnIntegrationThatLandedVoidsTheDropOfItsTask(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	req := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	launched(t, d.s, itemOf(t, d.s, d.one.ID).Attempt)
	storeWrite(t, d.s, func(tx *Tx) {
		p := tx.item(d.plan.ID)
		p.Integration.Call = &BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: sha('a'), Head: sha('b')}
		tx.PutItem(p)
	})
	call(t, d.s, op, Request{Op: "stop", ID: d.plan.ID})
	call(t, d.s, op, Request{Op: "delete", ID: d.one.ID})
	applyDrops(t, d.s)
	if got := d.item(t, d.one.ID); got.State != StateCancelled || got.Deleted == nil {
		t.Fatalf("the deleted task %+v", got)
	}
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "found at the head"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.one.ID); got.State != "done" || got.Integrated == nil || got.Dropped != nil || got.Deleted != nil {
		t.Errorf("the integrated task %+v", got)
	}
}

// A sync lands without finishing its task. One whose drop waits is dropped all
// the same, never deleted, and the operator told once that its commit stays.
func TestASyncThatLandsBeforeADropIsTold(t *testing.T) {
	t.Parallel()
	for operation, want := range map[string]string{"drop": "integrated " + sha('b') + " while its drop waited", "delete": "is dropped, not deleted"} {
		d := newDelivering(t)
		a := d.review(t, d.one)
		launched(t, d.s, itemOf(t, d.s, d.one.ID).Attempt)
		req := call(t, d.s, a, integrate(d.one.ID, taskSync('a', 'b'))).Updates[0]
		if err := d.s.RecordBranchCall(d.plan.ID, BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: sha('a'), Head: sha('b'), Form: FormSync}); err != nil {
			t.Fatal(err)
		}
		call(t, d.s, op, Request{Op: operation, ID: d.one.ID})
		if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"); err != nil {
			t.Fatal(err)
		}
		applyDrops(t, d.s)
		applyDrops(t, d.s)
		if got := d.item(t, d.one.ID); got.State != StateCancelled || got.Deleted != nil {
			t.Errorf("%s: the task %+v", operation, got)
		}
		if told := toOperator(t, d.s, d.one.ID); len(told) != 1 || !strings.Contains(told[0].Body, want) {
			t.Errorf("%s: told %+v", operation, told)
		}
	}
}
