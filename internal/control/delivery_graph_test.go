package control

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAPlannedPlanInPlanDeliveryKeepsOneAcceptanceTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	t1 := taskAfter(t, s, repo.ID, plan.ID)
	t2 := taskAfter(t, s, repo.ID, plan.ID) // a second terminal task, while the planner works
	plan = approve(t, s, plan)
	moved := Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}
	if p := refused(t, s, moved); p.Status != 409 || !strings.Contains(p.Message, "2 tasks are terminal") {
		t.Fatalf("planned with two terminal tasks: %+v", p)
	}
	t2 = *call(t, s, op, Request{Op: "edit", ID: t2.ID, Version: t2.Version, Item: Item{Title: t2.Title, Body: t2.Body, Depends: []string{t1.ID}}}).Item
	plan = *call(t, s, op, moved).Item
	// From now on only the operator may lose the acceptance task, and is told.
	planner := Actor{Name: "planner", Role: "worker"}
	storeWrite(t, s, func(tx *Tx) {
		loose := tx.item(t2.ID)
		loose.Depends = nil
		tx.PutItem(loose)
		if err := acceptanceGuard(tx, planner, tx.item(plan.ID)); err == nil {
			t.Error("a session's edit may lose the acceptance task")
		}
		loose.Depends = t2.Depends
		tx.PutItem(loose)
	})
	lost := call(t, s, op, Request{Op: "edit", ID: t2.ID, Set: []string{"depends"}})
	if !strings.Contains(lost.Next, plan.ID+" has no single final task, so its delivery waits: 2 tasks are terminal") {
		t.Fatalf("an edit that loses the acceptance task says %q", lost.Next)
	}
	t2 = *call(t, s, op, Request{Op: "edit", ID: t2.ID, Set: []string{"depends"}, Item: Item{Depends: []string{t1.ID}}}).Item
	if tasks := call(t, s, op, Request{Op: "list", State: "task", ID: plan.ID}).Items; len(tasks) != 2 {
		t.Fatalf("%d tasks", len(tasks))
	}
	t3 := taskAfter(t, s, repo.ID, plan.ID, t2.ID)
	call(t, s, op, Request{Op: "edit", ID: t3.ID, Version: t3.Version, Item: Item{Title: "Accept", Body: t3.Body, Depends: []string{t1.ID, t2.ID}}})
}

func TestATaskAddedToAPlannedPlanJoinsItsAcceptanceTask(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	add := Request{Op: "create", Item: Item{Kind: "task", Repo: d.repo.ID, Plan: d.plan.ID, Title: "Extra", Body: "## Outcome\nWorks\n## Tests\nProve it", Depends: []string{d.one.ID}}}
	bare := add
	bare.Item.Body = "x"
	reject(t, d.s, op, bare, 400)
	extra := call(t, d.s, op, add)
	if acc := d.item(t, d.acc.ID); !slices.Contains(acc.Depends, extra.Item.ID) || acc.Version != d.acc.Version+1 {
		t.Fatalf("acceptance task = %+v", acc)
	}
	if len(extra.Updates) != 1 || extra.Updates[0].Item != d.acc.ID || extra.Updates[0].Kind != "edited" {
		t.Fatalf("updates = %+v", extra.Updates)
	}
	if plan := d.item(t, d.plan.ID); plan.State != "planned" || !plan.Coordinating || plan.ApprovedVersion == 0 {
		t.Fatalf("plan = %+v", plan)
	}
	reject(t, d.s, Actor{Name: "coordinator", Role: "coordinator"}, add, 409)

	o := d.another(t)
	a := o.accepting(t)
	call(t, o.s, a, finalTurn(o.acc.ID))
	add.Item.Plan = o.plan.ID
	add.Item.Depends = []string{o.acc.ID}
	added := call(t, o.s, op, add).Item
	if acc := o.item(t, o.acc.ID); slices.Contains(acc.Depends, added.ID) || !slices.Contains(added.Depends, acc.ID) {
		t.Fatalf("after the stop: %+v then %+v", acc, added)
	}
}

func TestTaskDeliveryKeepsItsGraphRules(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	taskAfter(t, s, repo.ID, plan.ID)
	taskAfter(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	plan = *call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}).Item
	taskAfter(t, s, repo.ID, plan.ID)
	// Changing such a plan to plan delivery needs the acceptance task first.
	g := testGates
	call(t, s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &g}})
	if p := refused(t, s, Request{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan}}); p.Status != 409 || !strings.Contains(p.Message, "acceptance task") {
		t.Fatalf("plan delivery without an acceptance task: %+v", p)
	}
}

func TestRecordsFromBeforeTheFieldReadAsTaskDelivery(t *testing.T) {
	t.Parallel()
	s := Service{Store: openAt(t, fixtureDB(t)), Now: fixtureNow}
	for _, kind := range []string{"repo", "plan"} {
		items := call(t, s, op, Request{Op: "list", State: kind}).Items
		if len(items) == 0 {
			t.Fatalf("the fixture has no %s", kind)
		}
		for _, it := range items {
			if it.Delivery != "" || it.Gates != nil || it.Integration != nil || EffectiveDelivery(it) != DeliveryTask {
				t.Errorf("%s reads delivery %q, gates %v, branch %v", it.ID, it.Delivery, it.Gates, it.Integration)
			}
		}
	}
	repos := call(t, s, op, Request{Op: "list", State: "repo"}).Items
	plan := newPlan(t, s, repos[0].ID, "")
	if plan.Delivery != DeliveryTask || plan.Gates != nil || plan.Integration != nil {
		t.Fatalf("a plan in a repository from before the field: %+v", plan)
	}
}

func TestDeliveryAndOtherCommandsKeepEachOthersFields(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.CheckAPIKey = keyCheck
	repo := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "git@example.test:owner/demo.git", Requires: []string{"docker"}}}).Item
	g := testGates
	repo = *call(t, s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &g}}).Item
	repo = *call(t, s, op, Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryPlan}}).Item
	if repo.Title != "Demo" || repo.Slug != "owner/demo" || repo.Remote != "git@example.test:owner/demo.git" || !reflect.DeepEqual(repo.Requires, []string{"docker"}) {
		t.Fatalf("repo gates and delivery changed the repository: %+v", repo)
	}
	repo = *call(t, s, op, Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: Item{Requires: []string{"ios"}}}).Item
	if repo.Delivery != DeliveryPlan || !reflect.DeepEqual(repo.Gates, &testGates) {
		t.Fatalf("a repository edit dropped its delivery: %+v", repo)
	}
	plan := newPlan(t, s, repo.ID, "")
	frozen := func(p Item) {
		t.Helper()
		if p.Delivery != DeliveryPlan || !reflect.DeepEqual(p.Gates, &testGates) || !reflect.DeepEqual(p.Integration, plan.Integration) {
			t.Fatalf("%s lost its delivery: %+v", p.ID, p)
		}
	}
	keyed := *call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: keyedTask(repo.ID, plan.ID, "k")}).Item
	plan = *call(t, s, op, Request{Op: "edit", ID: plan.ID, Version: plan.Version, Item: Item{Title: "Renamed", Body: "Revised"}}).Item
	frozen(plan)
	plan = approve(t, s, plan)
	frozen(plan)
	plan = *call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}).Item
	frozen(plan)
	plan = *call(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryTask}}).Item
	if got := call(t, s, op, Request{Op: "get", ID: keyed.ID}).Item; got.APIKeyName != "k" || got.Harness != "codex" || got.Version != keyed.Version {
		t.Fatalf("a mode change touched a keyed task: %+v", got)
	}
}

func TestAdditionDuringDelivery(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"running", "in-review", "turn", "queued", "edited turn", "edited queue", "merging"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			var a Actor
			switch stage {
			case "queued", "edited queue", "merging":
				a, _ = d.requested(t)
			case "turn", "edited turn":
				a = d.accepting(t)
				call(t, d.s, a, finalTurn(d.acc.ID))
			default:
				a = d.accepting(t)
				if stage == "in-review" {
					d.inReview(t, a, d.acc.ID)
				}
			}
			launched(t, d.s, a.Attempt)
			add := Request{Op: "create", Item: Item{Kind: "task", Repo: d.repo.ID, Plan: d.plan.ID, Title: "Late", Body: d.one.Body}}
			if stage == "merging" {
				storeWrite(t, d.s, func(tx *Tx) { e, _ := tx.QueueEntry(d.acc.ID); e.Phase = QueueCheck; tx.PutQueueEntry(e) })
				call(t, d.s, op, Request{Op: "edit", ID: d.acc.ID, Set: []string{"depends"}})
				before := fingerprint(mustSnapshot(t, d.s))
				reject(t, d.s, op, add, 409)
				if before != fingerprint(mustSnapshot(t, d.s)) {
					t.Fatal("partial addition")
				}
				return
			}
			if strings.HasPrefix(stage, "edited") {
				call(t, d.s, op, Request{Op: "edit", ID: d.acc.ID, Set: []string{"depends"}})
			}
			out := call(t, d.s, op, add)
			final := d.item(t, d.acc.ID)
			at := attemptOf(t, d.s, a.Attempt)
			paused := stage != "running" && stage != "in-review"
			if !slices.Contains(final.Depends, out.Item.ID) || len(out.Updates) != 1 || out.Updates[0].Item != final.ID || d.holder(t) != "" || (final.State == "todo") != paused || (at.Reason == EndWaiting) != paused || len(call(t, d.s, op, Request{Op: "get", ID: final.ID}).Queue) != 0 {
				t.Fatalf("%+v %+v", final, at)
			}
		})
	}
}
