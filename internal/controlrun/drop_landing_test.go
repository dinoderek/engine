package controlrun

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// A drop or delete given while an integration is out, or after its reply was
// lost, is void for a task whose integration landed: the task is done and the
// operator told once. A plan's still drops the plan, which then holds
// integrated work and is never deleted.
func TestADropDuringAnIntegrationThatLands(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		for _, operation := range []string{"drop", "delete"} {
			for _, by := range []string{"task", "plan"} {
				d := newDelivery(t, false)
				d.started()
				head := d.request(d.worker(d.one), d.one, "one.txt", "one\n")
				target := map[string]string{"task": d.one.ID, "plan": d.plan.ID}[by]
				drop := func() { execute(t, d.c.Service, control.Request{Op: operation, ID: target}) }
				if d.g.loseNext = lost; !lost {
					d.g.duringIntegrate = drop
				}
				pass(t, d.c)
				if lost {
					drop()
				}
				for range 4 {
					pass(t, d.c)
				}
				wantLanded(t, d, head, by == "plan")
			}
		}
	}
}

// Reopening a plan whose drop waits on an integration calls the drop off: the
// tasks dropped with the plan are open again, and the integration that lands
// finishes its task.
func TestAPlanReopenedDuringAnIntegrationGoesOn(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	head := d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.duringIntegrate = func() {
		execute(t, d.c.Service, control.Request{Op: "drop", ID: d.plan.ID})
		if got := d.item(d.two.ID); got.State != control.StateCancelled {
			t.Errorf("a sibling is %s once the plan's drop is recorded", got.State)
		}
		execute(t, d.c.Service, control.Request{Op: "reopen", ID: d.plan.ID})
	}
	pass(t, d.c)
	pass(t, d.c)
	if one := d.item(d.one.ID); one.State != "done" || one.Integrated == nil || one.Integrated.Commit != head {
		t.Errorf("the integrated task %+v", one)
	}
	for _, id := range []string{d.two.ID, d.three.ID, d.acc.ID, d.plan.ID} {
		if got := d.item(id); got.State == control.StateCancelled || got.Dropped != nil {
			t.Errorf("%s is %s, dropped %+v", id, got.State, got.Dropped)
		}
	}
}

// wantLanded checks that task one, integrated at head by one call, is done
// though a drop came meanwhile, and that its plan is dropped if planToo.
func wantLanded(t *testing.T, d *delivery, head string, planToo bool) {
	t.Helper()
	one, plan := d.item(d.one.ID), d.item(d.plan.ID)
	if one.State != "done" || one.Integrated == nil || one.Integrated.Commit != head || one.Dropped != nil || one.Deleted != nil || len(d.g.integrates) != 1 {
		t.Errorf("the task after %d integrate calls: %+v", len(d.g.integrates), one)
	}
	if (plan.State == control.StateCancelled) != planToo || plan.Deleted != nil || plan.Dropped != nil && plan.Dropped.Pending {
		t.Errorf("the plan is %s, dropped %+v, deleted %+v", plan.State, plan.Dropped, plan.Deleted)
	}
	if planToo {
		wantClosed(t, d.c, d.h, d.one)
	}
	if told := noticesWith(t, d.c, d.one.ID, "was integrated before it could be"); len(told) != 1 {
		t.Errorf("told %+v", told)
	}
}

// wantClosed checks that task is done, and its session ended and released.
func wantClosed(t *testing.T, c *Coordinator, h *host, task control.Item) {
	t.Helper()
	var name string
	inTx(t, c.Service.Store, func(tx *control.Tx) { name = windowName(tx, task) })
	at := triesOf(t, c, task.ID)
	if got := itemNow(t, c, task.ID); got.State != "done" || len(at) != 1 || at[0].Reason != control.EndStopped || !slices.Contains(h.released, name) {
		t.Errorf("%s is %s, its attempts %+v, released %v", task.ID, got.State, at, h.released)
	}
}

// A plan dropped as its task merges, or just after, closes that task's
// session: no pass of a dropped plan sees its cleanup through.
func TestAPlanDroppedAroundAMergeClosesTheMergedTasksSession(t *testing.T) {
	t.Parallel()
	for _, during := range []bool{true, false} {
		c, m, task, _ := requested(t, nil)
		other := secondTask(t, c, task)
		drop := func() control.Response {
			out, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "drop", ID: task.Plan, Key: control.Secret()})
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
			if during {
				drop()
			}
			return reply(hostops.CodeMerged, "squash")(r)
		}
		for itemNow(t, c, task.ID).State != "done" {
			pass(t, c)
		}
		if !during {
			if said := fmt.Sprint(drop().Changes); !strings.Contains(said, "Closed the session of "+task.ID) {
				t.Errorf("the reply says %q", said)
			}
		}
		pass(t, c)
		pass(t, c)
		wantClosed(t, c, m.host, task)
		if plan := itemNow(t, c, task.Plan); plan.State != control.StateCancelled || itemNow(t, c, other.ID).State != control.StateCancelled {
			t.Errorf("during %t: the plan is %s", during, plan.State)
		}
	}
}

// Once the integration branch is not where the plan left it, no read settles
// a call with no answer. A drop does not wait for one: it applies, and the
// operator is asked to check the branch.
func TestADropDoesNotWaitOnAMovedBranch(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{false, true} {
		d := newDelivery(t, false)
		d.started()
		d.request(d.worker(d.one), d.one, "one.txt", "one\n")
		d.g.failNext = true
		pass(t, d.c)
		in := d.integration()
		if moved {
			d.o.set(in.Branch, d.o.change(in.Tip, "x.txt", "x\n", "elsewhere"))
		} else {
			d.o.git(d.o.bare, "update-ref", "-d", "refs/heads/"+in.Branch)
		}
		execute(t, d.c.Service, control.Request{Op: "drop", ID: d.plan.ID})
		for range 3 {
			pass(t, d.c)
		}
		if plan := d.item(d.plan.ID); plan.State != control.StateCancelled || len(d.g.integrates) != 1 {
			t.Errorf("moved %t: the plan is %s, dropped %+v, after %d integrate calls", moved, plan.State, plan.Dropped, len(d.g.integrates))
		}
		if told := noticesWith(t, d.c, d.one.ID, "check whether "+in.Branch+" holds "); len(told) != 1 {
			t.Errorf("moved %t: told %+v", moved, told)
		}
	}
}

// A drop recorded after a pass applied the drops, here during another
// repository's merge, still keeps that pass from calling a merge for it.
func TestADropLaterInAPassStopsItsMerge(t *testing.T) {
	t.Parallel()
	for _, drops := range []bool{false, true} {
		c, m, first, _ := requested(t, nil)
		at := triesOf(t, c, first.ID)[0]
		s := c.Service
		repo := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Other", Slug: "owner/other", Remote: "git@github.com:owner/other.git"}})
		plan := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "Other", Body: "Requirements"}})
		task := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Task", Body: first.Body}})
		execute(t, s, control.Request{Op: "approve", ID: plan.ID})
		execute(t, s, control.Request{Op: "run", ID: plan.ID})
		pr := strings.Replace(reviewedPR, "demo", "other", 1)
		mutate(t, s.Store, func(tx *control.Tx) error {
			// Its merge call was cut short: the entry stands at its check.
			tx.PutAttempt(control.Attempt{ID: "a900", Item: task.ID, Host: at.Host, State: "ended", RunID: "run-900"})
			it, _ := tx.Item(task.ID)
			it.State, it.PR, it.Attempt = "in-review", pr, "a900"
			tx.PutItem(it)
			u := tx.AppendUpdate(control.Actor{Name: "a900", Role: "worker"}, control.Request{ID: task.ID}, "merge-request", "", s.Now())
			u.Merge = &control.MergeRequest{PR: pr, Head: reviewedHead, Method: "squash", Verdict: "APPROVED"}
			tx.PutUpdate(u)
			tx.PutQueueEntry(control.QueueEntry{Task: task.ID, Repo: repo.ID, Request: u.ID, Seq: u.ID, Phase: control.QueueCheck, PR: pr, Head: reviewedHead, HeadAt: s.Now()})
			return nil
		})
		m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
			if r.Repo == "owner/demo" && drops {
				execute(t, s, control.Request{Op: "drop", ID: task.ID})
			}
			return reply(hostops.CodeMerged, "squash")(r)
		}
		c.Client = func(hosts.Host) remote.Client { return m }
		pass(t, c)
		want := map[bool]int{false: 2, true: 1}[drops]
		if got := m.merges(); len(got) != want || got[0].Repo != "owner/demo" {
			t.Fatalf("drops %t: merge calls %+v, want %d", drops, got, want)
		}
		pass(t, c)
		if got := itemNow(t, c, task.ID); (got.State == control.StateCancelled) != drops || len(m.merges()) != want {
			t.Errorf("drops %t: the task is %s after %d merge calls", drops, got.State, len(m.merges()))
		}
	}
}

// A merge that lands after the operator stopped its task and dropped it, or
// its plan, voids that for the task and for a one-shot's plan, which
// completes. Another plan stays dropped; none stays deleted.
func TestAMergeThatLandsAfterADropApplied(t *testing.T) {
	t.Parallel()
	for _, oneShot := range []bool{false, true} {
		for _, operation := range []string{"drop", "delete"} {
			c, m, task, _ := requested(t, nil)
			other := task
			if oneShot {
				mutate(t, c.Service.Store, func(tx *control.Tx) error {
					p, _ := tx.Item(task.Plan)
					p.OneShot = true
					tx.PutItem(p)
					return nil
				})
			} else {
				other = secondTask(t, c, task)
			}
			m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
				execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
				execute(t, c.Service, control.Request{Op: operation, ID: task.Plan})
				if got := itemNow(t, c, task.Plan); got.State != control.StateCancelled || (got.Deleted != nil) != (operation == "delete") {
					t.Errorf("%s: the plan during the merge %+v", operation, got)
				}
				return reply(hostops.CodeMerged, "squash")(r)
			}
			for range 3 {
				pass(t, c)
			}
			if len(m.merges()) != 1 {
				t.Errorf("one-shot %t, %s: %d merge calls", oneShot, operation, len(m.merges()))
			}
			wantMerged(t, c, task, other.ID, oneShot)
			says := "is dropped, not deleted"
			if oneShot {
				says = "is not dropped: its work merged first"
			}
			if told := noticesWith(t, c, task.ID, says); (len(told) == 1) != (oneShot || operation == "delete") {
				t.Errorf("one-shot %t, %s: told %+v", oneShot, operation, told)
			}
		}
	}
}

// wantMerged checks that task is done, and its plan with it if it is a
// one-shot, else still dropped, and that neither it, its plan nor other is
// deleted.
func wantMerged(t *testing.T, c *Coordinator, task control.Item, other string, oneShot bool) {
	t.Helper()
	done, plan := itemNow(t, c, task.ID), itemNow(t, c, task.Plan)
	if done.State != "done" || done.Dropped != nil || done.Deleted != nil {
		t.Errorf("one-shot %t: the task %+v", oneShot, done)
	}
	want := map[bool]string{false: control.StateCancelled, true: "done"}[oneShot]
	if plan.State != want || plan.Deleted != nil || (plan.Dropped == nil) != oneShot || itemNow(t, c, other).Deleted != nil {
		t.Errorf("one-shot %t: the plan %+v", oneShot, plan)
	}
}
