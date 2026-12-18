package controlrun

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// wantUndelivered fails unless the plan is undelivered, nothing kept for
// it was released, and its branch is still on origin.
func (d *delivery) wantUndelivered(what string) {
	d.t.Helper()
	in := d.integration()
	if plan := d.item(d.plan.ID); plan.State == "done" || plan.Delivered != nil || len(d.released(hostops.RunDone)) != 0 || d.o.tip(in.Branch) != in.Tip {
		d.t.Fatalf("%s: plan %s delivered %+v, released %v, branch at %q", what, plan.State, plan.Delivered, d.released(hostops.RunDone), d.o.tip(in.Branch))
	}
}

// A red required check on the final PR refuses the merge: the turn is
// released and the acceptance task returns to repair. A fresh turn and
// request, once the check is green, merge once.
func TestARedFinalCheckSendsTheAcceptanceTaskToRepair(t *testing.T) {
	d := newDelivery(t, false)
	d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.g.gh.open(finalPRNumber, d.integration().Branch).checks = redRollup
	req := d.deliver(w, gate)
	pass(t, d.c)
	refused, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeRefused)
	if acc := d.item(d.acc.ID); acc.State != "running" || d.holder() != "" || refused.ReplyTo != req.ID || !strings.Contains(refused.Body, "test did not succeed") {
		t.Fatalf("after a red check: task %s, turn %q, refusal %+v", acc.State, d.holder(), refused)
	}
	if _, queued := entry(t, d.c, d.acc.ID); queued || len(d.g.gh.merges) != 0 {
		t.Fatalf("the refused request is still queued %v, or merged %v", queued, d.g.gh.merges)
	}
	d.wantUndelivered("after a red check")
	d.g.gh.prs[finalPRNumber].checks = greenRollup
	d.takeTurn(w)
	d.deliver(w, gate.Add(2*time.Hour))
	pass(t, d.c)
	pass(t, d.c)
	if plan := d.item(d.plan.ID); plan.State != "done" || len(d.g.gh.merges) != 1 || plan.Delivered.FullGates != 2 {
		t.Fatalf("after the repair: plan %s, merges %v, delivery %+v", plan.State, d.g.gh.merges, plan.Delivered)
	}
}

// taskPR is a task-delivery PR of the plan's repository.
var taskPR = fmt.Sprintf("https://github.com/owner/demo/pull/%d", 43)

// While the acceptance task holds the turn, a task-delivery PR of the same
// repository is not merged; once the plan is delivered, its merge resumes.
func TestAHeldTurnPausesTaskMergesInTheRepository(t *testing.T) {
	d := newDelivery(t, false)
	d.integrateAll()
	s := d.c.Service
	other := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Other", Repo: d.plan.Repo, Body: "Requirements"}})
	task := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Task", Repo: d.plan.Repo, Plan: other.ID,
		Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	other = execute(t, s, control.Request{Op: "approve", ID: other.ID, Version: other.Version})
	execute(t, s, control.Request{Op: "run", ID: other.ID, Version: other.Version})
	// The fake host frees no slot on a release: three were released.
	d.h.status.FreeSlots, d.h.status.FreeHeavySlots = 3, 3
	pass(t, d.c)
	pass(t, d.c)
	w := d.worker(d.acc)
	d.takeTurn(w)
	head := d.o.change(d.o.main, "other.txt", "other\n", "task-pr")
	d.g.gh.open(43, "task-pr")
	tw := d.worker(task)
	d.execute(tw, control.Request{Op: "state", ID: task.ID, Version: d.item(task.ID).Version, State: "in-review",
		Item: control.Item{PR: taskPR}})
	d.execute(tw, control.Request{Op: "merge-request", ID: task.ID,
		Merge: &control.MergeRequest{PR: taskPR, Head: head, Method: "squash", Verdict: "APPROVED"}})
	pass(t, d.c)
	pass(t, d.c)
	if len(d.g.mergeRequests) != 0 {
		t.Fatalf("merge calls while the turn was held: %+v", d.g.mergeRequests)
	}
	d.deliver(w, gate)
	pass(t, d.c)
	if d.item(d.plan.ID).State != "done" || len(d.g.mergeRequests) != 1 {
		t.Fatalf("the plan %s after %d calls", d.item(d.plan.ID).State, len(d.g.mergeRequests))
	}
	pass(t, d.c)
	if len(d.g.mergeRequests) != 2 || d.g.mergeRequests[1].PR != 43 || d.g.mergeRequests[1].Plan != nil {
		t.Fatalf("the task's merge did not resume: %+v", d.g.mergeRequests)
	}
	// Main moved under it with the plan's delivery: it gets a merge turn.
	if u, ok := lastUpdate(t, d.c, task.ID, control.MergeTurn); !ok || !strings.Contains(u.Body, "behind") {
		t.Fatalf("the task's turn %+v", u)
	}
}

// A merge whose reply was lost is read back from GitHub on the next call,
// verified on main and delivered once; gh pr merge never runs twice.
func TestALostFinalMergeReplyIsReadBackAndDeliveredOnce(t *testing.T) {
	d := newDelivery(t, false)
	d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.g.gh.loseMerge = true
	d.deliver(w, gate)
	pass(t, d.c)
	if len(d.g.gh.merges) != 1 || d.item(d.plan.ID).State == "done" {
		t.Fatalf("after the lost reply: merges %v, plan %s", d.g.gh.merges, d.item(d.plan.ID).State)
	}
	later(d.c, reconcile.CheckEvery)
	pass(t, d.c)
	pass(t, d.c)
	plan := d.item(d.plan.ID)
	if plan.State != "done" || plan.Delivered.Commit != d.o.tip("main") || len(d.g.gh.merges) != 1 || len(d.updatesOf(d.plan.ID, control.KindDelivered)) != 1 {
		t.Fatalf("plan %s, delivery %+v, merges %v", plan.State, plan.Delivered, d.g.gh.merges)
	}
}

// A final PR merged elsewhere at another head is reported to the operator
// and never delivered; the turn is released.
func TestAFinalPRMergedAtAnotherHeadIsNotDelivered(t *testing.T) {
	d := newDelivery(t, false)
	tip, _ := d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	pr := d.g.gh.prs[finalPRNumber]
	pr.state, pr.head, pr.commit = "MERGED", d.o.change(tip, "extra.txt", "extra\n", "elsewhere"), d.o.main
	pass(t, d.c)
	d.wantUndelivered("merged elsewhere")
	notices := operatorNotices(t, d.c, d.acc.ID)
	if d.holder() != "" || len(notices) != 1 || !strings.Contains(notices[0].Body, "not delivered") || len(d.g.gh.merges) != 0 {
		t.Fatalf("turn %q, notices %+v, merges %v", d.holder(), notices, d.g.gh.merges)
	}
	if _, queued := entry(t, d.c, d.acc.ID); queued {
		t.Fatal("the request merged elsewhere stayed queued")
	}
}

// A final merge whose host stays unreachable ends the request after the
// host wait, releasing the turn and telling the operator.
func TestALostHostReleasesTheTurn(t *testing.T) {
	d := newDelivery(t, false)
	d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	d.g.mergeUnreachable = true
	pass(t, d.c)
	if d.holder() != d.acc.ID {
		t.Fatal("one unreachable call released the turn")
	}
	later(d.c, reconcile.HostWait)
	pass(t, d.c)
	d.wantUndelivered("a lost host")
	notices := operatorNotices(t, d.c, d.acc.ID)
	if d.holder() != "" || d.item(d.acc.ID).State != "running" || len(notices) != 1 || !strings.Contains(notices[0].Body, "unreachable") {
		t.Fatalf("turn %q, task %s, notices %+v", d.holder(), d.item(d.acc.ID).State, notices)
	}
}

// A turn whose holder's execution ended, as when its window vanished, is
// released on the next pass, and its request with it.
func TestAStaleOwnerReleasesTheTurn(t *testing.T) {
	d := newDelivery(t, false)
	d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	d.g.mergeUnreachable = true
	pass(t, d.c)
	window := sessionWindow(d.h, d.acc)
	window.Alive, window.State = false, session.StateEnded
	pass(t, d.c)
	pass(t, d.c)
	released, ok := lastUpdate(t, d.c, d.acc.ID, control.KindFinalReleased)
	if d.holder() != "" || !ok || !strings.Contains(released.Body, "ended") || !strings.Contains(released.Body, "left the merge queue") {
		t.Fatalf("turn %q, release %+v", d.holder(), released)
	}
	d.wantUndelivered("a stale owner")
}
