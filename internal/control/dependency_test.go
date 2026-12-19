package control

import (
	"slices"
	"testing"
)

func TestSatisfiesWaitsOutsideAPlanForItsDelivery(t *testing.T) {
	t.Parallel()
	integrated := Item{ID: "t2", Kind: "task", Plan: "p1", State: "done", Integrated: &TaskIntegration{Commit: sha('b')}}
	for name, c := range map[string]struct {
		dep, plan Item
		consumer  string
		want      bool
	}{
		"merged task":                {Item{ID: "t2", Kind: "task", Plan: "p1", State: "done"}, Item{State: "planned"}, "p9", true},
		"unfinished task":            {Item{ID: "t2", Kind: "task", Plan: "p1", State: "in-review"}, Item{State: "planned"}, "p1", false},
		"integrated, same plan":      {integrated, Item{State: "planned"}, "p1", true},
		"integrated, other plan":     {integrated, Item{State: "planned"}, "p9", false},
		"integrated, plan delivered": {integrated, Item{State: "done"}, "p9", true},
		"integrated, no consumer":    {integrated, Item{State: "planned"}, "", false},
		"done plan":                  {Item{ID: "p1", Kind: "plan", State: "done"}, Item{}, "p9", true},
	} {
		if got := Satisfies(c.dep, c.plan, c.consumer); got != c.want {
			t.Errorf("%s: Satisfies = %v, want %v", name, got, c.want)
		}
	}
}

// crossing is plan p1's task t2, depending on t5 of plan p4, which depends
// on p1's t3: a graph task delivery allows, and plan delivery of p1 turns
// into a cycle, since t5 then waits for all of p1.
func crossing(mode string) []Item {
	return []Item{
		{ID: "p1", Kind: "plan", State: "planned", Delivery: mode},
		{ID: "t2", Kind: "task", Plan: "p1", State: "todo", Depends: []string{"t5"}},
		{ID: "t3", Kind: "task", Plan: "p1", State: "todo"},
		{ID: "p4", Kind: "plan", State: "planned"},
		{ID: "t5", Kind: "task", Plan: "p4", State: "todo", Depends: []string{"t3"}},
	}
}

func TestDependencyCyclesCountWhatPlanDeliveryInduces(t *testing.T) {
	t.Parallel()
	if got := DependencyCycles(crossing(DeliveryTask)); len(got) != 0 {
		t.Fatalf("task delivery has no cycle: %v", got)
	}
	if got := DependencyCycles(crossing(DeliveryPlan)); !slices.Equal(got, []string{"t2", "t5"}) {
		t.Fatalf("plan delivery's cycle: %v", got)
	}
	integrated := crossing(DeliveryPlan)
	integrated[2].State, integrated[2].Integrated = "done", &TaskIntegration{Commit: sha('b')}
	if got := DependencyCycles(integrated); !slices.Equal(got, []string{"t2", "t5"}) {
		t.Fatalf("an integrated task still holds its outside consumer: %v", got)
	}
	delivered := slices.Clone(integrated)
	delivered[0].State = "done"
	if got := DependencyCycles(delivered); len(got) != 0 {
		t.Fatalf("a delivered plan holds nothing: %v", got)
	}
	local := []Item{{ID: "p1", Kind: "plan", Delivery: DeliveryPlan}, {ID: "t2", Kind: "task", Plan: "p1", Depends: []string{"t3"}}, {ID: "t3", Kind: "task", Plan: "p1"}}
	if got := DependencyCycles(local); len(got) != 0 {
		t.Fatalf("a local dependency induces nothing: %v", got)
	}
}

// crossPlans is two plans of gated repository repo: p, in mode, with tasks
// a and b, and q, in task delivery, whose task x depends on b.
func crossPlans(t *testing.T, s Service, repo Item, mode string) (p, a, b, q, x Item) {
	t.Helper()
	p = newPlan(t, s, repo.ID, mode)
	a = taskAfter(t, s, repo.ID, p.ID)
	b = taskAfter(t, s, repo.ID, p.ID)
	q = newPlan(t, s, repo.ID, DeliveryTask)
	x = taskAfter(t, s, repo.ID, q.ID, b.ID)
	return p, a, b, q, x
}

func TestEditsAndWaitsRefuseACycleOnlyPlanDeliveryMakes(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	_, a, _, _, x := crossPlans(t, s, repo, DeliveryTask)
	edited := call(t, s, op, Request{Op: "edit", ID: a.ID, Version: a.Version, Item: Item{Title: a.Title, Body: a.Body, Depends: []string{x.ID}}}).Item
	if !slices.Equal(edited.Depends, []string{x.ID}) {
		t.Fatalf("task delivery allows the crossing: %+v", edited)
	}

	p, a, _, _, x := crossPlans(t, s, repo, DeliveryPlan)
	reject(t, s, op, Request{Op: "edit", ID: a.ID, Version: a.Version, Item: Item{Title: a.Title, Body: a.Body, Depends: []string{x.ID}}}, 400)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: p.Repo, Plan: p.ID, Title: "Late", Body: "## Outcome\nx\n## Tests\ny", Depends: []string{x.ID}}}, 400)

	// A plan that waits on one task of a plan in plan delivery waits for
	// all of it, so a wait task delivery allows is a cycle.
	for mode, status := range map[string]int{DeliveryPlan: 400, DeliveryTask: 0} {
		p := newPlan(t, s, repo.ID, mode)
		a := taskAfter(t, s, repo.ID, p.ID)
		q := approvedPlan(t, s, repo.ID, "Waits")
		y := taskAfter(t, s, repo.ID, q.ID)
		taskAfter(t, s, repo.ID, p.ID, y.ID)
		run := Request{Op: "run", ID: q.ID, Item: Item{After: []string{a.ID}}}
		if status != 0 {
			reject(t, s, op, run, status)
		} else {
			call(t, s, op, run)
		}
	}
}

func TestChangingToPlanDeliveryRefusesTheCycleItWouldMake(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, a, _, _, x := crossPlans(t, s, repo, DeliveryTask)
	call(t, s, op, Request{Op: "edit", ID: a.ID, Version: a.Version, Item: Item{Title: a.Title, Body: a.Body, Depends: []string{x.ID}}})
	reject(t, s, op, Request{Op: "delivery", ID: p.ID, Version: p.Version, Item: Item{Delivery: DeliveryPlan}}, 409)
	if got := itemOf(t, s, p.ID); got.Delivery != DeliveryTask {
		t.Fatalf("a refused change was stored: %+v", got)
	}
}

func TestOutsideConsumersWaitForDeliveryWhileLocalOnesFollowIntegration(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	q := newPlan(t, d.s, d.repo.ID, DeliveryTask)
	x := taskAfter(t, d.s, d.repo.ID, q.ID, d.one.ID)
	approve(t, d.s, q)
	call(t, d.s, op, Request{Op: "run", ID: q.ID})
	byTask := runPlan(t, d.s, approvedPlan(t, d.s, d.repo.ID, "After a task").ID, d.two.ID)
	byPlan := runPlan(t, d.s, approvedPlan(t, d.s, d.repo.ID, "After the plan").ID, d.plan.ID)

	tip := byte('a')
	for _, task := range []Item{d.one, d.two, d.acc} {
		a := d.review(t, task)
		ev := evidence(tip, tip+1)
		if task.ID == d.acc.ID {
			ev.Scope = ScopeFull
		}
		req := call(t, d.s, a, integrate(task.ID, ev)).Updates[0]
		if err := d.s.RecordIntegrated(task.ID, req.ID, sha(tip), "pushed"); err != nil {
			t.Fatal(err)
		}
		tip++
	}
	reject(t, d.s, op, Request{Op: "claim", ID: x.ID, Body: "devbox", State: "claude"}, 409)
	if started := startWaiting(t, d.s); len(started) != 0 {
		t.Fatalf("plans started on integration alone: %v", started)
	}
	var blocked bool
	_ = d.s.Store.Read(t.Context(), func(tx *Tx) error { blocked = !Satisfied(tx, q.ID, tx.item(d.one.ID)); return nil })
	if !blocked {
		t.Fatal("an integrated task satisfies a consumer outside its plan")
	}

	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.State = "done" }) // the verified delivery
	dispatch(t, d.s, x)
	if started := startWaiting(t, d.s); !slices.Equal(started, []string{byTask.ID, byPlan.ID}) {
		t.Fatalf("delivery started %v, want %s and %s", started, byTask.ID, byPlan.ID)
	}
}

func TestAPlanViewCarriesThePlanOfAnIntegratedDependency(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	q := newPlan(t, d.s, d.repo.ID, DeliveryTask)
	x := taskAfter(t, d.s, d.repo.ID, q.ID, d.one.ID)
	before := call(t, d.s, op, Request{Op: "plan-view", ID: q.ID}).Items
	if slices.ContainsFunc(before, func(i Item) bool { return i.ID == d.plan.ID }) {
		t.Fatalf("an unintegrated dependency brought its plan: %v", idsOf(before))
	}
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"); err != nil {
		t.Fatal(err)
	}
	after := call(t, d.s, op, Request{Op: "plan-view", ID: q.ID}).Items
	if !slices.Equal(idsOf(after), []string{q.ID, d.repo.ID, x.ID, d.one.ID, d.plan.ID}) {
		t.Fatalf("the plan view: %v", idsOf(after))
	}
}
