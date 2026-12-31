package control

import (
	"reflect"
	"slices"
	"testing"
)

func TestPlanViewIncludesTransitiveExternalDependencies(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	elsewhere := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Elsewhere"}}).Item
	upstream := newTask(t, s, repo.ID, elsewhere.ID)
	middle := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: elsewhere.ID, Title: "Middle", Depends: []string{upstream.ID}}}).Item
	child := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Child", Depends: []string{middle.ID}}}).Item
	other := newTask(t, s, repo.ID, elsewhere.ID)
	before := mustSnapshot(t, s)
	view := call(t, s, op, Request{Op: "plan-view", ID: plan.ID})
	var ids []string
	for _, item := range view.Items {
		ids = append(ids, item.ID)
	}
	for _, id := range []string{repo.ID, plan.ID, child.ID, middle.ID, upstream.ID} {
		if !slices.Contains(ids, id) {
			t.Fatal("view omitted", id)
		}
	}
	if len(ids) != 5 || slices.Contains(ids, other.ID) || slices.Contains(ids, elsewhere.ID) || !reflect.DeepEqual(before, mustSnapshot(t, s)) {
		t.Fatal("view included unrelated items or changed state", ids)
	}
	reject(t, s, op, Request{Op: "plan-view", ID: child.ID}, 404)
	reject(t, s, op, Request{Op: "plan-view", ID: "p999"}, 404)
}

func TestEverySessionOfTheRepositoryReadsAWholePlanView(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	own := newTask(t, s, repo.ID, plan.ID)
	otherPlan := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Other"}}).Item
	approve(t, s, plan)
	planner, _ := dispatch(t, s, plan)
	call(t, s, planner, Request{Op: "plan-view", ID: plan.ID})
	worker, _ := dispatch(t, s, own)
	_, elsewhere := repoPlan2(t, s)
	for _, a := range []Actor{planner, worker} {
		call(t, s, a, Request{Op: "plan-view", ID: otherPlan.ID})
		if got := idsOf(call(t, s, a, Request{Op: "plan-view", ID: plan.ID}).Items); !slices.Contains(got, own.ID) {
			t.Errorf("%s views %v", a.Name, got)
		}
		reject(t, s, a, Request{Op: "plan-view", ID: elsewhere}, 403)
	}
}
