package control

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// waitFor is the request that suspends task until dep is delivered.
func waitFor(task Item, dep string) Request {
	return Request{Op: "task-wait", ID: task.ID, Version: task.Version, Item: Item{After: []string{dep}}, Key: Secret()}
}

// working dispatches task and has its session launch on a branch of its own.
func working(t *testing.T, s Service, task Item) (Item, Actor) {
	t.Helper()
	worker, out := dispatch(t, s, task)
	launched(t, s, out.Attempt.ID)
	editAttempt(t, s.Store, out.Attempt.ID, func(at *Attempt) { at.Branch = "engine/" + task.ID })
	return itemOf(t, s, task.ID), worker
}

// repairing is a running plan with a working task and the todo task whose
// repair it needs.
func repairing(t *testing.T, s Service) (task Item, worker Actor, repair Item) {
	t.Helper()
	repo, plan := repoPlan(t, s)
	task, repair = newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	task, worker = working(t, s, task)
	return task, worker, repair
}

// deliver marks task done, as its merge does.
func deliver(t *testing.T, s Service, id string) {
	t.Helper()
	editItem(t, s.Store, id, func(i *Item) { i.State = "done"; i.Version++ })
}

// unchanged fails unless task's records are as before, its execution running.
func unchanged(t *testing.T, s Service, before Item) {
	t.Helper()
	got := itemOf(t, s, before.ID)
	ats := call(t, s, op, Request{Op: "attempts", ID: before.ID}).Attempts
	if got.Version != before.Version || got.State != before.State || !slices.Equal(got.Depends, before.Depends) || ats[len(ats)-1].Reason != "" {
		t.Fatalf("a refused wait wrote %+v, attempts %+v", got, ats)
	}
}

func TestAWaitSuspendsTheTaskUntilItsRepairIsDelivered(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	earlier, repair := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	task := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Build", Body: "## Outcome\nWorks", Depends: []string{earlier.ID}}}).Item
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	deliver(t, s, earlier.ID)
	task, worker := working(t, s, task)

	out := call(t, s, worker, waitFor(task, repair.ID))
	if out.Item.State != "todo" || out.Item.Held || out.Item.Version != task.Version+1 || !slices.Equal(out.Item.Depends, []string{earlier.ID, repair.ID}) {
		t.Fatalf("the suspended task: %+v", out.Item)
	}
	if out.Attempt.State != "ended" || out.Attempt.Reason != EndWaiting || out.Attempt.Ended.IsZero() || out.Attempt.Branch == "" {
		t.Fatalf("its attempt: %+v", out.Attempt)
	}
	if u := out.Updates[0]; u.Kind != "execution-ended" || !strings.Contains(u.Body, "waits on "+repair.ID) || !strings.Contains(u.Body, out.Attempt.Branch) {
		t.Fatalf("its update: %+v", u)
	}
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Body: "still here"}, 403)
	claim := Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}
	reject(t, s, op, claim, 409)
	deliver(t, s, repair.ID)
	if again := call(t, s, op, claim); again.Attempt.ID == out.Attempt.ID || again.Item.State != "running" {
		t.Fatalf("the dispatch after the repair: %+v", again)
	}
}

func TestAWaitIsAuthorizedVersionedAndChecksItsEdge(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, repair := repairing(t, s)
	sibling, other := working(t, s, newTask(t, s, task.Repo, task.Plan))
	after := func(id string) Request { return waitFor(task, id) }
	call(t, s, op, Request{Op: "edit", ID: repair.ID, Version: repair.Version, Item: Item{Title: repair.Title, Body: repair.Body, Depends: []string{sibling.ID}}})
	elsewhere := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Else", Slug: "owner/else", Remote: "git@example.test:owner/else.git"}}).Item
	foreignPlan := approvedPlan(t, s, elsewhere.ID, "Foreign")
	foreign := newTask(t, s, elsewhere.ID, foreignPlan.ID)
	waiter := approvedPlan(t, s, task.Repo, "Waiter")
	behind := newTask(t, s, task.Repo, waiter.ID)
	runPlan(t, s, waiter.ID, task.ID)
	cancelled := newTask(t, s, task.Repo, task.Plan)
	editItem(t, s.Store, cancelled.ID, func(i *Item) { i.State = StateCancelled })
	stale, none, two := after(repair.ID), after(repair.ID), after(repair.ID)
	stale.Version--
	none.Item.After = nil
	two.Item.After = []string{repair.ID, sibling.ID}
	unknown, plan := after(repair.ID), after(repair.ID)
	unknown.ID, plan.ID = "t999", task.Plan
	for name, tt := range map[string]struct {
		a      Actor
		r      Request
		status int
	}{
		"another task's execution": {other, after(repair.ID), 403},
		"the coordinator":          {coordinatorActor, after(repair.ID), 403},
		"a stale version":          {worker, stale, 409},
		"no task to wait on":       {worker, none, 400},
		"two tasks to wait on":     {worker, two, 400},
		"an unknown task":          {op, unknown, 404},
		"a plan":                   {op, plan, 404},
		"an unknown prerequisite":  {worker, after("t999"), 400},
		"its own plan":             {worker, after(task.Plan), 400},
		"itself":                   {worker, after(task.ID), 400},
		"another repository":       {worker, after(foreign.ID), 400},
		"a cancelled task":         {worker, after(cancelled.ID), 400},
		"a plan that waits on it":  {worker, after(behind.ID), 400},
		"a cycle":                  {other, waitFor(sibling, repair.ID), 400},
		"a task not running":       {op, waitFor(itemOf(t, s, repair.ID), task.ID), 409},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, tt.a, tt.r, tt.status) })
	}
	unchanged(t, s, task)
	unchanged(t, s, sibling)
}

func TestAWaitIsRefusedWhileItsExecutionMustHearAResult(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*testing.T, Service, Item, Actor){
		"a dispatch in flight": func(t *testing.T, s Service, task Item, _ Actor) {
			editAttempt(t, s.Store, task.Attempt, func(at *Attempt) { at.State = "dispatching" })
		},
		"no recorded branch": func(t *testing.T, s Service, task Item, _ Actor) {
			editAttempt(t, s.Store, task.Attempt, func(at *Attempt) { at.Branch = "" })
		},
		"an open question": func(t *testing.T, s Service, task Item, a Actor) {
			call(t, s, a, Request{Op: "ask", ID: task.ID, Body: "Which way?"})
		},
		"its merge under way": func(t *testing.T, s Service, task Item, _ Actor) {
			edit(t, s.Store, func(tx *Tx) {
				tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: task.Repo, Request: 1, Phase: QueueCheck})
			})
		},
		"its integration under way": func(t *testing.T, s Service, task Item, _ Actor) {
			editItem(t, s.Store, task.Plan, func(i *Item) { i.Integration = &Integration{Call: &BranchCall{Task: task.ID}} })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, worker, repair := repairing(t, s)
			prepare(t, s, task, worker)
			task = itemOf(t, s, task.ID)
			reject(t, s, op, waitFor(task, repair.ID), 409)
			unchanged(t, s, task)
		})
	}
}

func TestAWaitOnADeliveredTaskLeavesTheSessionWorking(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, repair := repairing(t, s)
	deliver(t, s, repair.ID)
	out := call(t, s, worker, waitFor(task, repair.ID))
	if !strings.Contains(out.Updates[0].Body, "already delivered") {
		t.Fatalf("the reply: %+v", out.Updates)
	}
	unchanged(t, s, task)
	call(t, s, worker, Request{Op: "say", ID: task.ID, Body: "going on"})
}

// The wait ends the execution whose credential sent it. A retry of a lost
// reply, over HTTP, still gets that reply, and nothing else is let through.
func TestARetriedWaitReturnsItsFirstReply(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task, repair := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	out := call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"})
	launched(t, s, out.Attempt.ID)
	editAttempt(t, s.Store, out.Attempt.ID, func(at *Attempt) { at.Branch = "engine/work" })
	server := httptest.NewServer(Handler(s, "operator-secret", nil))
	defer server.Close()
	worker := Client{URL: server.URL, Token: out.Credential}
	r := waitFor(*out.Item, repair.ID)
	first, err := worker.Call(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	again, err := worker.Call(t.Context(), r)
	if err != nil || again.Item.Version != first.Item.Version || again.Updates[0].ID != first.Updates[0].ID {
		t.Fatalf("the retry: %+v, %v", again, err)
	}
	changed, fresh := r, r
	changed.Item.After = []string{task.ID}
	fresh.Key = Secret()
	for name, r := range map[string]Request{"another wait under its key": changed, "a new key": fresh, "a read": {Op: "get", ID: task.ID}} {
		_, err := worker.Call(t.Context(), r)
		if text := problemText(t, err, 403); !strings.Contains(text, "no longer active") {
			t.Errorf("%s: %s", name, text)
		}
	}
}

func TestAWaitKeepsAHoldAndLeavesTheMergeQueue(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, repair := repairing(t, s)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	editItem(t, s.Store, task.ID, func(i *Item) { i.Held, i.HeldBy = true, HeldByRecovery })
	out := call(t, s, worker, waitFor(itemOf(t, s, task.ID), repair.ID))
	if !out.Item.Held || out.Item.HeldBy != HeldByRecovery || out.Item.PR != good().PR {
		t.Fatalf("the suspended task: %+v", out.Item)
	}
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 0 || len(kinds(t, s, task.ID, MergeWithdrawn)) != 1 {
		t.Fatalf("queue after the wait: %+v", q)
	}
	deliver(t, s, repair.ID)
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
}

// What a suspended task waits on failing, or being cancelled, is told once
// for each change; the task stays blocked and its version stands.
func TestAStuckRepairIsToldOnceAndKeepsTheTaskBlocked(t *testing.T) {
	t.Parallel()
	for state, why := range map[string]string{"failed": " failed", StateCancelled: " was dropped"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, worker, repair := repairing(t, s)
			waiting := call(t, s, worker, waitFor(task, repair.ID)).Item
			startWaiting(t, s)
			if n := afterNotes(t, s, task.ID); len(n) != 0 {
				t.Fatalf("told while the repair can finish: %+v", n)
			}
			editItem(t, s.Store, repair.ID, func(i *Item) { i.State = state })
			for range 3 {
				startWaiting(t, s)
			}
			if n := afterNotes(t, s, task.ID); len(n) != 1 || !strings.Contains(n[0].Body, repair.ID+why) {
				t.Fatalf("notices: %+v", n)
			}
			if got := itemOf(t, s, task.ID); got.State != "todo" || got.Version != waiting.Version || !strings.Contains(got.AfterNotice, repair.ID+why) {
				t.Fatalf("the waiting task: %+v", got)
			}
			reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
			editItem(t, s.Store, repair.ID, func(i *Item) { i.State = "running" })
			startWaiting(t, s)
			if got := itemOf(t, s, task.ID); got.AfterNotice != "" || len(afterNotes(t, s, task.ID)) != 1 {
				t.Fatalf("after the retry: %+v", got)
			}
		})
	}
}

// The operator can send a suspended task elsewhere, as when its old host is
// lost: it stays blocked, and what stops the repair is still told.
func TestAMovedSuspendedTaskStaysBlocked(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, repair := repairing(t, s)
	call(t, s, worker, waitFor(task, repair.ID))
	move := Request{Op: "task-move", ID: task.ID, Move: &MoveRequest{Confirm: true}}
	reject(t, s, worker, move, 403)
	out := call(t, s, op, move)
	if out.Attempt.Reason != EndMoved || !out.Attempt.MovedBlind || out.Item.State != "todo" || !slices.Equal(out.Item.Depends, []string{repair.ID}) {
		t.Fatalf("the moved task: %+v, attempt %+v", out.Item, out.Attempt)
	}
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
	editItem(t, s.Store, repair.ID, func(i *Item) { i.State = "failed" })
	startWaiting(t, s)
	if n := afterNotes(t, s, task.ID); len(n) != 1 {
		t.Fatalf("notices: %+v", n)
	}
}

func TestAStoppedPlansSuspendedTaskRaisesNoNotice(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, repair := repairing(t, s)
	call(t, s, worker, waitFor(task, repair.ID))
	editItem(t, s.Store, repair.ID, func(i *Item) { i.State = "failed" })
	call(t, s, op, Request{Op: "stop", ID: task.Plan})
	startWaiting(t, s)
	if n := afterNotes(t, s, task.ID); len(n) != 0 {
		t.Fatalf("notices of a stopped plan: %+v", n)
	}
}

// Inside a plan in plan delivery integration satisfies a wait; from another
// plan only that plan's delivery does.
func TestAWaitAcrossPlansNeedsDeliveryNotIntegration(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	inside, worker := working(t, d.s, d.two)
	outside, other := working(t, d.s, o.one)
	integrated := func(i *Item) { i.State, i.Integrated = "done", &TaskIntegration{Commit: sha('b')} }
	call(t, d.s, worker, waitFor(inside, d.one.ID))
	call(t, d.s, other, waitFor(outside, d.one.ID))
	editItem(t, d.s.Store, d.one.ID, integrated)
	call(t, d.s, op, Request{Op: "claim", ID: inside.ID, Body: "devbox", State: "claude"})
	claim := Request{Op: "claim", ID: outside.ID, Body: "devbox", State: "claude"}
	reject(t, d.s, op, claim, 409)
	editItem(t, d.s.Store, d.plan.ID, func(i *Item) { i.State = "done" })
	call(t, d.s, op, claim)
}

// The acceptance task leaves its repository's turn and final request in the
// same write, so the next plan delivers while it waits.
func TestAWaitingAcceptanceTaskPassesTheFinalTurnOn(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	a, _ := d.requested(t)
	b := o.accepting(t)
	call(t, d.s, b, finalTurn(o.acc.ID))
	acc := d.item(t, d.acc.ID)
	launched(t, d.s, acc.Attempt)
	editAttempt(t, d.s.Store, acc.Attempt, func(at *Attempt) { at.Branch = "engine/acc" })
	fix := newTask(t, d.s, d.repo.ID, newPlan(t, d.s, d.repo.ID, DeliveryTask).ID)
	call(t, d.s, a, waitFor(d.item(t, d.acc.ID), fix.ID))
	if _, queued := d.queueEntry(t, d.acc.ID); queued || d.holder(t) != "" || d.passOn(t, true) != o.acc.ID {
		t.Fatalf("after the wait: queued %v, the turn is %q's", queued, d.holder(t))
	}
}
