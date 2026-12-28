package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func overrideTo(id, state string) Request {
	return Request{Op: KindOverride, ID: id, State: state, Body: "It landed outside engine."}
}

// launched records that task's session started.
func (d *delivering) launched(t *testing.T, task string) {
	t.Helper()
	if err := d.s.SetAttempt(d.item(t, task).Attempt, "running", "@1"); err != nil {
		t.Fatal(err)
	}
}

// The final PR of a plan in plan delivery merged by hand leaves nothing to
// integrate: overriding its task and then the plan finishes both, and frees
// what waits on the delivery.
func TestAnOverrideFinishesAPlanDeliveredByHand(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	d.launched(t, d.acc.ID)
	other := approvedPlan(t, d.s, d.repo.ID, "Later")
	runPlan(t, d.s, other.ID, d.plan.ID)

	if p := refused(t, d.s, overrideTo(d.plan.ID, "done")); p.Status != 409 || !strings.Contains(p.Message, "open tasks: override or drop "+d.acc.ID) {
		t.Fatalf("a plan with an open task: %+v", p)
	}
	r := overrideTo(d.acc.ID, "done")
	r.Item.PR = finalPR
	out := call(t, d.s, op, r)
	if got := out.Item; got.State != "done" || got.PR != finalPR || got.Integrated != nil || got.Held {
		t.Fatalf("the overridden task: %+v", got)
	}
	if notes := strings.Join(out.Changes[0].Notes, " "); !strings.Contains(notes, "Stopped its session on devbox") {
		t.Errorf("the reply's notes: %s", notes)
	}
	if _, queued := d.queueEntry(t, d.acc.ID); queued || d.holder(t) != "" {
		t.Error("the task kept its queue place or its finalisation turn")
	}
	if _, err := d.s.Execute(a, Request{Op: "get", ID: d.acc.ID}); err == nil {
		t.Error("the ended session's credential still works")
	}
	if u := latestOf(t, d.s, d.acc.ID, KindOverride); u.Author != "operator" || !strings.Contains(u.Body, "in-review to done") || !strings.Contains(u.Body, "outside engine") {
		t.Errorf("the update: %+v", u)
	}

	r = overrideTo(d.plan.ID, "done")
	r.Item.PR = finalPR
	out = call(t, d.s, op, r)
	if got := out.Item; got.State != "done" || got.PR != finalPR || got.Delivered != nil || !got.Coordinating {
		t.Fatalf("the overridden plan: %+v", got)
	}
	if notes := strings.Join(out.Changes[0].Notes, " "); !strings.Contains(notes, "No delivery is recorded") {
		t.Errorf("the reply's notes: %s", notes)
	}
	if p := itemOf(t, d.s, d.plan.ID).Progress; p == nil || p.Integrated != 0 || p.Delivered != 3 {
		t.Errorf("the done plan's progress: %+v", p)
	}
	inTx(t, d.s, func(tx *Tx) {
		if !Satisfied(tx, other.ID, tx.item(d.one.ID)) {
			t.Error("an integrated task of the done plan still holds back another plan")
		}
	})
	report := func() ProgressTotals {
		later := d.s
		later.Now = func() time.Time { return d.s.now().Add(time.Hour) }
		return call(t, later, op, Request{Op: OpProgress}).Progress.Totals
	}
	if got := report(); got.Plans != 1 || got.OnMain != 3 || got.OnPlanBranch != 0 {
		t.Errorf("the report of the finished plan: %+v", got)
	}
	if started := startWaiting(t, d.s); !slices.Contains(started, other.ID) {
		t.Errorf("the waiting plan did not start: %v", started)
	}
}

func TestAnOverrideBringsDoneWorkBack(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.requested(t)
	d.launched(t, d.acc.ID)
	for _, id := range []string{d.acc.ID, d.plan.ID} {
		call(t, d.s, op, overrideTo(id, "done"))
	}
	if p := refused(t, d.s, overrideTo(d.one.ID, "todo")); p.Status != 409 || !strings.Contains(p.Message, "override the plan to planned first") {
		t.Fatalf("a task opened in a done plan: %+v", p)
	}
	plan := call(t, d.s, op, overrideTo(d.plan.ID, "planned"))
	if plan.Item.State != "planned" || plan.Item.Coordinating || !strings.Contains(strings.Join(plan.Changes[0].Notes, " "), "engine run "+d.plan.ID) {
		t.Fatalf("the plan brought back: %+v, %+v", plan.Item, plan.Changes)
	}
	d.launched(t, d.one.ID)
	one := call(t, d.s, op, overrideTo(d.one.ID, "todo"))
	if one.Item.State != "todo" || !strings.Contains(strings.Join(one.Changes[0].Notes, " "), sha('b')+" stays on the plan's branch") {
		t.Fatalf("the integrated task brought back: %+v, %+v", one.Item, one.Changes)
	}
	// Undone, the override leaves the task as it was: on the plan's branch only.
	undone := call(t, d.s, op, overrideTo(d.one.ID, "done")).Item
	inTx(t, d.s, func(tx *Tx) {
		if undone.Integrated == nil || Satisfied(tx, "p999", *undone) || Landed(tx.item(d.plan.ID), *undone) != LandedIntegrated {
			t.Errorf("the integrated task done again reads as delivered: %+v", undone)
		}
	})
	// Open again, it can integrate new work, which replaces the record.
	again := *call(t, d.s, op, overrideTo(d.one.ID, "todo")).Item
	call(t, d.s, op, Request{Op: "run", ID: d.plan.ID})
	a := d.review(t, again)
	req := call(t, d.s, a, integrate(d.one.ID, evidence('c', 'd'))).Updates[0]
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('c'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.one.ID); got.State != "done" || got.Integrated.Commit != sha('d') {
		t.Errorf("integrated again: %+v", got)
	}
}

// force is overrideTo, ending what never settles.
func force(id, state string) Request {
	r := overrideTo(id, state)
	r.Force = true
	return r
}

// A launch whose outcome never comes yields to a force, for a task and for a
// planner.
func TestAForcedOverrideEndsWhatNeverSettles(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	for _, tt := range []struct {
		item  Item
		state string
	}{{plan, "prepare"}, {task, "failed"}} {
		if tt.item.Kind == "task" {
			call(t, s, op, overrideTo(plan.ID, "planned"))
			runPlan(t, s, plan.ID)
		}
		a, _ := dispatch(t, s, tt.item)
		if p := refused(t, s, overrideTo(tt.item.ID, tt.state)); p.Status != 409 || !strings.Contains(p.Message, "--force") {
			t.Fatalf("%s during its launch: %+v", tt.item.Kind, p)
		}
		if tt.item.Kind == "task" {
			for _, state := range []string{"in-review", "needs-human"} {
				p := refused(t, s, force(tt.item.ID, state))
				if at := attemptOf(t, s, a.Attempt); p.Status != 409 || !strings.Contains(p.Message, "todo with --force") || at.State != "dispatching" {
					t.Fatalf("forced to %s during its launch: %+v, %+v", state, p, at)
				}
			}
		}
		out := call(t, s, op, force(tt.item.ID, tt.state))
		if out.Item.State != tt.state || !strings.Contains(strings.Join(out.Changes[0].Notes, " "), "close the window") {
			t.Fatalf("a forced %s: %+v, %+v", tt.item.Kind, out.Item, out.Changes)
		}
		if at := attemptOf(t, s, a.Attempt); at.State != "ended" || at.Reason != EndVanished || at.Launching {
			t.Errorf("the forced %s's launch: %+v", tt.item.Kind, at)
		}
	}
}

// A plan move that never settles yields to a force, which no other operation
// takes.
func TestAForcedOverrideCallsOffAPlanMove(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	edit(t, d.s.Store, func(tx *Tx) {
		two := tx.item(d.two.ID)
		two.PlanMove = &PlanMove{By: "operator"}
		tx.PutItem(two)
	})
	if p := refused(t, d.s, overrideTo(d.two.ID, "done")); p.Status != 409 || !strings.Contains(p.Message, "engine run "+d.plan.ID) {
		t.Fatalf("a task about to move: %+v", p)
	}
	if got := call(t, d.s, op, force(d.two.ID, "done")).Item; got.State != "done" || got.PlanMove != nil {
		t.Errorf("a forced move: %+v", got)
	}
	r := Request{Op: "drop", ID: d.one.ID, Force: true}
	if p := refused(t, d.s, r); p.Status != 400 || !strings.Contains(p.Message, "only override") {
		t.Errorf("a forced drop: %+v", p)
	}
}

// An integration under way when its task is overridden may still land: the
// reply says so, and the record that follows is true.
func TestAnIntegrationLandsAfterAnOverride(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	d.launched(t, d.one.ID)
	req := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	edit(t, d.s.Store, func(tx *Tx) {
		plan := tx.item(d.plan.ID)
		in := *plan.Integration
		in.Call = &BranchCall{Task: d.one.ID, Request: req.ID, Head: sha('b')}
		plan.Integration = &in
		tx.PutItem(plan)
	})
	out := call(t, d.s, op, overrideTo(d.one.ID, "failed"))
	if !strings.Contains(strings.Join(out.Changes[0].Notes, " "), "Its integration is under way") {
		t.Errorf("the reply: %+v", out.Changes)
	}
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.one.ID); got.State != "done" || got.Integrated == nil {
		t.Errorf("the landed task: %+v", got)
	}
}

// Every way through a refusal names works.
func TestWhatARefusedOverrideNamesWorks(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	call(t, s, op, overrideTo(task.ID, "done"))
	if p := refused(t, s, overrideTo(task.ID, StateCancelled)); !strings.Contains(p.Message, "override it to an open status") {
		t.Fatalf("dropping a done task: %+v", p)
	}
	call(t, s, op, overrideTo(task.ID, "todo"))
	call(t, s, op, Request{Op: "drop", ID: task.ID})
	call(t, s, op, Request{Op: "reopen", ID: task.ID})
	call(t, s, op, overrideTo(task.ID, "failed"))
	call(t, s, op, Request{Op: "delete", ID: task.ID})
	call(t, s, op, Request{Op: "restore", ID: task.ID})
	call(t, s, op, overrideTo(task.ID, "done"))
	call(t, s, op, overrideTo(plan.ID, "done"))

	one := *call(t, s, op, Request{Op: "do", Item: Item{Kind: "task", Repo: repo.ID, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	shot := one
	if one.Kind == "task" {
		one = itemOf(t, s, one.Plan)
	} else {
		inTx(t, s, func(tx *Tx) { shot = tx.ItemsOfPlan(one.ID)[0] })
	}
	call(t, s, op, overrideTo(shot.ID, "done"))
	call(t, s, op, overrideTo(one.ID, "done"))
	if p := refused(t, s, overrideTo(shot.ID, "todo")); !strings.Contains(p.Message, "override the plan to planned first") {
		t.Fatalf("a finished one-shot: %+v", p)
	}
	call(t, s, op, overrideTo(one.ID, "planned"))
	call(t, s, op, overrideTo(shot.ID, "todo"))
}

func TestAnOverrideMovesATaskWithItsSession(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	for _, state := range []string{"in-review", "needs-human"} {
		if p := refused(t, s, overrideTo(task.ID, state)); p.Status != 409 || !strings.Contains(p.Message, "override it to todo") {
			t.Errorf("%s without a session: %+v", state, p)
		}
	}
	a, _ := dispatch(t, s, task)
	if p := refused(t, s, overrideTo(task.ID, "done")); p.Status != 409 || !strings.Contains(p.Message, "is in flight") {
		t.Fatalf("an override during its launch: %+v", p)
	}
	if err := s.SetAttempt(itemOf(t, s, task.ID).Attempt, "running", "@1"); err != nil {
		t.Fatal(err)
	}
	ask := call(t, s, a, Request{Op: "ask", ID: task.ID, Body: "Which?", RequiresReply: true}).Updates[0]
	for _, state := range []string{"needs-human", "in-review", "running"} {
		if itemOf(t, s, task.ID).State == state {
			continue
		}
		if got := call(t, s, op, overrideTo(task.ID, state)).Item; got.State != state {
			t.Fatalf("overridden to %s: %+v", state, got)
		}
	}
	inTx(t, s, func(tx *Tx) {
		if tx.Resolution(ask.ID) == 0 || !active(tx, tx.item(task.ID)) {
			t.Error("the question is still open, or the session ended")
		}
	})
	if got := call(t, s, op, overrideTo(task.ID, "failed")).Item; got.State != "failed" || got.Held {
		t.Fatalf("overridden to failed: %+v", got)
	}
	inTx(t, s, func(tx *Tx) {
		if active(tx, tx.item(task.ID)) {
			t.Error("a failed task kept its session")
		}
	})
}

func TestAnOverrideSetsAPlansApproval(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	got := call(t, s, op, overrideTo(plan.ID, "planned")).Item
	if got.State != "planned" || got.ApprovedVersion != plan.Version {
		t.Fatalf("overridden to planned: %+v", got)
	}
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	got = call(t, s, op, overrideTo(plan.ID, "prepare")).Item
	if got.State != "prepare" || got.Coordinating {
		t.Fatalf("overridden to prepare: %+v", got)
	}
	if p := refused(t, s, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}); p.Status != 409 {
		t.Errorf("a task of a plan back in prepare was dispatched: %+v", p)
	}
	call(t, s, op, Request{Op: "drop", ID: plan.ID})
	if got = call(t, s, op, overrideTo(plan.ID, "done")).Item; got.State != "done" || got.Dropped != nil {
		t.Fatalf("a dropped plan overridden to done: %+v", got)
	}
}

func TestOverrideRefusals(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	reject(t, d.s, a, overrideTo(d.one.ID, "done"), 403)
	reject(t, d.s, coordinatorActor, overrideTo(d.one.ID, "done"), 403)
	dropped := taskAfter(t, d.s, d.repo.ID, newPlan(t, d.s, d.repo.ID, "").ID)
	call(t, d.s, op, Request{Op: "drop", ID: dropped.ID})
	gone := taskAfter(t, d.s, d.repo.ID, dropped.Plan)
	call(t, d.s, op, Request{Op: "delete", ID: gone.ID})
	with := func(id, state string, change func(*Request)) Request {
		r := overrideTo(id, state)
		change(&r)
		return r
	}
	for name, tt := range map[string]struct {
		r      Request
		status int
		says   string
	}{
		"no reason":               {with(d.two.ID, "done", func(r *Request) { r.Body = " " }), 400, "says why"},
		"an old version":          {with(d.two.ID, "done", func(r *Request) { r.Version = 99 }), 409, "version is"},
		"an unknown item":         {overrideTo("t999", "done"), 404, "unknown item"},
		"a repository":            {overrideTo(d.repo.ID, "done"), 400, "only a plan or a task"},
		"an unknown state":        {overrideTo(d.two.ID, "merged"), 400, "one of todo"},
		"a plan's own state":      {overrideTo(d.two.ID, "planned"), 400, "one of todo"},
		"a drop":                  {overrideTo(d.two.ID, StateCancelled), 400, "engine drop"},
		"the same state":          {overrideTo(d.two.ID, "todo"), 409, "already todo"},
		"another repository's PR": {with(d.two.ID, "done", func(r *Request) { r.Item.PR = externalPR("other/demo") }), 400, "for this repository"},
		"a PR on an open task":    {with(d.two.ID, "failed", func(r *Request) { r.Item.PR = finalPR }), 400, "only done"},
		"a dropped task again":    {overrideTo(dropped.ID, "dropped"), 409, "already dropped"},
		"a dropped task to open":  {overrideTo(dropped.ID, "todo"), 409, "engine reopen"},
		"a deleted task":          {overrideTo(gone.ID, "done"), 409, "engine restore"},
	} {
		if p := refused(t, d.s, tt.r); p.Status != tt.status || !strings.Contains(p.Message, tt.says) {
			t.Errorf("%s: HTTP %d %s, want %d %q", name, p.Status, p.Message, tt.status, tt.says)
		}
	}
	edit(t, d.s.Store, func(tx *Tx) {
		plan := tx.item(d.plan.ID)
		plan.State, plan.Delivered = "done", &PlanDelivery{Task: d.acc.ID}
		tx.PutItem(plan)
	})
	if p := refused(t, d.s, overrideTo(d.plan.ID, "planned")); p.Status != 409 || !strings.Contains(p.Message, "is delivered") {
		t.Errorf("a delivered plan: %+v", p)
	}
	edit(t, d.s.Store, func(tx *Tx) { two := tx.item(d.two.ID); two.Dropped = &Drop{Pending: true}; tx.PutItem(two) })
	if p := refused(t, d.s, overrideTo(d.two.ID, StateCancelled)); !strings.Contains(p.Message, "already to be dropped") {
		t.Errorf("dropping a task about to be dropped: %+v", p)
	}
	edit(t, d.s.Store, func(tx *Tx) { two := tx.item(d.two.ID); two.Dropped = nil; tx.PutItem(two) })
	for state, says := range map[string]string{"todo": "engine drop", "done": "stays done"} {
		edit(t, d.s.Store, func(tx *Tx) { two := tx.item(d.two.ID); two.State = state; tx.PutItem(two) })
		if p := refused(t, d.s, overrideTo(d.two.ID, StateCancelled)); !strings.Contains(p.Message, says) {
			t.Errorf("dropping a delivered plan's %s task: %+v, want %q", state, p, says)
		}
	}
}
