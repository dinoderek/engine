package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
)

// itemNow is item id as stored.
func itemNow(t *testing.T, c *Coordinator, id string) (item control.Item) {
	t.Helper()
	inTx(t, c.Service.Store, func(tx *control.Tx) { item, _ = tx.Item(id) })
	return item
}

// noticesWith are the coordinator's messages to the operator on id that hold
// text.
func noticesWith(t *testing.T, c *Coordinator, id, text string) []control.Update {
	t.Helper()
	return slices.DeleteFunc(operatorNotices(t, c, id), func(u control.Update) bool { return !strings.Contains(u.Body, text) })
}

// secondTask adds a task beside task, whose plan is planned already.
func secondTask(t *testing.T, c *Coordinator, task control.Item) control.Item {
	t.Helper()
	return execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: task.Repo, Plan: task.Plan, Title: "Second", Body: task.Body}})
}

// A dropped task's window is released once, pushing its branch, and its
// worktree removed, while the plan goes on and finishes without it. Reopened,
// its next session resumes that branch.
func TestADroppedTaskIsReleasedAndItsPlanGoesOn(t *testing.T) {
	t.Parallel()
	for _, reopen := range []bool{false, true} {
		c, h, _, _, task := setup(t)
		started(t, c, task)
		other := secondTask(t, c, task)
		if reopen {
			execute(t, c.Service, control.Request{Op: "drop", ID: other.ID}) // it would take the host's slot
		}
		execute(t, c.Service, control.Request{Op: "drop", ID: task.ID})
		for range 3 {
			pass(t, c)
		}
		at := triesOf(t, c, task.ID)
		if !slices.Equal(h.outcomes, []hostops.Outcome{hostops.RunMoved, hostops.RunDropped}) || len(at) != 1 || !at[0].MoveReleased || at[0].Reason != control.EndStopped {
			t.Fatalf("released %v with %v, attempts %+v; want its window once, pushed, then its worktree", h.released, h.outcomes, at)
		}
		if reopen {
			execute(t, c.Service, control.Request{Op: "reopen", ID: task.ID})
			pass(t, c)
			if at = triesOf(t, c, task.ID); len(at) != 2 || !h.launches[at[1].RunID].Spawn.Resume {
				t.Fatalf("the reopened task's attempts %+v", at)
			}
			continue
		}
		if got := itemNow(t, c, other.ID); got.State != "running" {
			t.Fatalf("the plan's other task is %s", got.State)
		}
		moveTo(t, c, other.ID, "done")
		pass(t, c)
		if plan := itemNow(t, c, task.Plan); plan.State != "done" {
			t.Fatalf("the plan is %s with its other task done", plan.State)
		}
		notices := operatorNotices(t, c, task.Plan)
		last := notices[len(notices)-1].Body
		if !strings.Contains(last, other.ID+": ") || strings.Contains(last, task.ID+": ") {
			t.Errorf("the plan's completion lists %q", last)
		}
	}
}

func TestAPlanWithEveryTaskDroppedDoesNotFinish(t *testing.T) {
	t.Parallel()
	c, _, _, _, task := setup(t)
	started(t, c, task)
	execute(t, c.Service, control.Request{Op: "drop", ID: task.ID})
	for range 3 {
		pass(t, c)
	}
	if plan := itemNow(t, c, task.Plan); plan.State != "planned" || !plan.Coordinating {
		t.Fatalf("the plan %+v", plan)
	}
}

// A drop given while the host merges is recorded. The merge's own outcome
// then decides: landed, the task is done and the drop void; refused, the next
// pass drops it and nothing merges it again.
func TestADropDuringTheMergeCallFollowsItsOutcome(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		outcome func(hostops.MergeRequest) (hostops.Merged, error)
		state   string
	}{
		"it lands":           {reply(hostops.CodeMerged, "squash"), "done"},
		"checks are pending": {reply(hostops.CodePendingChecks, "gates"), control.StateCancelled},
		"it is refused":      {reply(hostops.CodeRed, "gates"), control.StateCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, m, task, _ := requested(t, nil)
			m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
				if itemNow(t, c, task.ID).Dropped == nil {
					execute(t, c.Service, control.Request{Op: "drop", ID: task.ID})
				}
				if got := itemNow(t, c, task.ID); got.State != "in-review" || !got.Dropped.Pending {
					t.Errorf("a drop during the merge left %+v", got)
				}
				return tc.outcome(r)
			}
			for range 4 {
				pass(t, c)
			}
			if got := itemNow(t, c, task.ID); got.State != tc.state || got.Dropped != nil && got.Dropped.Pending {
				t.Fatalf("the task is %s, its drop %+v; want %s", got.State, got.Dropped, tc.state)
			}
			if _, queued := entry(t, c, task.ID); queued || len(m.merges()) != 1 {
				t.Errorf("%d merge calls, want 1; still queued: %t", len(m.merges()), queued)
			}
			want := map[string]int{"done": 1, control.StateCancelled: 0}[tc.state]
			if void := noticesWith(t, c, task.ID, "before it could be dropped"); len(void) != want {
				t.Errorf("told of a void drop %d times, want %d", len(void), want)
			}
		})
	}
}

// A merge call with no answer may have merged. The drop still applies, as
// another call could merge what was dropped, and the operator is asked to
// check: in the reply, or in a message when the drop came during the call.
func TestADropAfterAnUnansweredMergeAsksToCheckIt(t *testing.T) {
	t.Parallel()
	const check = "The outcome of the last merge call for "
	for _, during := range []bool{false, true} {
		c, m, task, _ := requested(t, nil)
		var notes string
		drop := func() {
			out, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "drop", ID: task.ID, Key: control.Secret()})
			if err != nil {
				t.Fatal(err)
			}
			notes = strings.Join(out.Changes[0].Notes, " ")
		}
		m.reply = func(hostops.MergeRequest) (hostops.Merged, error) {
			if during {
				drop()
			}
			return hostops.Merged{}, errors.New("connection closed")
		}
		pass(t, c)
		if !during {
			drop()
		}
		later(c, reconcile.CheckEvery)
		for range 3 {
			pass(t, c)
		}
		if got := itemNow(t, c, task.ID); got.State != control.StateCancelled || len(m.merges()) != 1 {
			t.Errorf("the task is %s after %d merge calls", got.State, len(m.merges()))
		}
		told := noticesWith(t, c, task.ID, check)
		if strings.Contains(notes, check) == during || (len(told) == 1) != during {
			t.Errorf("dropped during the call %t: replied %q, told %+v", during, notes, told)
		}
	}
}

// A merge entry can outlive its call: a restart cut the call short, or a
// request raced it. A drop recorded then applies without another call, which
// could merge what was dropped, and the operator is asked to check the PR.
func TestNoMergeIsCalledAfterADropOnAnEntryLeftAtItsCheck(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"restart", "request"} {
		for _, operation := range []string{"drop", "delete"} {
			c, m, task, worker := requested(t, nil)
			calls := 0
			if how == "request" {
				m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
					request(t, c, worker, task.ID, reviewedHead[1:]+"0")
					return reply(hostops.CodePendingChecks, "gates")(r)
				}
				pass(t, c)
				calls = 1
			} else {
				mutate(t, c.Service.Store, func(tx *control.Tx) error {
					e, _ := tx.QueueEntry(task.ID)
					e.Phase = control.QueueCheck
					tx.PutQueueEntry(e)
					return nil
				})
			}
			if e, _ := entry(t, c, task.ID); e.Phase != control.QueueCheck || len(m.merges()) != calls {
				t.Fatalf("%s: entry %+v after %d calls", how, e, len(m.merges()))
			}
			m.reply = reply(hostops.CodeMerged, "squash")
			execute(t, c.Service, control.Request{Op: operation, ID: task.ID})
			for range 3 {
				pass(t, c)
			}
			if got := itemNow(t, c, task.ID); got.State != control.StateCancelled || len(m.merges()) != calls {
				t.Errorf("%s, %s: the task is %s after %d merge calls, want %d", how, operation, got.State, len(m.merges()), calls)
			}
			on := map[string]string{"drop": task.ID, "delete": task.Plan}[operation]
			if told := noticesWith(t, c, on, "its work may have landed"); len(told) != 1 {
				t.Errorf("%s, %s: told %+v", how, operation, told)
			}
		}
	}
}

// An integrate call that did nothing is cleared by a read, and not made
// again for a task whose drop, or whose plan's, was recorded meanwhile.
func TestNoIntegrationIsCalledAgainAfterADrop(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"task", "plan"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			d := newDelivery(t, false)
			d.started()
			d.request(d.worker(d.one), d.one, "one.txt", "one\n")
			d.g.failNext = true
			pass(t, d.c)
			target := map[string]string{"task": d.one.ID, "plan": d.plan.ID}[by]
			execute(t, d.c.Service, control.Request{Op: "drop", ID: target})
			if got := d.item(target); got.Dropped == nil || !got.Dropped.Pending {
				t.Fatalf("the drop did not wait for the call: %+v", got)
			}
			for range 3 {
				pass(t, d.c)
			}
			if got := d.item(d.one.ID); got.State != control.StateCancelled || got.Integrated != nil || len(d.g.integrates) != 1 {
				t.Errorf("the task is %s, integrated %+v, after %d integrate calls", got.State, got.Integrated, len(d.g.integrates))
			}
			if got := d.item(target); got.State != control.StateCancelled || d.integration().Call != nil {
				t.Errorf("%s is %s, call %+v", target, got.State, d.integration().Call)
			}
		})
	}
}

// While a launch's outcome is unknown the drop waits, and nothing of the plan
// starts; the operator's reconcile, or the read back, lets it apply.
func TestADropDuringAnUnresolvedLaunchAppliesOnceReconciled(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	c.Service.Reconcile = c.ConfirmEnded
	h.unresolved = true
	pass(t, c)
	pass(t, c)
	other := secondTask(t, c, task)
	execute(t, c.Service, control.Request{Op: "drop", ID: task.Plan})
	pass(t, c)
	if got := itemNow(t, c, task.ID); got.State == control.StateCancelled || got.Dropped == nil {
		t.Fatalf("dropped with a launch unresolved: %+v", got)
	}
	execute(t, c.Service, control.Request{Op: "attempt-reconcile", ID: itemNow(t, c, task.ID).Attempt, Body: "no window"})
	h.unresolved = false
	for range 3 {
		pass(t, c)
	}
	for _, id := range []string{task.ID, other.ID, task.Plan} {
		if got := itemNow(t, c, id); got.State != control.StateCancelled {
			t.Errorf("%s is %s", id, got.State)
		}
	}
	if len(triesOf(t, c, other.ID)) != 0 || len(triesOf(t, c, task.ID)) != 1 {
		t.Error("a pass started work of a plan to be dropped")
	}
}

// In a stopped plan no pass replays a launch whose reply was lost. A drop still
// applies: the session its host shows is stopped and released, and a launch
// that left nothing ends once a late window can no longer open.
func TestADropAfterALostLaunchInAStoppedPlanApplies(t *testing.T) {
	t.Parallel()
	for _, planner := range []bool{false, true} {
		for _, opened := range []bool{false, true} {
			c, h, repo, plan, task := setup(t)
			target := task.ID
			if planner {
				execute(t, c.Service, control.Request{Op: "drop", ID: plan.ID}) // it would take the host's slot
				plan = execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "No cards", Body: "Requirements"}})
				execute(t, c.Service, control.Request{Op: "approve", ID: plan.ID})
				execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
				target = plan.ID
			}
			h.loseReply, h.unresolved = opened, !opened
			for len(triesOf(t, c, target)) == 0 {
				pass(t, c)
			}
			later(c, control.ClaimWait) // the wait counts from the stop: a pass may have launched just before
			execute(t, c.Service, control.Request{Op: "stop", ID: plan.ID})
			execute(t, c.Service, control.Request{Op: "drop", ID: plan.ID})
			calls := h.calls
			pass(t, c)
			if got := itemNow(t, c, target); (got.State == control.StateCancelled) != opened {
				t.Errorf("planner %t, opened %t: %s after one pass", planner, opened, got.State)
			}
			later(c, control.ClaimWait)
			pass(t, c)
			pass(t, c)
			at := triesOf(t, c, target)
			if itemNow(t, c, target).State != control.StateCancelled || itemNow(t, c, plan.ID).State != control.StateCancelled || len(at) != 1 || at[0].State != "ended" {
				t.Errorf("planner %t, opened %t: %s, attempts %+v", planner, opened, itemNow(t, c, target).State, at)
			}
			// A task's worktree goes too, after its window.
			want := map[bool]int{true: 1}[opened]
			if opened && !planner {
				want = 2
			}
			if len(h.released) != want || h.calls != calls {
				t.Errorf("planner %t, opened %t: released %v, launched %d times more", planner, opened, h.released, h.calls-calls)
			}
		}
	}
}

// The operator need not wait: their reconcile, which the drop's reply names,
// ends a planner's launch too once its plan is to be dropped.
func TestAPlannersLaunchIsReconciledOnceItsPlanIsToBeDropped(t *testing.T) {
	t.Parallel()
	c, h, repo, other, _ := setup(t)
	c.Service.Reconcile = c.ConfirmEnded
	execute(t, c.Service, control.Request{Op: "drop", ID: other.ID})
	plan := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "No cards", Body: "Requirements"}})
	execute(t, c.Service, control.Request{Op: "approve", ID: plan.ID})
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
	h.unresolved = true
	pass(t, c)
	at := triesOf(t, c, plan.ID)[0]
	if err := c.ConfirmEnded(at.ID); err == nil {
		t.Error("a planner's launch was reconciled with no drop")
	}
	execute(t, c.Service, control.Request{Op: "drop", ID: plan.ID})
	execute(t, c.Service, control.Request{Op: "attempt-reconcile", ID: at.ID, Body: "no window"})
	pass(t, c)
	if got := itemNow(t, c, plan.ID); got.State != control.StateCancelled {
		t.Errorf("the plan is %s", got.State)
	}
}

// A dropped plan's planner is closed; once the plan is reopened and run, a
// new planner goes on from its worktree.
func TestADroppedPlansPlannerIsReleasedAndResumesWhenReopened(t *testing.T) {
	t.Parallel()
	c, h, repo, other, _ := setup(t)
	execute(t, c.Service, control.Request{Op: "drop", ID: other.ID}) // it would take the host's slot
	plan := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "No cards", Body: "Requirements"}})
	execute(t, c.Service, control.Request{Op: "approve", ID: plan.ID})
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
	pass(t, c)
	first := triesOf(t, c, plan.ID)
	if len(first) != 1 || first[0].State != "running" {
		t.Fatalf("the planner's attempts %+v", first)
	}
	execute(t, c.Service, control.Request{Op: "drop", ID: plan.ID})
	for range 2 {
		pass(t, c)
	}
	name := "demo-" + plan.ID[1:]
	if at := triesOf(t, c, plan.ID); !at[0].MoveReleased || !slices.Equal(h.released, []string{name}) {
		t.Fatalf("released %v, attempts %+v; want the planner's window once", h.released, at)
	}
	execute(t, c.Service, control.Request{Op: "reopen", ID: plan.ID})
	pass(t, c)
	if at := triesOf(t, c, plan.ID); len(at) != 1 {
		t.Fatalf("a reopened plan started by itself: %+v", at)
	}
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
	for range 2 {
		pass(t, c)
	}
	if at := triesOf(t, c, plan.ID); len(at) != 2 || !h.launches[at[1].RunID].Spawn.Resume {
		t.Fatalf("the planner after the reopen: %+v", at)
	}
}

// Uncommitted work is not pushed: its worktree is kept, and the operator told
// once where it is, on the plan, as no list shows a deleted task's messages.
func TestADroppedTasksUncommittedWorkIsToldOnce(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	started(t, c, task)
	h.unpushed, h.onlyUncommitted = "uncommitted changes", true
	execute(t, c.Service, control.Request{Op: "delete", ID: task.ID})
	for range 3 {
		pass(t, c)
	}
	if at := triesOf(t, c, task.ID); len(h.released) != 2 || !at[0].MoveReleased {
		t.Fatalf("released %v, attempts %+v", h.released, at)
	}
	var told []control.Update
	inTx(t, c.Service.Store, func(tx *control.Tx) {
		for u := range tx.UpdatesAbout(task.Plan) {
			if u.Recipient == "operator" && strings.Contains(u.Body, "uncommitted changes") {
				told = append(told, u)
			}
		}
	})
	if len(told) != 1 || !strings.Contains(told[0].Body, "Engine kept the worktree") {
		t.Errorf("told %+v", told)
	}
}
