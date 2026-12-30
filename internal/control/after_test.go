package control

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// approvedPlan is a new approved plan of repo.
func approvedPlan(t *testing.T, s Service, repo, title string) Item {
	t.Helper()
	plan := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo, Title: title, Body: "Requirements"}}).Item
	return approve(t, s, plan)
}

func runPlan(t *testing.T, s Service, plan string, after ...string) Item {
	t.Helper()
	return *call(t, s, op, Request{Op: "run", ID: plan, Item: Item{After: after}}).Item
}

// finish moves a plan with no tasks to done, as the coordinator does.
func finish(t *testing.T, s Service, plan string) {
	t.Helper()
	it := itemOf(t, s, plan)
	if tasks := call(t, s, op, Request{Op: "list", State: "task", ID: plan}).Items; len(tasks) == 0 {
		newTask(t, s, it.Repo, plan)
	}
	storeWrite(t, s, func(tx *Tx) {
		for _, task := range tx.ItemsOfPlan(plan) {
			task.State = "done"
			tx.PutItem(task)
		}
	})
	for _, state := range []string{"planned", "done"} {
		it := itemOf(t, s, plan)
		call(t, s, op, Request{Op: "state", ID: plan, Version: it.Version, State: state})
	}
}

func itemOf(t *testing.T, s Service, id string) Item {
	t.Helper()
	return *call(t, s, op, Request{Op: "get", ID: id}).Item
}

func startWaiting(t *testing.T, s Service) []string {
	t.Helper()
	started, err := s.StartWaiting()
	if err != nil {
		t.Fatal(err)
	}
	return started
}

// afterNotes are the coordinator's notices to the operator about plan.
func afterNotes(t *testing.T, s Service, plan string) []Update {
	t.Helper()
	var out []Update
	for _, u := range call(t, s, op, Request{Op: "updates", ID: plan}).Updates {
		if u.Author == "coordinator" && u.Recipient == "operator" {
			out = append(out, u)
		}
	}
	return out
}

func TestAPlanWaitingOnTwoPlansStartsOnlyOnceBothAreDone(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	a, b := approvedPlan(t, s, repo.ID, "A"), approvedPlan(t, s, repo.ID, "B")
	runPlan(t, s, a.ID)
	runPlan(t, s, b.ID)
	w := approvedPlan(t, s, repo.ID, "Waiter")
	waiting := runPlan(t, s, w.ID, a.ID, b.ID)
	if waiting.Coordinating || !slices.Equal(waiting.After, []string{a.ID, b.ID}) {
		t.Fatalf("run --after: %+v", waiting)
	}
	if got := startWaiting(t, s); len(got) != 0 {
		t.Fatalf("started %v before anything was done", got)
	}
	finish(t, s, a.ID)
	if got := startWaiting(t, s); len(got) != 0 || itemOf(t, s, w.ID).Coordinating {
		t.Fatalf("started %v with %s still running", got, b.ID)
	}
	finish(t, s, b.ID)
	if got := startWaiting(t, s); !slices.Equal(got, []string{w.ID}) {
		t.Fatalf("started %v, want %s", got, w.ID)
	}
	started := itemOf(t, s, w.ID)
	if !started.Coordinating || started.After != nil || started.Status != "approved" || started.Version != waiting.Version+1 {
		t.Fatalf("started plan: %+v", started)
	}
	var runs []Update
	for _, u := range call(t, s, op, Request{Op: "updates", ID: w.ID}).Updates {
		if u.Kind == "run" && u.Author == "coordinator" {
			runs = append(runs, u)
		}
	}
	if len(runs) != 1 || !strings.Contains(runs[0].Body, "started: "+a.ID+", "+b.ID+" done") {
		t.Fatalf("start updates: %+v", runs)
	}
	if got := startWaiting(t, s); len(got) != 0 {
		t.Fatalf("started %v again", got)
	}
}

func TestAStoppedPlanItWaitsOnLeavesTheWaiterWaitingWithOneNotice(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	a := approvedPlan(t, s, repo.ID, "A")
	runPlan(t, s, a.ID)
	w := approvedPlan(t, s, repo.ID, "Waiter")
	runPlan(t, s, w.ID, a.ID)
	startWaiting(t, s)
	if n := len(afterNotes(t, s, w.ID)); n != 0 {
		t.Fatalf("%d notices while %s runs", n, a.ID)
	}
	call(t, s, op, Request{Op: "stop", ID: a.ID})
	for range 3 {
		if got := startWaiting(t, s); len(got) != 0 {
			t.Fatalf("started %v", got)
		}
	}
	notes := afterNotes(t, s, w.ID)
	if len(notes) != 1 || notes[0].Notice != NoticeStuck || !strings.Contains(notes[0].Detail, a.ID+" is not running") || utf8.RuneCountInString(notes[0].Lead) > LeadRunes ||
		!strings.HasPrefix(notes[0].Lead, w.ID+" will not start: 1 of the 1 items it waits on") ||
		!strings.Contains(notes[0].Detail, "engine plan stop "+w.ID+" drops the wait") || notes[0].Next != "engine run "+w.ID || notes[0].Body != JoinParts(notes[0].Parts) {
		t.Fatalf("notices: %+v", notes)
	}
	if it := itemOf(t, s, w.ID); it.Status != "waiting" || it.Coordinating {
		t.Fatalf("waiter: %+v", it)
	}
	// Running it again and stopping it again is a new stop: told again.
	runPlan(t, s, a.ID)
	startWaiting(t, s)
	call(t, s, op, Request{Op: "stop", ID: a.ID})
	startWaiting(t, s)
	if n := len(afterNotes(t, s, w.ID)); n != 2 {
		t.Fatalf("%d notices after a second stop, want 2", n)
	}
	// Dropping the wait starts the plan at once.
	if it := runPlan(t, s, w.ID); !it.Coordinating || it.After != nil || it.AfterNotice != "" {
		t.Fatalf("run without --after: %+v", it)
	}
}

func TestAFailedOrStoppedTaskItWaitsOnIsNoticed(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, a := repoPlan(t, s)
	failed, held := newTask(t, s, repo.ID, a.ID), newTask(t, s, repo.ID, a.ID)
	a = approve(t, s, a)
	runPlan(t, s, a.ID)
	w := approvedPlan(t, s, repo.ID, "Waiter")
	runPlan(t, s, w.ID, failed.ID, held.ID)
	call(t, s, op, Request{Op: "state", ID: failed.ID, Version: failed.Version, State: "failed"})
	err := s.write(func(tx *Tx) error {
		it := tx.item(held.ID)
		it.Held = true
		tx.PutItem(it)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	startWaiting(t, s)
	notes := afterNotes(t, s, w.ID)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, failed.ID+" failed; "+held.ID+" is stopped") {
		t.Fatalf("notices: %+v", notes)
	}
	if got := stoppedReason(t, s, a.ID); got != a.ID+" has a failed task" {
		t.Fatalf("a plan with a failed task: %q", got)
	}
	retried := itemOf(t, s, failed.ID)
	call(t, s, op, Request{Op: "state", ID: failed.ID, Version: retried.Version, State: "todo"})
	if got := stoppedReason(t, s, a.ID); got != a.ID+" has a stopped task" {
		t.Fatalf("a plan with a stopped task: %q", got)
	}
	call(t, s, op, Request{Op: "drop", ID: held.ID})
	if got := stoppedReason(t, s, a.ID); got != "" {
		t.Fatalf("a plan whose stopped task was dropped: %q", got)
	}
}

// stoppedReason is whyStuck's reason for id, read in its own transaction.
func stoppedReason(t *testing.T, s Service, id string) string {
	t.Helper()
	var why string
	err := s.Store.Read(bg, func(tx *Tx) error {
		why, _ = whyStuck(tx, tx.item(id))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return why
}

func TestAWaitOnAnUnknownIDACycleOrARunningPlanIsRefused(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, own := repoPlan(t, s)
	task := newTask(t, s, repo.ID, own.ID)
	own = approve(t, s, own)
	a, b := approvedPlan(t, s, repo.ID, "A"), approvedPlan(t, s, repo.ID, "B")
	runPlan(t, s, a.ID, b.ID)
	for _, c := range []struct {
		name   string
		plan   string
		after  []string
		status int
	}{
		{"unknown ID", b.ID, []string{"p999"}, 400},
		{"a repository", b.ID, []string{repo.ID}, 400},
		{"itself", b.ID, []string{b.ID}, 400},
		{"a cycle through a waiting plan", b.ID, []string{a.ID}, 400},
		{"its own task", own.ID, []string{task.ID}, 400},
		{"no ID", b.ID, []string{""}, 400},
	} {
		t.Run(c.name, func(t *testing.T) {
			reject(t, s, op, Request{Op: "run", ID: c.plan, Item: Item{After: c.after}}, c.status)
			if it := itemOf(t, s, c.plan); it.Coordinating || it.ID == b.ID && it.After != nil {
				t.Fatalf("a refused wait changed %+v", it)
			}
		})
	}
	runPlan(t, s, b.ID)
	reject(t, s, op, Request{Op: "run", ID: b.ID, Item: Item{After: []string{own.ID}}}, 409)
	reject(t, s, op, Request{Op: "stop", ID: b.ID, Item: Item{After: []string{own.ID}}}, 400)
	unapproved := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "C", Body: "x"}}).Item
	reject(t, s, op, Request{Op: "run", ID: unapproved.ID, Item: Item{After: []string{own.ID}}}, 409)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "D", Body: "x", After: []string{own.ID}}}, 400)
}

// A wait on a plan one of whose tasks needs a task of the waiting plan would
// never start, set either way round; a wait whose path only passes a plan
// with an unrelated task that needs the waiting plan is fine.
func TestAWaitClosingACycleThroughATaskDependencyIsRefused(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	a, b, c := approvedPlan(t, s, repo.ID, "A"), approvedPlan(t, s, repo.ID, "B"), approvedPlan(t, s, repo.ID, "C")
	ta, tc1 := newTask(t, s, repo.ID, a.ID), newTask(t, s, repo.ID, c.ID)
	tb := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: b.ID, Title: "B1", Body: "x", Depends: []string{ta.ID}}}).Item
	reject(t, s, op, Request{Op: "run", ID: a.ID, Item: Item{After: []string{b.ID}}}, 400)
	reject(t, s, op, Request{Op: "run", ID: a.ID, Item: Item{After: []string{tb.ID}}}, 400)
	// C's second task needs A's, but B needs only C's first: no cycle.
	call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: c.ID, Title: "C2", Body: "x", Depends: []string{ta.ID}}})
	tb = *call(t, s, op, Request{Op: "edit", ID: tb.ID, Version: tb.Version, Item: Item{Title: "B1", Body: "x", Depends: []string{tc1.ID}}}).Item
	// A done task of A blocks nothing: B's task needing it closes no cycle.
	d := approvedPlan(t, s, repo.ID, "D")
	td := newTask(t, s, repo.ID, d.ID)
	call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: c.ID, Title: "C3", Body: "x", Depends: []string{td.ID}}})
	err := s.write(func(tx *Tx) error {
		it := tx.item(td.ID)
		it.State = "done"
		tx.PutItem(it)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	runPlan(t, s, d.ID, c.ID)
	runPlan(t, s, a.ID, b.ID)
	// With A waiting on B, a task of B may no longer need A's task.
	reject(t, s, op, Request{Op: "edit", ID: tb.ID, Version: tb.Version, Item: Item{Title: "B1", Body: "x", Depends: []string{ta.ID}}}, 400)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: b.ID, Title: "B2", Body: "x", Depends: []string{ta.ID}}}, 400)
}

func TestAStopEndsTheWaitAndAnEditKeepsIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	a, w := approvedPlan(t, s, repo.ID, "A"), approvedPlan(t, s, repo.ID, "Waiter")
	runPlan(t, s, w.ID, a.ID)
	if it := *call(t, s, op, Request{Op: "stop", ID: w.ID}).Item; it.After != nil || it.Coordinating {
		t.Fatalf("stop kept the wait: %+v", it)
	}
	waiting := runPlan(t, s, w.ID, a.ID)
	edited := *call(t, s, op, Request{Op: "edit", ID: w.ID, Version: waiting.Version, Item: Item{Title: "Waiter", Body: "new"}}).Item
	if len(edited.After) != 1 || edited.State != "approved" {
		t.Fatalf("edit dropped the wait: %+v", edited)
	}
	finish(t, s, a.ID)
	if got := startWaiting(t, s); len(got) != 1 {
		t.Fatalf("started %v after its wait ended, want the edited plan", got)
	}
}

func TestPlanListAndPsShowAWaitingPlanAndWhatItWaitsOn(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	w := approvedPlan(t, s, repo.ID, "Waiter")
	runPlan(t, s, w.ID, plan.ID)
	shown := func(items []Item) Item {
		for _, it := range items {
			if it.ID == w.ID {
				return it
			}
		}
		return Item{}
	}
	listed := shown(call(t, s, op, Request{Op: "list", State: "plan"}).Items)
	if listed.Status != "waiting" || !slices.Equal(listed.After, []string{plan.ID}) {
		t.Fatalf("plan list: %+v", listed)
	}
	ps := call(t, s, op, Request{Op: "list", State: "task", Waiting: true}).Items
	if got := shown(ps); got.Status != "waiting" || !slices.Equal(got.After, []string{plan.ID}) {
		t.Fatalf("ps: %+v", ps)
	}
	if !slices.ContainsFunc(ps, func(it Item) bool { return it.ID == task.ID }) || slices.ContainsFunc(ps, func(it Item) bool { return it.ID == plan.ID }) {
		t.Fatalf("ps lists tasks and waiting plans only: %+v", ps)
	}
	updates := call(t, s, op, Request{Op: "updates", ID: w.ID}).Updates
	if last := updates[len(updates)-1]; last.Kind != "run" || !strings.Contains(last.Body, "waiting on "+plan.ID) {
		t.Fatalf("run update: %+v", last)
	}
}

func TestPlanStatusIsWaitingUnlessTheOperatorIsNeeded(t *testing.T) {
	t.Parallel()
	plan := Item{Kind: "plan", State: "approved", After: []string{"p1"}}
	if got := PlanStatus(plan, nil, false); got != "waiting" {
		t.Fatalf("status %q, want waiting", got)
	}
	if got := PlanStatus(plan, nil, true); got != "blocked" {
		t.Fatalf("asked: status %q, want blocked", got)
	}
}
