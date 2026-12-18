package control

import (
	"strings"
	"testing"
)

func TestAPlannedPlanInPlanDeliveryKeepsOneAcceptanceTask(t *testing.T) {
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
	// From now on no create or edit may lose the acceptance task.
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Extra", Body: "x", Depends: []string{t1.ID}}}, 409)
	reject(t, s, op, Request{Op: "edit", ID: t2.ID, Version: t2.Version, Item: Item{Title: t2.Title, Body: t2.Body}}, 409)
	if tasks := call(t, s, op, Request{Op: "list", State: "task", ID: plan.ID}).Items; len(tasks) != 2 {
		t.Fatalf("a refused create was kept: %d tasks", len(tasks))
	}
	t3 := taskAfter(t, s, repo.ID, plan.ID, t2.ID)
	call(t, s, op, Request{Op: "edit", ID: t3.ID, Version: t3.Version, Item: Item{Title: "Accept", Body: t3.Body, Depends: []string{t1.ID, t2.ID}}})
}

func TestTaskDeliveryKeepsItsGraphRules(t *testing.T) {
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
