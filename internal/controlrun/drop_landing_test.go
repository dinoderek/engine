package controlrun

import (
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
	if told := noticesWith(t, d.c, d.one.ID, "was integrated before it could be"); len(told) != 1 {
		t.Errorf("told %+v", told)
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
