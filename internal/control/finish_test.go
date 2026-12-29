package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func finishes(id, result string) Request {
	return Request{Op: OpTaskFinish, ID: id, Result: result}
}

// noChangeOn has every host confirm that a run holds no change, at sha('e'),
// and records the bases it was asked about.
func noChangeOn(s *Service) *[]string {
	var bases []string
	s.CheckUnchanged = func(at Attempt, base string) BranchStatus {
		if at.Branch == "" {
			return BranchStatus{}
		}
		bases = append(bases, base)
		return BranchStatus{Head: sha('e')}
	}
	return &bases
}

func TestATaskFinishesWithoutAChange(t *testing.T) {
	t.Parallel()
	s, plan, research, build, _, worker := planned(t)
	bases := noChangeOn(&s)
	r := finishes(research.ID, " Use the index we have ")
	r.Key = "finish"
	out := call(t, s, worker, r)
	if out.Item.State != "done" || out.Item.Result != "Use the index we have" || out.Item.NoChange == nil || out.Item.NoChange.Head != sha('e') ||
		out.Item.PR != "" || !strings.Contains(out.Next, "engine task cleaned "+research.ID) {
		t.Fatalf("finished: %+v; next %q", out.Item, out.Next)
	}
	if again := call(t, s, worker, r); again.Item.Version != out.Item.Version || !slices.Equal(*bases, []string{""}) {
		t.Fatalf("a retry finished again: %+v, checks %v", again.Item, *bases)
	}
	if u := kinds(t, s, research.ID, KindFinished); len(u) != 1 || u[0].Result != "Use the index we have" || u[0].Snapshot.State != "done" {
		t.Fatalf("the finish on its thread: %+v", u)
	}
	// What waits for it goes on, and its session reports its cleanup.
	working(t, s, build)
	cleaned := call(t, s, worker, Request{Op: "cleaned", ID: research.ID, Body: "a scratch database"}).Updates[0]
	if cleaned.Body != "Cleaned up after the finish, but left: a scratch database" {
		t.Fatalf("its cleanup: %q", cleaned.Body)
	}
	tl := call(t, s, op, Request{Op: "timeline", ID: research.ID}).Timeline
	if !slices.ContainsFunc(tl.Events, func(e TimelineEvent) bool { return e.Kind == KindFinished }) || deliveredAt(tl.Events, itemOf(t, s, research.ID)).IsZero() {
		t.Fatalf("its timeline does not end: %+v", tl.Events)
	}
	later := s.now().Add(time.Minute)
	s.Now = func() time.Time { return later }
	progress := call(t, s, op, Request{Op: OpProgress, Since: later.AddDate(0, 0, -1), Until: later}).Progress
	if progress.Totals.Finished != 1 || progress.Totals.NoChange != 1 || progress.Totals.OnMain != 0 || !progress.Delivered[0].Work[0].Tasks[0].NoChange {
		t.Fatalf("the progress report: %+v", progress)
	}
	if now := itemOf(t, s, plan.ID); now.State != "planned" {
		t.Fatalf("the plan ended with tasks open: %+v", now)
	}
	// Reopened, it has not finished without a change any more.
	call(t, s, op, Request{Op: KindOverride, ID: research.ID, State: "todo", Body: "look again"})
	if got := itemOf(t, s, research.ID); got.NoChange != nil {
		t.Fatalf("reopened: %+v", got)
	}
}

func TestAFinishNeedsAHostThatConfirmsThereIsNoChange(t *testing.T) {
	t.Parallel()
	s, _, research, _, _, worker := planned(t)
	refused := func(what string, status int) {
		t.Helper()
		_, err := s.Execute(worker, Request{Op: OpTaskFinish, Key: Secret(), ID: research.ID, Result: "Nothing"})
		wantStatus(t, err, status)
		if !strings.Contains(err.Error(), what) {
			t.Fatalf("refused with %v, want %q", err, what)
		}
	}
	refused("its worktree on devbox could not be read", 409)
	for _, held := range []string{"dirty worktree", "2 commits of its own on its branch", "open PR " + finalPR} {
		s.CheckUnchanged = func(Attempt, string) BranchStatus { return BranchStatus{Head: sha('e'), Problem: held} }
		refused("cannot finish without a change: "+held, 409)
	}
	// The answer for one execution says nothing of the next.
	s.CheckUnchanged = func(at Attempt, _ string) BranchStatus {
		editItem(t, s.Store, research.ID, func(i *Item) { i.Attempt = "a99" })
		return BranchStatus{Head: sha('e')}
	}
	refused("no longer active", 403)
}

func TestWhatKeepsATaskFromFinishing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(t *testing.T, s Service, task Item, worker Actor) (Actor, Request)
		status int
	}{
		{"no result", func(_ *testing.T, _ Service, task Item, w Actor) (Actor, Request) { return w, finishes(task.ID, " ") }, 400},
		{"a result of two lines", func(_ *testing.T, _ Service, task Item, w Actor) (Actor, Request) {
			return w, finishes(task.ID, "one\ntwo")
		}, 400},
		{"another's task", func(_ *testing.T, _ Service, _ Item, w Actor) (Actor, Request) { return w, finishes("t4", "Nothing") }, 403},
		{"the operator", func(_ *testing.T, _ Service, task Item, _ Actor) (Actor, Request) {
			return op, finishes(task.ID, "Nothing")
		}, 403},
		{"no task", func(_ *testing.T, _ Service, _ Item, w Actor) (Actor, Request) { return w, finishes("t99", "Nothing") }, 404},
		{"a pull request", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			call(t, s, w, Request{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{PR: externalPR("owner/demo")}})
			return w, finishes(task.ID, "Nothing")
		}, 409},
		{"an open question", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			call(t, s, w, Request{Op: "ask", ID: task.ID, Body: "Is that it?"})
			return w, finishes(task.ID, "Nothing")
		}, 409},
		{"a request in a queue", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			edit(t, s.Store, func(tx *Tx) { tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: task.Repo}) })
			return w, finishes(task.ID, "Nothing")
		}, 409},
		{"a task it waits for", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			editItem(t, s.Store, task.ID, func(i *Item) { i.Depends = []string{"t4"} })
			return w, finishes(task.ID, "Nothing")
		}, 409},
		{"a move under way", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			editItem(t, s.Store, task.ID, func(i *Item) { i.PlanMove = &PlanMove{} })
			return w, finishes(task.ID, "Nothing")
		}, 409},
		{"a failed task", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			call(t, s, w, Request{Op: "state", ID: task.ID, Version: task.Version, State: "failed"})
			return w, finishes(task.ID, "Nothing")
		}, 409},
		{"a session not started yet", func(t *testing.T, s Service, task Item, w Actor) (Actor, Request) {
			editAttempt(t, s.Store, task.Attempt, func(at *Attempt) { at.State = "dispatching" })
			return w, finishes(task.ID, "Nothing")
		}, 409},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, _, research, _, _, worker := planned(t)
			noChangeOn(&s)
			by, r := c.change(t, s, research, worker)
			reject(t, s, by, r, c.status)
		})
	}
}

// endPlan ends plan as the coordinator does once its tasks left nothing.
func endPlan(t *testing.T, s Service, plan string) (Item, error) {
	t.Helper()
	out, err := s.Execute(coordinatorActor, Request{Op: "state", Key: Secret(), ID: plan, Version: itemOf(t, s, plan).Version, State: "done"})
	if err != nil {
		return Item{}, err
	}
	return *out.Item, nil
}

func TestAPlanInPlanDeliveryEndsWithNothingToDeliver(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	bases := noChangeOn(&d.s)
	branch := d.plan.Integration
	if branch == nil {
		branch = d.item(t, d.plan.ID).Integration
	}
	for i, task := range []Item{d.one, d.two, d.acc} {
		if _, err := endPlan(t, d.s, d.plan.ID); err == nil {
			t.Fatalf("the plan ended after %d of 3 tasks", i)
		}
		_, w := working(t, d.s, task)
		if got := call(t, d.s, w, finishes(task.ID, "Nothing to do")).Item; got.State != "done" {
			t.Fatalf("%s: %+v", task.ID, got)
		}
	}
	if !slices.Equal(*bases, []string{branch.Branch, branch.Branch, branch.Branch}) {
		t.Fatalf("checked against %v, want its plan's branch %s", *bases, branch.Branch)
	}
	before := d.item(t, d.plan.ID)
	if p := before.Progress; p.NoChange != 3 || p.Delivered != 0 || p.Integrated != 0 || d.item(t, d.one.ID).Landed != LandedNoChange {
		t.Fatalf("its progress: %+v", p)
	}
	inTx(t, d.s, func(tx *Tx) {
		if gap := planGap(before, tx.ItemsOfPlan(before.ID)); gap != "" {
			t.Fatalf("the plan lacks something: %s", gap)
		}
	})
	reject(t, d.s, op, Request{Op: "state", ID: d.plan.ID, Version: before.Version, State: "done"}, 409)
	plan, err := endPlan(t, d.s, d.plan.ID)
	if err != nil || plan.State != "done" || plan.NoChange == nil || plan.Delivered != nil || plan.PR != "" {
		t.Fatalf("the plan with nothing to deliver: %+v, %v", plan, err)
	}
	// Its branch, which holds nothing, is still to be deleted.
	if !CleanupPending(plan, nil) {
		t.Fatal("no cleanup is pending")
	}
	for range 2 {
		if err := d.s.RecordBranchDeleted(plan.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	if plan = d.item(t, plan.ID); CleanupPending(plan, nil) || !plan.NoChange.BranchDeleted || len(kinds(t, d.s, plan.ID, KindDeliveryCleaned)) != 1 {
		t.Fatalf("the branch's cleanup: %+v", plan.NoChange)
	}
	// Reopened, its branch is created again, as a new plan's is.
	call(t, d.s, op, Request{Op: KindOverride, ID: plan.ID, State: "planned", Body: "more to do"})
	if got := d.item(t, plan.ID); got.NoChange != nil || *got.Integration != (Integration{Branch: branch.Branch}) {
		t.Fatalf("reopened: %+v, %+v", got.NoChange, got.Integration)
	}
}

// The operator reopens the plan while its unused branch is being deleted: the
// record of that still leaves it to be created again, but never takes a branch
// that holds work, or has a call under way.
func TestAPlanReopenedWhileItsBranchIsDeletedGetsANewOne(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]struct {
		change func(*Integration)
		reset  bool
	}{
		"unused":           {func(*Integration) {}, true},
		"holding work":     {func(in *Integration) { in.Tip = sha('8') }, false},
		"a call under way": {func(in *Integration) { in.Call = &BranchCall{} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			editItem(t, d.s.Store, d.plan.ID, func(i *Item) {
				now := *i.Integration
				in.change(&now)
				i.Integration = &now
			})
			before := d.item(t, d.plan.ID).Integration
			err := d.s.RecordBranchDeleted(d.plan.ID, "")
			after := d.item(t, d.plan.ID).Integration
			if (err == nil) != in.reset || in.reset && *after != (Integration{Branch: before.Branch}) || !in.reset && after.Tip != before.Tip {
				t.Fatalf("%v; the branch was %+v, now %+v", err, before, after)
			}
		})
	}
}

// A task the operator reopened after its integration, which finds nothing to
// add, is integrated as before, and the plan's final task delivers.
func TestAReopenedIntegratedTaskFinishesAsIntegrated(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	noChangeOn(&d.s)
	d.integrated(t, d.one)
	_, w := working(t, d.s, d.two)
	call(t, d.s, w, finishes(d.two.ID, "Nothing"))
	was := d.item(t, d.one.ID)
	if err := d.s.SetAttempt(was.Attempt, "ended", ""); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, op, Request{Op: KindOverride, ID: d.one.ID, State: "todo", Body: "look again"})
	_, w = working(t, d.s, d.one)
	call(t, d.s, w, finishes(d.one.ID, "Nothing to add"))
	got := d.item(t, d.one.ID)
	if got.State != "done" || got.NoChange != nil || got.Integrated == nil || got.Integrated.Commit != was.Integrated.Commit || got.Landed != LandedIntegrated {
		t.Fatalf("finished again: %+v", got)
	}
	_, final := working(t, d.s, d.acc)
	reject(t, d.s, final, finishes(d.acc.ID, "Nothing"), 409)
	call(t, d.s, final, Request{Op: "final-turn", ID: d.acc.ID})
}

// With no single final task, the last one open may not leave integrated work
// behind either.
func TestTheLastOpenTaskLeavesNoWorkUndelivered(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	noChangeOn(&d.s)
	d.integrated(t, d.one)
	editItem(t, d.s.Store, d.acc.ID, func(i *Item) { i.Depends = []string{d.two.ID} })
	_, w := working(t, d.s, d.two)
	call(t, d.s, w, finishes(d.two.ID, "Nothing"))
	_, w = working(t, d.s, d.acc)
	reject(t, d.s, w, finishes(d.acc.ID, "Nothing"), 409)
}

func TestABranchNotEnginesOwnIsKeptAfterAPlanWithNothingToDeliver(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	editItem(t, d.s.Store, d.plan.ID, func(i *Item) { i.State, i.NoChange = "done", &NoChange{At: d.s.now()} })
	if err := d.s.RecordBranchDeleted(d.plan.ID, sha('7')); err != nil {
		t.Fatal(err)
	}
	if n := d.item(t, d.plan.ID).NoChange; n.BranchDeleted || n.BranchKept != sha('7') || !strings.Contains(kinds(t, d.s, d.plan.ID, KindDeliveryCleaned)[0].Body, "kept origin's") {
		t.Fatalf("the kept branch: %+v", n)
	}
}

// integrated has task integrate the plan's first change.
func (d *delivering) integrated(t *testing.T, task Item) {
	t.Helper()
	w := d.review(t, task)
	ev := evidence('a', 'b')
	req := call(t, d.s, w, integrate(task.ID, ev)).Updates[0]
	if err := d.s.RecordIntegrated(task.ID, req.ID, ev.Base, "pushed"); err != nil {
		t.Fatal(err)
	}
}

// A task that finished without a change stays out of the delivery, and what it
// waited for is delivered all the same.
func TestAFinishedTaskLeavesThePlansDeliveryWhole(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	noChangeOn(&d.s)
	middle := taskAfter(t, d.s, d.repo.ID, d.plan.ID, d.one.ID)
	editItem(t, d.s.Store, d.acc.ID, func(i *Item) { i.Depends = []string{middle.ID, d.two.ID} })
	d.integrated(t, d.one)
	for _, task := range []Item{middle, d.two} {
		_, w := working(t, d.s, task)
		call(t, d.s, w, finishes(task.ID, "Nothing to do"))
	}
	inTx(t, d.s, func(tx *Tx) {
		if final, err := planAcceptance(tx, tx.item(d.plan.ID)); err != nil || final != d.acc.ID {
			t.Fatalf("the final task is %q, %v", final, err)
		}
	})
	acc, w := working(t, d.s, d.acc)
	_, err := d.s.Execute(w, Request{Op: OpTaskFinish, Key: Secret(), ID: acc.ID, Result: "Nothing of mine"})
	wantStatus(t, err, 409)
	if !strings.Contains(err.Error(), "deliver it") {
		t.Fatalf("the final task's finish over integrated work: %v", err)
	}
	if _, err := endPlan(t, d.s, d.plan.ID); err == nil {
		t.Fatal("the plan ended with work undelivered")
	}
}

func TestDeliveryTasksPassesOverTasksWithNoChange(t *testing.T) {
	t.Parallel()
	tasks := graph(map[string][]string{"t2": {"t1"}, "t3": {"t2"}, "t4": {"t3", "t1"}}, "t1", "t2", "t3", "t4")
	for _, i := range []int{1, 2} {
		tasks[i].State, tasks[i].NoChange = "done", &NoChange{}
	}
	got := DeliveryTasks(Item{}, tasks)
	if len(got) != 2 || got[0].ID != "t1" || got[1].ID != "t4" || !slices.Equal(got[1].Depends, []string{"t1"}) {
		t.Fatalf("got %+v", got)
	}
	if !slices.Equal(tasks[3].Depends, []string{"t3", "t1"}) {
		t.Fatalf("the plan's own records changed: %+v", tasks[3])
	}
}
