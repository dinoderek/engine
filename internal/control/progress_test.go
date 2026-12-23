package control

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// progressOf is plan's derived delivery facts, as the operator reads them.
func progressOf(t *testing.T, s Service, plan string) DeliveryProgress {
	t.Helper()
	p := itemOf(t, s, plan).Progress
	if p == nil {
		t.Fatalf("%s has no delivery progress", plan)
	}
	return *p
}

func wantWaits(t *testing.T, s Service, plan string, want ...DeliveryWait) {
	t.Helper()
	for i, w := range want {
		if w.Item != "" {
			want[i].ItemName = itemOf(t, s, w.Item).Name
		}
		if w.Task != "" {
			want[i].TaskName = itemOf(t, s, w.Task).Name
		}
	}
	if got := progressOf(t, s, plan).Waiting; !reflect.DeepEqual(got, want) {
		t.Fatalf("%s waits %+v, want %+v", plan, got, want)
	}
}

func TestAPlansBranchHoldsAreItsWaits(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	taskAfter(t, s, repo.ID, plan.ID)
	if p := progressOf(t, s, plan.ID); p.Waiting != nil || p.Tip != "" || p.Branch != plan.Integration.Branch || p.Tasks != 1 {
		t.Fatalf("a plan in prepare: %+v", p)
	}
	plan = approve(t, s, plan)
	call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"})
	wantWaits(t, s, plan.ID, DeliveryWait{Reason: WaitUncreatedBranch})
	if err := s.RecordBranch(plan.ID, sha('a'), sha('a')); err != nil {
		t.Fatal(err)
	}
	if p := progressOf(t, s, plan.ID); p.Waiting != nil || p.Base != sha('a') || p.Tip != sha('a') {
		t.Fatalf("a created branch: %+v", p)
	}
	if err := s.RecordBranchMoved(plan.ID, sha('e'), "moved"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, plan.ID, DeliveryWait{Reason: WaitMovedBranch})
	if err := s.RecordBranchMissing(plan.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, plan.ID, DeliveryWait{Reason: WaitMissingBranch})
}

func TestTheIntegrationQueueAndARefreshAreWaits(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	oneReq := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	detail := call(t, d.s, op, Request{Op: "plan-detail", ID: d.plan.ID})
	if w := detail.Items[0].Progress.Waiting[0]; w.Task != d.one.ID || w.TaskName != d.item(t, d.one.ID).Name {
		t.Fatal(w)
	}
	call(t, d.s, d.review(t, d.two), integrate(d.two.ID, evidence('a', 'c')))
	wantWaits(t, d.s, d.plan.ID, DeliveryWait{Reason: WaitIntegration, Task: d.one.ID}, DeliveryWait{Reason: WaitIntegration, Task: d.two.ID})
	if got := d.item(t, d.two.ID); got.DeliveryWait != WaitIntegration || got.Landed != "" {
		t.Fatalf("a queued task: %+v", got)
	}
	if err := d.s.RecordIntegrated(d.one.ID, oneReq.ID, sha('a'), "pushed"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, d.s, d.plan.ID, DeliveryWait{Reason: WaitRefresh, Task: d.two.ID})
	p := progressOf(t, d.s, d.plan.ID)
	if p.Tip != sha('b') || p.Base != sha('a') || p.Tasks != 3 || p.Integrated != 1 || p.Delivered != 0 {
		t.Fatalf("after one integration: %+v", p)
	}
	if one := d.item(t, d.one.ID); one.Landed != LandedIntegrated || one.DeliveryWait != "" {
		t.Fatalf("the integrated task: %+v", one)
	}
}

func TestTheFinalisationWaits(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	wantWaits(t, d.s, d.plan.ID, DeliveryWait{Reason: WaitFullGate, Task: d.acc.ID})
	call(t, d.s, o.accepting(t), finalTurn(o.acc.ID))
	wantWaits(t, d.s, o.plan.ID, DeliveryWait{Reason: WaitFinalTurn, Task: o.acc.ID, Item: d.plan.ID})
	if got := d.item(t, o.acc.ID).DeliveryWait; got != WaitFinalTurn {
		t.Fatalf("the waiting acceptance task: %q", got)
	}

	d.inReview(t, a, d.acc.ID)
	call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')))
	wantWaits(t, d.s, d.plan.ID, DeliveryWait{Reason: WaitMerge, Task: d.acc.ID})
	if err := d.s.Store.Write(context.Background(), func(tx *Tx) error {
		e, _ := tx.QueueEntry(d.acc.ID)
		e.Phase = QueueRefresh
		tx.PutQueueEntry(e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, d.s, d.plan.ID, DeliveryWait{Reason: WaitRefresh, Task: d.acc.ID})
}

func TestConsumersWaitForDeliveryAndDeliveryLandsEveryTask(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	other := *call(t, d.s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: d.repo.ID, Title: "Next", Body: "Agreed", Delivery: DeliveryTask}}).Item
	consumer := taskAfter(t, d.s, d.repo.ID, other.ID, d.one.ID)
	waiter := approvedPlan(t, d.s, d.repo.ID, "Waits")
	runPlan(t, d.s, waiter.ID, d.two.ID)
	// A cancelled plan's task never runs, so it waits on no delivery.
	dropped := *call(t, d.s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: d.repo.ID, Title: "Dropped", Body: "Agreed", Delivery: DeliveryTask}}).Item
	taskAfter(t, d.s, d.repo.ID, dropped.ID, d.one.ID)
	call(t, d.s, op, Request{Op: "cancel", ID: dropped.ID, Version: dropped.Version})
	wantWaits(t, d.s, d.plan.ID, DeliveryWait{Reason: WaitMerge, Task: d.acc.ID},
		DeliveryWait{Reason: WaitConsumers, Item: waiter.ID}, DeliveryWait{Reason: WaitConsumers, Item: consumer.ID})
	if got := d.item(t, consumer.ID); got.Landed != "" || got.DeliveryWait != "" {
		t.Fatalf("a task-delivery task: %+v", got)
	}

	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	p := progressOf(t, d.s, d.plan.ID)
	if p.Waiting != nil || p.Tasks != 3 || p.Integrated != 0 || p.Delivered != 3 {
		t.Fatalf("a delivered plan: %+v", p)
	}
	for _, task := range []Item{d.one, d.two, d.acc} {
		if got := d.item(t, task.ID).Landed; got != LandedDelivered {
			t.Fatalf("%s landed %q, want delivered", task.ID, got)
		}
	}
}

func TestATaskMergedBeforeConversionIsDelivered(t *testing.T) {
	t.Parallel()
	plan := Item{Kind: "plan", Delivery: DeliveryPlan}
	cases := []struct {
		task Item
		want string
	}{
		{Item{State: "done"}, LandedDelivered},
		{Item{State: "done", Integrated: &TaskIntegration{Commit: sha('b')}}, LandedIntegrated},
		{Item{State: "in-review"}, ""},
	}
	for _, c := range cases {
		if got := Landed(plan, c.task); got != c.want {
			t.Errorf("Landed(%+v) = %q, want %q", c.task, got, c.want)
		}
	}
	if got := Landed(Item{Kind: "plan"}, Item{State: "done"}); got != "" {
		t.Errorf("a task-delivery task landed %q", got)
	}
}

func TestValidationKeepsFocusedAndFullApart(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	gate := func(scope, head string, minutes int, result string) Evidence {
		return Evidence{Source: EvidenceWorker, Head: head, Tree: sha('f'), Scope: scope, Started: at, Ended: at.Add(time.Duration(minutes) * time.Minute),
			Runs: []GateRun{{Command: "make " + scope, Result: result}}}
	}
	full := gate(ScopeFull, sha('c'), 30, RunPassed)
	evs := []Evidence{
		gate(ScopeFocused, sha('b'), 5, RunPassed),
		gate(ScopeFocused, sha('c'), 4, RunPassed),
		full,
		full, // the same gate attested again, in the final request
		gate(ScopeFull, sha('d'), 25, RunFailed),
		{Source: EvidenceMachine, Head: sha('c'), Base: sha('b')},
	}
	want := Validation{Focused: GateTally{Count: 2, Seconds: 540}, Full: GateTally{Count: 2, Seconds: 3300}}
	if got := Tally(evs); got != want {
		t.Fatalf("Tally = %+v, want %+v", got, want)
	}
	if got := FullGates(evs); got != 2 {
		t.Fatalf("FullGates = %d", got)
	}
}

func TestAPlansReadTalliesItsValidation(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.requested(t)
	// Two focused gates of five minutes, and the acceptance task's full gate,
	// also five minutes, in its final request.
	want := Validation{Focused: GateTally{Count: 2, Seconds: 600}, Full: GateTally{Count: 1, Seconds: 300}}
	if got := progressOf(t, d.s, d.plan.ID).Validation; got != want {
		t.Fatalf("validation %+v, want %+v", got, want)
	}
}

func TestEveryReadCarriesTheFactsAndATaskDeliveryPlanNone(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.accepting(t)
	task := *call(t, d.s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: d.repo.ID, Title: "Old", Body: "Agreed", Delivery: DeliveryTask}}).Item
	if got := itemOf(t, d.s, task.ID); got.Progress != nil {
		t.Fatalf("a task-delivery plan: %+v", got.Progress)
	}
	view := call(t, d.s, op, Request{Op: "plan-view", ID: d.plan.ID}).Items
	if view[0].Progress == nil || view[0].Progress.Integrated != 2 {
		t.Fatalf("plan-view's plan: %+v", view[0])
	}
	landed := map[string]string{}
	for _, it := range call(t, d.s, op, Request{Op: "list", State: "task", Waiting: true}).Items {
		landed[it.ID] = it.Landed
	}
	if landed[d.one.ID] != LandedIntegrated || landed[d.two.ID] != LandedIntegrated || landed[d.acc.ID] != "" {
		t.Fatalf("ps: %v", landed)
	}
	for _, item := range []Item{{Progress: &DeliveryProgress{}}, {Landed: LandedIntegrated}, {DeliveryWait: WaitMerge}} {
		item.Kind, item.Repo, item.Title = "plan", d.repo.ID, "Forged"
		reject(t, d.s, op, Request{Op: "create", Item: item}, 400)
	}
}
