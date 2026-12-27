package ui

import (
	"reflect"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func fixtureRepos() []control.Item {
	return []control.Item{
		{ID: "r9", Kind: "repo", Slug: "acme/web", Title: "Web"},
		{ID: "r1", Kind: "repo", Slug: "dinoderek/engine", Title: "Engine"},
	}
}

func fixturePlans() []control.Item {
	return []control.Item{
		{ID: "p24", Kind: "plan", Repo: "r1", Title: "Control server rollout", State: "planned", Status: "executing", Coordinating: true},
		{ID: "p3", Kind: "plan", Repo: "r9", Title: "Checkout redesign", State: "prepare"},
		{ID: "p10", Kind: "plan", Repo: "r1", Title: "Dashboard", State: "done"},
		{ID: "p11", Kind: "plan", Repo: "r9", Title: "Engine-powered search", State: "planned", Status: "executing"},
	}
}

func ids(rows []PlanRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func TestPlanListFilters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		filter Filter
		want   []string
	}{
		{name: "everything, by number", want: []string{"p3", "p10", "p11", "p24"}},
		{name: "repo", filter: Filter{Repo: "r9"}, want: []string{"p3", "p11"}},
		{name: "state", filter: Filter{State: "executing"}, want: []string{"p11", "p24"}},
		{name: "state filters on the status, not the stored state", filter: Filter{State: "planned"}, want: []string{}},
		{name: "repo and state combine", filter: Filter{Repo: "r1", State: "executing"}, want: []string{"p24"}},
		{name: "title, case-insensitive", filter: Filter{Query: "ROLLOUT"}, want: []string{"p24"}},
		{name: "repo slug", filter: Filter{Query: "acme/"}, want: []string{"p3", "p11"}},
		{name: "plan ID", filter: Filter{Query: " P10 "}, want: []string{"p10"}},
		{name: "query matches title and slug", filter: Filter{Query: "engine"}, want: []string{"p10", "p11", "p24"}},
		{name: "query with filters", filter: Filter{Repo: "r9", State: "executing", Query: "engine"}, want: []string{"p11"}},
		{name: "all is every plan", filter: Filter{State: "all"}, want: []string{"p3", "p10", "p11", "p24"}},
		{name: "running is the coordinated plans", filter: Filter{State: "running"}, want: []string{"p24"}},
		{name: "zero results", filter: Filter{Repo: "r1", Query: "checkout"}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := planList(fixtureRepos(), fixturePlans(), tc.filter)
			if !reflect.DeepEqual(ids(got.Plans), tc.want) {
				t.Fatalf("plans = %v, want %v", ids(got.Plans), tc.want)
			}
			if got.Total != 4 {
				t.Fatalf("total = %d, want every loaded plan", got.Total)
			}
		})
	}
}

func TestPlanListFacets(t *testing.T) {
	got := planList(fixtureRepos(), fixturePlans(), Filter{})
	if want := []string{"prepare", "approved", "waiting", "planned", "executing", "blocked", "done", "cancelled"}; !reflect.DeepEqual(got.States, want) {
		t.Fatalf("states = %v, want %v", got.States, want)
	}
	if want := []Repo{{ID: "r1", Slug: "dinoderek/engine", Title: "Engine"}, {ID: "r9", Slug: "acme/web", Title: "Web"}}; !reflect.DeepEqual(got.Repos, want) {
		t.Fatalf("repos = %v, want %v", got.Repos, want)
	}
	if got.Plans[0].Slug != "acme/web" {
		t.Fatalf("plan row = %+v, want its repository slug", got.Plans[0])
	}
	odd := planList(nil, []control.Item{{ID: "p1", Kind: "plan", State: "paused"}}, Filter{})
	if odd.States[len(odd.States)-1] != "paused" {
		t.Fatalf("states = %v, want a status the server reports offered too", odd.States)
	}
	waiting := planList(nil, []control.Item{{ID: "p5", Kind: "plan", State: "approved", Status: "waiting", After: []string{"p3", "t4"}}}, Filter{})
	if row := waiting.Plans[0]; row.State != "waiting" || !reflect.DeepEqual(row.After, []string{"p3", "t4"}) {
		t.Fatalf("waiting plan row = %+v, want its status and what it waits on", row)
	}
	empty := planList(nil, nil, Filter{})
	if empty.Plans == nil || empty.Repos == nil || empty.States == nil || empty.Total != 0 {
		t.Fatalf("empty list = %+v, want empty arrays", empty)
	}
}

func TestPlanListSorts(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC) }
	plans := fixturePlans()
	// Created in number order; changed most recently p3, then p24, p10, p11.
	for i, times := range [][2]int{{4, 8}, {1, 9}, {2, 5}, {3, 6}} {
		plans[i].Created, plans[i].Updated = at(times[0]), at(times[1])
	}
	plans = append(plans, control.Item{ID: "p2", Kind: "plan", Repo: "r1", Title: "Untimed", State: "done"})
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"", []string{"p3", "p24", "p11", "p10", "p2"}},
		{"updated", []string{"p3", "p24", "p11", "p10", "p2"}},
		{"unknown", []string{"p3", "p24", "p11", "p10", "p2"}},
		{"created", []string{"p24", "p11", "p10", "p3", "p2"}},
		{"repo", []string{"p3", "p11", "p24", "p10", "p2"}},
	} {
		got := planList(fixtureRepos(), plans, Filter{Sort: tc.sort})
		if !reflect.DeepEqual(ids(got.Plans), tc.want) {
			t.Errorf("sort %q = %v, want %v", tc.sort, ids(got.Plans), tc.want)
		}
	}
	row := planList(nil, plans[:1], Filter{}).Plans[0]
	if !row.Running || !row.Created.Equal(at(4)) || !row.Updated.Equal(at(8)) {
		t.Fatalf("row = %+v, want the plan's coordination and times", row)
	}
}

func TestGroup(t *testing.T) {
	for _, tc := range []struct {
		state                            string
		active, waiting, held, unplanned bool
		want                             string
	}{
		{state: "done", want: groupDone},
		{state: "done", waiting: true, want: groupDone},
		{state: "failed", want: groupBlocked},
		{state: "needs-human", active: true, want: groupBlocked},
		{state: "running", want: groupInProgress},
		{state: "in-review", want: groupInProgress},
		{state: "todo", active: true, want: groupInProgress},
		{state: "running", waiting: true, want: groupInProgress},
		{state: "todo", waiting: true, want: groupBlocked},
		{state: "todo", want: groupReady},
		{state: "prepare", want: groupBlocked},
		{state: "todo", unplanned: true, want: groupBlocked},
		{state: "running", unplanned: true, want: groupInProgress},
		{state: "todo", held: true, want: groupBlocked},
		{state: "running", held: true, want: groupInProgress},
		{state: "done", held: true, want: groupDone},
		{state: "cancelled", want: groupDone},
	} {
		if got := group(tc.state, tc.active, tc.waiting, tc.held, !tc.unplanned); got != tc.want {
			t.Errorf("group(%q, active %t, waiting %t, held %t, approved %t) = %q, want %q", tc.state, tc.active, tc.waiting, tc.held, !tc.unplanned, got, tc.want)
		}
	}
}

// fixtureView is a plan view: the plan, its repository, its tasks and their
// prerequisites, two in other plans.
func fixtureView() []control.Item {
	return []control.Item{
		{ID: "p24", Kind: "plan", Repo: "r1", Title: "Control server rollout", State: "planned", Status: "executing", ApprovedVersion: 2},
		{ID: "r1", Kind: "repo", Slug: "dinoderek/engine"},
		{ID: "t30", Kind: "task", Plan: "p24", Title: "Acceptance", State: "todo", Depends: []string{"t26", "t28", "t29"}},
		{ID: "t26", Kind: "task", Plan: "p24", Title: "Store", State: "done"},
		{ID: "t28", Kind: "task", Plan: "p24", Title: "API", State: "running", Attempt: "a40", Depends: []string{"t26", "t5"}},
		{ID: "t29", Kind: "task", Plan: "p24", Title: "Review", State: "in-review", Attempt: "a41"},
		{ID: "t31", Kind: "task", Plan: "p24", Title: "Docs", State: "todo", Depends: []string{"t26"}},
		{ID: "t32", Kind: "task", Plan: "p24", Title: "Migrate", State: "todo", Depends: []string{"t7"}},
		{ID: "t33", Kind: "task", Plan: "p24", Title: "Retry me", State: "failed", Attempt: "a39"},
		{ID: "t7", Kind: "task", Plan: "p2", Title: "Schema in another plan", State: "in-review"},
		{ID: "t5", Kind: "task", Plan: "p3", Title: "Fix in another plan", State: "todo"},
	}
}

func fixtureAttempts() []control.Attempt {
	return []control.Attempt{
		{ID: "a39", Item: "t33", Host: "mac", State: "ended"},
		{ID: "a40", Item: "t28", Host: "devbox", State: "running"},
		{ID: "a41", Item: "t29", Host: "mac", State: "waiting"},
		{ID: "a42", Item: "t7", Host: "devbox", State: "running"},
	}
}

func TestPlanDetail(t *testing.T) {
	got := planDetail("p24", fixtureView(), fixtureAttempts(), nil)
	if want := (PlanRow{ID: "p24", Repo: "r1", Slug: "dinoderek/engine", Title: "Control server rollout", State: "executing"}); !reflect.DeepEqual(got.Plan, want) {
		t.Fatalf("plan = %+v, want %+v", got.Plan, want)
	}
	if want := (Counts{Done: 1, InProgress: 2, Ready: 1, Blocked: 3}); got.Counts != want {
		t.Fatalf("counts = %+v, want %+v", got.Counts, want)
	}
	acts := func(a ...string) Controls { return Controls{Actions: append([]string{}, a...)} }
	want := []TaskRow{
		{ID: "t26", Title: "Store", State: "done", Group: groupDone, Waiting: []Prerequisite{}, Controls: acts()},
		{ID: "t28", Title: "API", State: "running", Group: groupInProgress, Host: "devbox", Controls: acts("task-stop"),
			Waiting: []Prerequisite{{ID: "t5", Title: "Fix in another plan", State: "todo", Plan: "p3"}}},
		{ID: "t29", Title: "Review", State: "in-review", Group: groupInProgress, Host: "mac", Waiting: []Prerequisite{}, Controls: acts("task-stop")},
		{ID: "t30", Title: "Acceptance", State: "todo", Group: groupBlocked, Controls: acts("complete-external"), Waiting: []Prerequisite{
			{ID: "t28", Title: "API", State: "running", Plan: "p24"}, {ID: "t29", Title: "Review", State: "in-review", Plan: "p24"}}},
		{ID: "t31", Title: "Docs", State: "todo", Group: groupReady, Waiting: []Prerequisite{}, Controls: acts("complete-external")},
		{ID: "t32", Title: "Migrate", State: "todo", Group: groupBlocked, Controls: acts("complete-external"),
			Waiting: []Prerequisite{{ID: "t7", Title: "Schema in another plan", State: "in-review", Plan: "p2"}}},
		{ID: "t33", Title: "Retry me", State: "failed", Group: groupBlocked, Waiting: []Prerequisite{}, Controls: acts("retry", "complete-external")},
	}
	if !reflect.DeepEqual(got.Controls, acts("run")) {
		t.Fatalf("plan controls = %+v, want run for an approved plan that is not coordinating", got.Controls)
	}
	if !reflect.DeepEqual(got.Tasks, want) {
		t.Fatalf("tasks =\n%+v\nwant\n%+v", got.Tasks, want)
	}
}

// An operator-held todo task is not ready: nothing dispatches it.
func TestPlanDetailShowsAHeldTaskAsBlocked(t *testing.T) {
	view := fixtureView()
	for i := range view {
		if view[i].ID == "t31" {
			view[i].Held = true
		}
	}
	got := planDetail("p24", view, fixtureAttempts(), nil)
	if want := (Counts{Done: 1, InProgress: 2, Blocked: 4}); got.Counts != want {
		t.Fatalf("counts = %+v, want %+v", got.Counts, want)
	}
}

// A dropped task keeps its row and counts for nothing.
func TestPlanDetailCountsNoDroppedTask(t *testing.T) {
	view := fixtureView()
	for i := range view {
		if view[i].ID == "t33" {
			view[i].State = control.StateCancelled
		}
	}
	got := planDetail("p24", view, fixtureAttempts(), nil)
	if want := (Counts{Done: 1, InProgress: 2, Ready: 1, Blocked: 2}); got.Counts != want {
		t.Fatalf("counts = %+v, want %+v", got.Counts, want)
	}
	if last := got.Tasks[len(got.Tasks)-1]; last.ID != "t33" || last.Group != groupDone || len(last.Actions) != 0 {
		t.Fatalf("the dropped task's row %+v", last)
	}
}

func TestPlanDetailEdges(t *testing.T) {
	empty := planDetail("p24", fixtureView()[:2], nil, nil)
	if empty.Tasks == nil || len(empty.Tasks) != 0 || empty.Counts != (Counts{}) {
		t.Fatalf("plan without tasks = %+v, want an empty table", empty)
	}
	missing := planDetail("p1", []control.Item{
		{ID: "p1", Kind: "plan", Repo: "r1", State: "planned"},
		{ID: "t2", Kind: "task", Plan: "p1", State: "todo", Depends: []string{"t99"}},
	}, nil, nil)
	unapproved := fixtureView()
	unapproved[0].State, unapproved[0].ApprovedVersion = "prepare", 0
	if got := planDetail("p24", unapproved, fixtureAttempts(), nil).Counts; got != (Counts{Done: 1, InProgress: 2, Blocked: 4}) {
		t.Fatalf("unapproved plan counts = %+v, want its queued task blocked on approval", got)
	}
	if w := missing.Tasks[0].Waiting; len(w) != 1 || w[0].State != "unknown" || missing.Tasks[0].Group != groupBlocked {
		t.Fatalf("unreadable prerequisite = %+v, want a blocker in unknown state", missing.Tasks[0])
	}
}

// A task whose dispatch its host refused shows the server's status line, at
// the fixed time it names, and offers stop and move; one whose launch is in
// flight again offers neither.
func TestPlanDetailShowsARefusedDispatchWithStopAndMove(t *testing.T) {
	since := time.Date(2026, 12, 5, 0, 45, 20, 0, time.UTC)
	refused := control.Attempt{ID: "a43", Item: "t31", Host: "devbox", State: "dispatching", RefusedSince: since, Refusals: 3, Refusal: "the worktree is locked"}
	view := fixtureView()
	for i := range view {
		if view[i].ID == "t31" {
			view[i].State, view[i].Attempt, view[i].Status = "running", refused.ID, control.DispatchStatus(refused)
		}
	}
	row := func(attempts []control.Attempt) TaskRow {
		for _, r := range planDetail("p24", view, attempts, nil).Tasks {
			if r.ID == "t31" {
				return r
			}
		}
		t.Fatal("no row for t31")
		return TaskRow{}
	}
	got := row(append(fixtureAttempts(), refused))
	if want := "dispatching (refused 3 times since 2026-12-05T00:45:20Z: the worktree is locked)"; got.State != want || got.Group != groupInProgress || got.Host != "devbox" {
		t.Errorf("row %+v, want state %q in progress on devbox", got, want)
	}
	if !reflect.DeepEqual(got.Actions, []string{"task-stop", "move"}) {
		t.Errorf("actions %v, want stop and move", got.Actions)
	}
	refused.Launching = true
	if got = row(append(fixtureAttempts(), refused)); !reflect.DeepEqual(got.Actions, []string{}) {
		t.Errorf("a launch in flight offers %v, want nothing", got.Actions)
	}
}

// A task of another plan in plan delivery that is integrated, but not yet
// delivered, still holds a task waiting on it; its plan's delivery frees it.
func TestPlanDetailWaitsOnAnIntegratedTaskUntilItsPlanIsDelivered(t *testing.T) {
	view := fixtureView()
	integrated := control.Item{ID: "t7", Kind: "task", Plan: "p2", Title: "Schema in another plan", State: "done", Integrated: &control.TaskIntegration{Commit: "c"}}
	view[9] = integrated
	waiting := func(view []control.Item) []Prerequisite {
		for _, r := range planDetail("p24", view, fixtureAttempts(), nil).Tasks {
			if r.ID == "t32" {
				return r.Waiting
			}
		}
		return nil
	}
	if w := waiting(view); len(w) != 1 || w[0].ID != "t7" || w[0].State != "done" {
		t.Fatalf("waiting on an integrated task = %+v", w)
	}
	view = append(view, control.Item{ID: "p2", Kind: "plan", State: "done"})
	if w := waiting(view); len(w) != 0 {
		t.Fatalf("waiting on a delivered plan's task = %+v", w)
	}
}

func TestPlanDetailCarriesTheServersDeliveryFacts(t *testing.T) {
	view := fixtureView()
	if d := planDetail("p24", view, fixtureAttempts(), nil); d.Delivery != nil {
		t.Fatalf("a task-delivery plan shows delivery progress: %+v", d.Delivery)
	}
	progress := &control.DeliveryProgress{Branch: "engine-delivery/p24-0a1b2c3d", Tasks: 4, Integrated: 1,
		Waiting: []control.DeliveryWait{{Reason: control.WaitIntegration, Task: "t32"}}}
	for i, it := range view {
		switch it.ID {
		case "p24":
			view[i].Delivery, view[i].Progress = control.DeliveryPlan, progress
		case "t32":
			view[i].DeliveryWait = control.WaitIntegration
		case "t31":
			view[i].Landed = control.LandedIntegrated
		}
	}
	d := planDetail("p24", view, fixtureAttempts(), nil)
	if d.Delivery != progress {
		t.Fatalf("the plan's delivery %+v, want the server's", d.Delivery)
	}
	rows := map[string]TaskRow{}
	for _, r := range d.Tasks {
		rows[r.ID] = r
	}
	if rows["t31"].Landed != control.LandedIntegrated || rows["t32"].DeliveryWait != control.WaitIntegration || rows["t33"].Landed != "" {
		t.Fatalf("task rows %+v", d.Tasks)
	}
}

func TestOneShotPlanListAndInboxUseTaskName(t *testing.T) {
	t.Parallel()
	plan := control.Item{ID: "p2", Kind: "plan", Repo: "r1", OneShot: true, DisplayTask: "t3", Name: "eng-go-p2", Coordinating: true}
	task := control.Item{ID: "t3", Kind: "task", Repo: "r1", Plan: plan.ID, Title: "Run", Name: "eng-go-t3", Priority: "P0", State: "needs-human"}
	c := &recorder{aggregates: true, reply: func(r control.Request) (control.Response, error) {
		if r.Op == "get" {
			if r.ID == plan.ID {
				return control.Response{Item: &plan}, nil
			}
			if r.ID == task.ID {
				return control.Response{Item: &task}, nil
			}
		}
		return control.Response{Items: []control.Item{plan, task}, Updates: []control.Update{{ID: 1, Kind: "ask", Item: plan.ID, RequiresReply: true}}}, nil
	}}
	up := newUpstream(c, time.Now, t.Logf)
	panel, status := up.item(t.Context(), plan.ID)
	if status != 200 || panel.Data.(ItemDetail).ID != task.ID {
		t.Fatal(panel)
	}
	got := up.overview(t.Context(), Filter{Query: "ENG-GO"})
	list := got.Plans.Data.(PlanList)
	if len(list.Plans) != 1 || list.Plans[0].Name != task.Name || list.Plans[0].Task != task.ID || list.Plans[0].Priority != "P0" {
		t.Fatal(list)
	}
	cards := got.Inbox.Data.(InboxList).Cards
	if len(cards) != 1 || cards[0].Name != task.Name || cards[0].Title != task.Title || cards[0].Task != task.ID || cards[0].TaskState != task.State || cards[0].Item != plan.ID || cards[0].Update != 1 {
		t.Fatal(cards)
	}
}
