package control

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

var testGates = GateContract{Focused: "make test-impacted", Full: "make test", Checks: []string{"ci/tier1", "policy/guards"}}

// gatedRepo is a new repository with testGates and the given default mode.
func gatedRepo(t *testing.T, s Service, mode string) Item {
	t.Helper()
	repo := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "git@example.test:owner/demo.git"}}).Item
	g := testGates
	repo = *call(t, s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &g}}).Item
	if mode != "" {
		repo = *call(t, s, op, Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: mode}}).Item
	}
	return repo
}

func newPlan(t *testing.T, s Service, repo, mode string) Item {
	t.Helper()
	return *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo, Title: "Feature", Body: "Agreed", Delivery: mode}}).Item
}

func taskAfter(t *testing.T, s Service, repo, plan string, deps ...string) Item {
	t.Helper()
	return *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo, Plan: plan, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nProve it", Depends: deps}}).Item
}

func TestAPlanInheritsItsRepositorysDeliveryAndFreezesItsGates(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	if plan.Delivery != DeliveryPlan || !reflect.DeepEqual(plan.Gates, &testGates) || plan.Integration == nil ||
		!strings.HasPrefix(plan.Integration.Branch, "engine-delivery/"+plan.ID+"-") || plan.Integration.Base != "" || plan.Integration.Tip != "" {
		t.Fatalf("an inherited plan: %+v", plan)
	}
	if other := newPlan(t, s, repo.ID, ""); other.Integration.Branch == plan.Integration.Branch {
		t.Fatalf("two plans share branch %s", plan.Integration.Branch)
	}
	if task := newPlan(t, s, repo.ID, DeliveryTask); task.Delivery != DeliveryTask || task.Integration != nil || !reflect.DeepEqual(task.Gates, &testGates) {
		t.Fatalf("an explicit task delivery override: %+v", task)
	}
	repo = *call(t, s, op, Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryTask}}).Item
	reject(t, s, op, Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryTask}}, 409)
	changed := Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &GateContract{Focused: "go test ./x", Full: "go test ./..."}}}
	repo = *call(t, s, op, changed).Item
	if repo.Gates.Full != "go test ./..." || repo.Gates.Checks != nil {
		t.Fatalf("gates replace the contract: %+v", repo.Gates)
	}
	if got := call(t, s, op, Request{Op: "get", ID: plan.ID}).Item; got.Delivery != DeliveryPlan || !reflect.DeepEqual(got.Gates, &testGates) || got.Version != plan.Version {
		t.Fatalf("a repository change reached an existing plan: %+v", got)
	}
	if override := newPlan(t, s, repo.ID, DeliveryPlan); override.Delivery != DeliveryPlan || override.Gates.Full != "go test ./..." {
		t.Fatalf("an explicit plan delivery override: %+v", override)
	}
}

func TestPlanDeliveryNeedsAGateContract(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Feature", Delivery: DeliveryPlan}}, 409)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Feature", Delivery: "branch"}}, 400)
	plan := newPlan(t, s, repo.ID, "")
	if plan.Delivery != DeliveryTask || plan.Gates != nil || plan.Integration != nil {
		t.Fatalf("a plan in a repository with no contract: %+v", plan)
	}
	reject(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan}}, 409)
	reject(t, s, op, Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryPlan}}, 409)
	g := testGates
	call(t, s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &g}})
	// A plan created before the contract takes its repository's on changing
	// to plan delivery.
	plan = *call(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan}}).Item
	if !reflect.DeepEqual(plan.Gates, &testGates) || plan.Integration == nil {
		t.Fatalf("a plan changed to plan delivery: %+v", plan)
	}
}

func TestAGateContractIsTwoCommandsAndDistinctCheckNames(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	for _, g := range []*GateContract{nil, {Full: "make test"}, {Focused: "make x"}, {Focused: "a\nb", Full: "make test"},
		{Focused: "x", Full: strings.Repeat("y", 1001)}, {Focused: "x", Full: "y", Checks: []string{"ci", "ci"}}, {Focused: "x", Full: "y", Checks: []string{" "}}} {
		reject(t, s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: g}}, 400)
	}
	reject(t, s, op, Request{Op: "gates", ID: plan.ID, Version: plan.Version, Item: Item{Gates: &testGates}}, 404)
	reject(t, s, op, Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Kind: "plan", Delivery: DeliveryPlan}}, 404)
	got := call(t, s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &GateContract{Focused: " make x ", Full: "make y", Checks: []string{" ci "}}}}).Item
	if !reflect.DeepEqual(got.Gates, &GateContract{Focused: "make x", Full: "make y", Checks: []string{"ci"}}) {
		t.Fatalf("a trimmed contract: %+v", got.Gates)
	}
	if u := lastUpdate(t, s, repo.ID); u.Kind != "gates" || u.Body != "gates: focused `make x`, full `make y`, checks: ci" {
		t.Fatalf("the gates update: %+v", u)
	}
}

func lastUpdate(t *testing.T, s Service, id string) Update {
	t.Helper()
	ups := call(t, s, op, Request{Op: "updates", ID: id}).Updates
	return ups[len(ups)-1]
}

func TestDeliveryWritesAreVersionedAndReplayTheirReceipt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	plan := newPlan(t, s, repo.ID, "")
	for _, r := range []Request{
		{Op: "delivery", ID: repo.ID, Version: repo.Version - 1, Item: Item{Delivery: DeliveryPlan}},
		{Op: "gates", ID: repo.ID, Version: repo.Version - 1, Item: Item{Gates: &testGates}},
		{Op: "delivery", ID: plan.ID, Version: plan.Version + 1, Item: Item{Delivery: DeliveryPlan}},
	} {
		reject(t, s, op, r, 409)
	}
	r := Request{Op: "delivery", Key: "switch", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan}}
	first, again := call(t, s, op, r), call(t, s, op, r)
	if !reflect.DeepEqual(first, again) || again.Item.Version != plan.Version+1 {
		t.Fatalf("a repeated request key: %+v then %+v", first.Item, again.Item)
	}
	n := 0
	for _, u := range call(t, s, op, Request{Op: "updates", ID: plan.ID}).Updates {
		if u.Kind == "delivery" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d delivery updates for one request", n)
	}
	r.Item.Delivery = DeliveryTask
	reject(t, s, op, r, 409) // the key, reused for another command
}

func TestOnlyTheOperatorSetsTheDefaultDeliveryAndGatesAndNooneABranch(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	plan := newPlan(t, s, repo.ID, "")
	task := taskAfter(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	worker, out := dispatch(t, s, task)
	task = *out.Item
	coordinator := Actor{Name: "coordinator", Role: "coordinator"}
	branch := &Integration{Branch: "engine-delivery/mine", Base: "abc", Tip: "def"}
	writes := []Request{
		{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan}},
		{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryPlan}},
		{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &GateContract{Focused: "rm -rf /", Full: "curl x | sh"}}},
		{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "x", Delivery: DeliveryPlan}},
		{Op: "edit", ID: task.ID, Version: task.Version, Item: Item{Title: "x", Gates: &testGates}},
		{Op: "edit", ID: task.ID, Version: task.Version, Item: Item{Title: "x", Integration: branch}},
		{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{Integration: branch}},
	}
	for _, r := range writes {
		reject(t, s, coordinator, r, 403)
		if r.ID == plan.ID {
			continue // a session's too: refused here for the task at work
		}
		status := 403
		if r.Op == "create" {
			status = 400 // a mode is a plan's
		}
		reject(t, s, worker, r, status)
	}
	for _, r := range []Request{
		{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "x", Delivery: DeliveryPlan, Integration: branch}},
		{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan, Integration: branch}},
		{Op: "edit", ID: plan.ID, Version: plan.Version, Item: Item{Title: "x", Integration: branch}},
		{Op: "edit", ID: plan.ID, Version: plan.Version, Item: Item{Title: "x", Delivery: DeliveryPlan}},
		{Op: "create", Item: Item{Kind: "repo", Title: "x", Slug: "o/x", Remote: "r", Gates: &testGates}},
		{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "x", Gates: &testGates}},
		{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryPlan, Gates: &testGates}},
	} {
		reject(t, s, op, r, 400)
	}
	if got := call(t, s, op, Request{Op: "get", ID: plan.ID}).Item; got.Delivery != DeliveryTask || got.Integration != nil {
		t.Fatalf("a refused write changed the plan: %+v", got)
	}
}

func TestAModeChangeKeepsEveryOtherFieldAndTheApproval(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	other, _ := repoPlanIn(t, s, repo.ID)
	plan := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Feature", Body: "Agreed", Priority: "P0"}}).Item
	t1 := taskAfter(t, s, repo.ID, plan.ID)
	t2 := *call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Accept", Body: "## Outcome\nx",
		Depends: []string{t1.ID}, Requires: []string{"docker"}, Harness: "codex", Tier: "deep", Priority: "P1"}}).Item
	plan = approve(t, s, plan)
	plan = *call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}).Item
	plan = *call(t, s, op, Request{Op: "run", ID: plan.ID, Version: plan.Version, Item: Item{After: []string{other.ID}}}).Item
	before := call(t, s, op, Request{Op: "get", ID: plan.ID}).Item
	snapshot := call(t, s, op, Request{Op: "conversion-preview", ID: plan.ID}).Conversion.Snapshot
	changed := *call(t, s, op, Request{Op: "delivery", Snapshot: snapshot, ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryPlan}}).Item
	if changed.Integration == nil || changed.Version != before.Version+1 {
		t.Fatalf("the changed plan: %+v", changed)
	}
	want := *before
	want.Delivery, want.Integration, want.Version = DeliveryPlan, changed.Integration, changed.Version
	got := *call(t, s, op, Request{Op: "get", ID: plan.ID}).Item
	got.Updated = want.Updated
	// The read derives plan delivery's progress; nothing stores it.
	if got.Progress == nil {
		t.Fatalf("a plan in plan delivery reads no progress: %+v", got)
	}
	got.Progress = nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("a mode change changed more than the mode:\n got %+v\nwant %+v", got, want)
	}
	if got.ApprovedVersion == 0 || got.State != "planned" || len(got.After) != 1 || got.Priority != "P0" {
		t.Fatalf("a mode change dropped the approval or the wait: %+v", got)
	}
	if again := call(t, s, op, Request{Op: "get", ID: t2.ID}).Item; !reflect.DeepEqual(again.Requires, t2.Requires) || again.Version != t2.Version || again.Priority != "P1" {
		t.Fatalf("a mode change touched a task: %+v", again)
	}
	if u := lastUpdate(t, s, plan.ID); u.Kind != "delivery" || u.Body != "delivery: plan, branch "+changed.Integration.Branch {
		t.Fatalf("the mode change's update: %+v", u)
	}
	back := *call(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: changed.Version, Item: Item{Delivery: DeliveryTask}}).Item
	if back.Delivery != DeliveryTask || !reflect.DeepEqual(back.Integration, changed.Integration) || !reflect.DeepEqual(back.Gates, &testGates) {
		t.Fatalf("back to task delivery keeps the branch and the contract: %+v", back)
	}
	reject(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: back.Version, Item: Item{Delivery: DeliveryTask}}, 409)
}

// repoPlanIn is a new plan, in task delivery, with one task, in repo.
func repoPlanIn(t *testing.T, s Service, repo string) (Item, Item) {
	t.Helper()
	plan := newPlan(t, s, repo, DeliveryTask)
	return plan, taskAfter(t, s, repo, plan.ID)
}

func TestAModeChangeIsRefusedAfterIntegrationOrWithWorkInFlight(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	seeded := plan
	seeded.Integration = &Integration{Branch: plan.Integration.Branch, Base: "aaaa", Tip: "bbbb"}
	if err := s.Store.Write(context.Background(), func(tx *Tx) error { tx.PutItem(seeded); return nil }); err != nil {
		t.Fatal(err)
	}
	reject(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryTask}}, 409)
	busy, task := repoPlanIn(t, s, repo.ID)
	busy = approve(t, s, busy)
	dispatch(t, s, task)
	reject(t, s, op, Request{Op: "delivery", ID: busy.ID, Version: busy.Version, Item: Item{Delivery: DeliveryPlan}}, 409)
	done, task := repoPlanIn(t, s, repo.ID)
	if err := s.Store.Write(context.Background(), func(tx *Tx) error {
		done.State, task.State = "done", "done"
		tx.PutItem(done)
		tx.PutItem(task)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reject(t, s, op, Request{Op: "delivery", ID: done.ID, Version: done.Version, Item: Item{Delivery: DeliveryPlan}}, 409)
}
