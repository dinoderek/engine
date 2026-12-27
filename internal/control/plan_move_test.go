package control

import (
	"slices"
	"strings"
	"testing"
)

func toPlan(task, plan string) Request {
	return Request{Op: "edit", ID: task, Set: []string{"plan", "title"}, Item: Item{Plan: plan, Title: "Moved"}}
}

func TestMoveTaskBetweenPlans(t *testing.T) {
	t.Parallel()
	for _, source := range []string{DeliveryTask, DeliveryPlan} {
		for _, target := range []string{DeliveryTask, DeliveryPlan} {
			for name, tc := range dropCases() {
				t.Run(source+"/"+target+"/"+name, func(t *testing.T) {
					t.Parallel()
					d := newDelivering(t)
					targetPlan := d.another(t)
					to := targetPlan.plan
					if target == DeliveryTask {
						to = newPlan(t, d.s, d.repo.ID, target)
					}
					task := d.one
					if source == DeliveryTask {
						from := newPlan(t, d.s, d.repo.ID, source)
						task = newTask(t, d.s, d.repo.ID, from.ID)
						approve(t, d.s, from)
						runPlan(t, d.s, from.ID)
					}
					if name == "queued" && source == DeliveryPlan {
						a := d.review(t, task)
						launched(t, d.s, a.Attempt)
						call(t, d.s, a, integrate(task.ID, evidence('a', 'b')))
					} else {
						tc.set(t, d.s, task)
					}
					checkTransfer(t, d, task, to, targetPlan.acc)
				})
			}
		}
	}
}

func checkTransfer(t *testing.T, d *delivering, task, to, acc Item) {
	t.Helper()
	before := d.item(t, task.ID)
	if before.Attempt != "" {
		storeWrite(t, d.s, func(tx *Tx) { at := tx.attempt(before.Attempt); at.Branch = "own"; tx.PutAttempt(at) })
	}
	moved := call(t, d.s, op, toPlan(task.ID, to.ID)).Item
	if moved.Plan != to.ID || moved.Attempt != before.Attempt || moved.Title != "Moved" || moved.Body != task.Body || moved.State != "todo" || moved.Held != before.Held {
		t.Fatalf("moved: %+v", moved)
	}
	if EffectiveDelivery(to) == DeliveryPlan && !slices.Contains(d.item(t, acc.ID).Depends, task.ID) {
		t.Fatal("missing acceptance edge")
	}
	if len(kinds(t, d.s, task.ID, "created")) != 1 || len(kinds(t, d.s, task.ID, "edited")) == 0 {
		t.Fatal("missing history")
	}
	storeWrite(t, d.s, func(tx *Tx) {
		if inDelivery(tx, *moved) || OwnQuestion(tx, task.ID) != 0 {
			t.Fatal("still delivering or asking")
		}
		if at := tx.attempt(before.Attempt); before.Attempt != "" && (at.State != "ended" || at.Branch != "own" || len(moved.PreviousBases) == 0) {
			t.Fatalf("lost branch: %+v", at)
		}
	})
}

func TestMoveAloneAndBack(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	alone := Request{Op: "edit", ID: d.acc.ID, Set: []string{"alone"}}
	out := call(t, d.s, op, alone)
	p := d.item(t, out.Item.Plan)
	if !p.OneShot || p.Coordinating || p.State != "approved" || p.ApprovedVersion == 0 || !slices.Equal(p.After, d.acc.Depends) || len(out.Item.Depends) > 0 || !strings.Contains(out.Next, "no single final") {
		t.Fatalf("%+v %s", p, out.Next)
	}
	reject(t, d.s, op, alone, 409)
	consumer := approve(t, d.s, newPlan(t, d.s, d.repo.ID, DeliveryTask))
	call(t, d.s, op, Request{Op: "run", ID: consumer.ID, Item: Item{After: []string{p.ID}}})
	back := call(t, d.s, op, toPlan(d.acc.ID, d.plan.ID)).Item
	if got := d.item(t, consumer.ID).After; !slices.Equal(got, []string{back.ID}) {
		t.Fatalf("consumer waits on %v", got)
	}
	if !slices.Equal(back.Depends, d.acc.Depends) {
		t.Fatalf("lost dependencies %+v", back)
	}
	if old := d.item(t, p.ID); old.Deleted == nil || old.Coordinating || old.State != StateCancelled {
		t.Fatalf("managed plan still live: %+v", old)
	}
	alone.ID = d.one.ID
	out = call(t, d.s, op, alone)
	if !d.item(t, out.Item.Plan).Coordinating {
		t.Fatal("not started")
	}
}

func TestMoveRefusalsAreAtomic(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	s := d.s
	other := newPlan(t, s, d.repo.ID, DeliveryTask)
	foreign := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Elsewhere", Slug: "else/where", Remote: "local"}}).Item
	closed := newPlan(t, s, d.repo.ID, DeliveryTask)
	call(t, s, op, Request{Op: "drop", ID: closed.ID})
	bad := newTask(t, s, d.repo.ID, other.ID)
	editItem(t, s.Store, bad.ID, func(i *Item) { i.Body = "bad" })
	waiting := approve(t, s, newPlan(t, s, d.repo.ID, DeliveryTask))
	call(t, s, op, Request{Op: "run", ID: waiting.ID, Item: Item{After: []string{d.one.ID}}})
	cycle := toPlan(d.one.ID, other.ID)
	cycle.Set = append(cycle.Set, "depends")
	cycle.Item.Depends = []string{d.acc.ID}
	for _, r := range []Request{cycle, toPlan(d.one.ID, waiting.ID), toPlan(d.one.ID, closed.ID), toPlan(d.one.ID, newPlan(t, s, foreign.ID, DeliveryTask).ID), toPlan(bad.ID, d.plan.ID), {Op: "edit", ID: bad.ID, Set: []string{"alone"}}} {
		before := fingerprint(mustSnapshot(t, s))
		if p := refused(t, s, r); p.Status != 400 && p.Status != 409 {
			t.Fatal(p)
		}
		if before != fingerprint(mustSnapshot(t, s)) {
			t.Fatal("partial edit", r.ID)
		}
	}
	a := d.accepting(t)
	reject(t, s, op, toPlan(d.one.ID, other.ID), 409)
	reject(t, s, a, toPlan(d.acc.ID, other.ID), 403)
	reject(t, s, coordinatorActor, toPlan(d.acc.ID, other.ID), 403)
}

func TestMoveAfterHostCall(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"launch", "merge", "landed", "target closed"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, p := repoPlan(t, s)
			task := newTask(t, s, repo.ID, p.ID)
			approve(t, s, p)
			runPlan(t, s, p.ID)
			dest := newPlan(t, s, repo.ID, DeliveryTask)
			if stage == "launch" {
				dispatch(t, s, task)
			} else {
				merging(t, s, task)
			}
			task = itemOf(t, s, task.ID)
			r := toPlan(task.ID, dest.ID)
			out := call(t, s, op, r)
			if out.Item.PlanMove == nil || out.Item.Version != task.Version || out.Item.Plan != p.ID {
				t.Fatalf("not pending: %+v", out.Item)
			}
			reject(t, s, op, r, 409)
			if stage == "launch" {
				wantIdle(t, s)
				launched(t, s, task.Attempt)
			} else {
				storeWrite(t, s, func(tx *Tx) {
					e, _ := tx.QueueEntry(task.ID)
					e.Phase = QueueWaiting
					tx.PutQueueEntry(e)
					if stage == "landed" {
						changeItem(tx, task.ID, func(i *Item) { i.State = "done" })
						tx.DeleteQueueEntry(task.ID)
					}
				})
			}
			if stage == "target closed" {
				call(t, s, op, Request{Op: "drop", ID: dest.ID})
			}
			applyDrops(t, s)
			got := itemOf(t, s, task.ID)
			success := slices.Contains([]string{"launch", "merge"}, stage)
			if got.PlanMove != nil || (got.Plan == dest.ID) != success || (got.Title == "Moved") != success || len(toOperator(t, s, task.ID)) != 1 {
				t.Fatalf("after: %+v", got)
			}
			wantIdle(t, s)
		})
	}
}

func TestMoveKeepsSyncAncestryWithItsPlan(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	other := d.another(t)
	a := d.review(t, d.one)
	launched(t, d.s, a.Attempt)
	sync := call(t, d.s, a, integrate(d.one.ID, taskSync('a', 'b'))).Updates[0]
	if err := d.s.RecordIntegrated(d.one.ID, sync.ID, sha('a'), "sync"); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, op, toPlan(d.one.ID, other.plan.ID))
	storeWrite(t, d.s, func(tx *Tx) {
		if len(tx.item(d.one.ID).ReplayCommits) != 0 {
			t.Fatal("would replay a sync")
		}
		if gap := missingAncestry(tx, tx.item(d.plan.ID)); gap != "" {
			t.Fatal(gap)
		}
		if proof, _ := planChain(tx, other.plan).proof(tx, sha('b')); proof != nil {
			t.Fatal("used the old plan's evidence")
		}
	})
	reject(t, d.s, op, Request{Op: "delete", ID: d.plan.ID}, 409)
	call(t, d.s, op, Request{Op: "delete", ID: other.plan.ID})
}

func TestMoveProtectsTheSourceBranchCall(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"stale", "stopped", "missing"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			other := d.another(t)
			a := d.review(t, d.one)
			launched(t, d.s, a.Attempt)
			req := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
			reservation := BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: sha('a'), Head: sha('b')}
			move := toPlan(d.one.ID, other.plan.ID)
			if stage == "stale" {
				call(t, d.s, op, move)
				wantStatus(t, d.s.RecordBranchCall(d.plan.ID, reservation), 409)
				wantStatus(t, d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "late"), 409)
			} else {
				checkOutstandingMove(t, d, stage, reservation, move)
			}
			if other.item(t, other.plan.ID).Integration.Tip != sha('a') {
				t.Fatal("advanced unrelated plan")
			}
		})
	}
}

func TestMovingFinalReplaysItsLandedEdits(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	launched(t, d.s, a.Attempt)
	d.inReview(t, a, d.acc.ID)
	edit := fullGate('d')
	edit.Base = sha('c')
	for _, ev := range []Evidence{edit, taskSync('d', 'e')} {
		req := call(t, d.s, a, integrate(d.acc.ID, ev)).Updates[0]
		if err := d.s.RecordIntegrated(d.acc.ID, req.ID, ev.Base, "pushed"); err != nil {
			t.Fatal(err)
		}
	}
	out := call(t, d.s, op, toPlan(d.acc.ID, newPlan(t, d.s, d.repo.ID, DeliveryTask).ID))
	if !slices.Equal(out.Item.ReplayCommits, []string{sha('d')}) {
		t.Fatalf("replay %v", out.Item.ReplayCommits)
	}
}

func checkOutstandingMove(t *testing.T, d *delivering, stage string, reservation BranchCall, move Request) {
	t.Helper()
	if err := d.s.RecordBranchCall(d.plan.ID, reservation); err != nil {
		t.Fatal(err)
	}
	if stage == "stopped" {
		editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Coordinating = false })
	} else if err := d.s.RecordBranchMissing(d.plan.ID, "missing"); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, op, move)
	wantIdle(t, d.s)
	if got := d.item(t, d.one.ID); got.Plan != d.plan.ID || got.PlanMove == nil {
		t.Fatal("left source with unresolved call")
	}
	if err := d.s.RecordIntegrated(d.one.ID, reservation.Request, sha('a'), "late"); err != nil {
		t.Fatal(err)
	}
	applyDrops(t, d.s)
	if got := d.item(t, d.one.ID); got.Plan != d.plan.ID || got.PlanMove != nil || got.State != "done" {
		t.Fatalf("late integration: %+v", got)
	}
}

func TestMoveSurvivesInterruptedResume(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	launched(t, d.s, a.Attempt)
	dest := approve(t, d.s, newPlan(t, d.s, d.repo.ID, DeliveryTask))
	moved := call(t, d.s, op, toPlan(d.one.ID, dest.ID)).Item
	for range 2 {
		worker, _ := dispatch(t, d.s, *moved)
		if err := d.s.Started(worker.Attempt, "@1", "", "own"); err != nil {
			t.Fatal(err)
		}
		call(t, d.s, op, Request{Op: "task-stop", ID: d.one.ID})
		got := call(t, d.s, op, Request{Op: "task-resume", ID: d.one.ID}).Item
		if !slices.Equal(got.PreviousBases, []string{TaskBase(d.item(t, d.plan.ID))}) {
			t.Fatal("lost source", got.PreviousBases)
		}
	}
	again := call(t, d.s, op, toPlan(d.one.ID, approve(t, d.s, newPlan(t, d.s, d.repo.ID, DeliveryTask)).ID)).Item
	if !slices.Equal(again.PreviousBases, []string{TaskBase(d.item(t, d.plan.ID)), "origin/HEAD"}) {
		t.Fatal("lost original branch base")
	}
	queued(t, d.s, *again)
	if d.item(t, d.one.ID).PreviousBases != nil {
		t.Fatal("replay instructions survived a reviewed candidate")
	}
}

func TestFirstRefusalHasNoBranchToMove(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	source := approve(t, d.s, newPlan(t, d.s, d.repo.ID, DeliveryTask))
	runPlan(t, d.s, source.ID)
	task := newTask(t, d.s, d.repo.ID, source.ID)
	_, out := dispatch(t, d.s, task)
	at := out.Attempt
	v, err := d.s.CheckDispatch(task.ID, at.ID)
	if err != nil {
		t.Fatal(err)
	}
	refuse(t, d.s, Refusal{Attempt: at.ID, Version: v, Reason: "a window is open", Cause: "transient"})
	moved := call(t, d.s, op, toPlan(task.ID, d.plan.ID)).Item
	if moved.PreviousBases != nil {
		t.Fatalf("refusal supplied a base %s", moved.PreviousBases)
	}
	_, err = d.s.CheckDispatch(task.ID, at.ID)
	wantStatus(t, err, 409)
	worker, _ := dispatch(t, d.s, *moved)
	if err := d.s.Started(worker.Attempt, "@1", "", "own"); err != nil {
		t.Fatal(err)
	}
	back := call(t, d.s, op, toPlan(task.ID, source.ID)).Item
	if !slices.Equal(back.PreviousBases, []string{TaskBase(d.item(t, d.plan.ID))}) {
		t.Fatalf("wrong old base: %s", back.PreviousBases)
	}
}

func TestAloneChecksWaitsAfterLeavingThePlan(t *testing.T) {
	t.Parallel()
	for _, cycle := range []bool{false, true} {
		s := service(t)
		repo, p := repoPlan(t, s)
		task := newTask(t, s, repo.ID, p.ID)
		newTask(t, s, repo.ID, p.ID)
		approve(t, s, p)
		q := approve(t, s, newPlan(t, s, repo.ID, DeliveryTask))
		dep := newTask(t, s, repo.ID, q.ID)
		wait := p.ID
		if cycle {
			wait = task.ID
		}
		call(t, s, op, Request{Op: "run", ID: q.ID, Item: Item{After: []string{wait}}})
		r := Request{Op: "edit", ID: task.ID, Set: []string{"alone", "depends"}, Item: Item{Depends: []string{dep.ID}}}
		if cycle {
			before := fingerprint(mustSnapshot(t, s))
			reject(t, s, op, r, 400)
			if before != fingerprint(mustSnapshot(t, s)) {
				t.Fatal("cycle left a one-shot")
			}
			continue
		}
		moved := call(t, s, op, r).Item
		if after := itemOf(t, s, moved.Plan).After; !slices.Equal(after, []string{dep.ID}) {
			t.Fatalf("one-shot waits on %v", after)
		}
	}
}

func TestPendingMoveBodyStaysOutOfCrossPlanReads(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, dest := repoPlan(t, s)
	task := call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "One-shot", Body: "## Outcome\nWork\n## Tests\nCheck"}}).Item
	_, out := dispatch(t, s, *task)
	at := out.Attempt
	r := toPlan(task.ID, dest.ID)
	r.Version = itemOf(t, s, task.ID).Version
	r.Set = append(r.Set, "body")
	r.Item.Body = "## Outcome\nPending replacement\n## Tests\nCheck it."
	call(t, s, op, r)
	for _, request := range []Request{{Op: "list", State: "task"}, {Op: "overview"}} {
		out := call(t, s, op, request)
		if !slices.ContainsFunc(out.Items, func(i Item) bool {
			return i.ID == task.ID && i.PlanMove != nil && i.PlanMove.Card.Body == "" && i.Body == ""
		}) {
			t.Fatalf("%s did not return a compact pending task", request.Op)
		}
	}
	if got := itemOf(t, s, task.ID); got.PlanMove.Card.Body != r.Item.Body {
		t.Fatal("pending body lost")
	}
	launched(t, s, at.ID)
	applyDrops(t, s)
	if got := itemOf(t, s, task.ID); got.Body != r.Item.Body {
		t.Fatal("body not applied")
	}
}
