package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestMovedBranchCarriesOnlyItsOwnCommit(t *testing.T) {
	t.Parallel()
	o := newOrigin(t)
	old := o.change(o.main, "sibling", "other", "integration")
	head := o.change(old, "own", "my work", "task")
	task := control.Item{PreviousBase: control.TaskBase(control.Item{Delivery: control.DeliveryPlan, Integration: &control.Integration{Branch: "integration", Tip: old}})}
	text := planMoveKickoff(task, control.Item{})
	for _, part := range []string{"origin/integration", old, "origin/HEAD", "git rebase --onto", "only this task's own commits", "Retarget", "check whether replay already happened"} {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in %s", part, text)
		}
	}
	dir := t.TempDir()
	o.git("", "clone", "--quiet", o.bare, dir)
	o.git(dir, "checkout", "--quiet", "-b", "task", head)
	base := o.git(dir, "merge-base", "HEAD", old)
	o.git(dir, "rebase", "--onto", "origin/HEAD", base)
	o.git(dir, "checkout", "main")
	o.git(dir, "merge", "--ff-only", "task")
	if files := o.git(dir, "ls-tree", "--name-only", "HEAD"); files != "own" {
		t.Fatalf("landed %q", files)
	}
}

func TestMoveSettlesLostReplyWithoutRetry(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.failNext = true
	pass(t, d.c)
	if d.integration().Call == nil {
		t.Fatal("no call to settle")
	}
	dest := execute(t, d.c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: d.one.Repo, Title: "Destination", Delivery: control.DeliveryTask}})
	execute(t, d.c.Service, control.Request{Op: "edit", ID: d.one.ID, Set: []string{"plan"}, Item: control.Item{Plan: dest.ID}})
	pass(t, d.c)
	pass(t, d.c)
	if got := d.item(d.one.ID); got.Plan != dest.ID || got.PlanMove != nil || len(d.g.integrates) != 1 || d.integration().Call != nil {
		t.Fatalf("task %+v, calls %d", got, len(d.g.integrates))
	}
}

func TestMoveReplaysCandidateAlreadyOnTheSourceTip(t *testing.T) {
	t.Parallel()
	o := newOrigin(t)
	sibling := o.change(o.main, "sibling", "their work", "integration")
	own := o.change(sibling, "own", "our work", "task")
	tip := o.change(own, "later", "more work", "integration")
	text := planMoveKickoff(control.Item{PreviousBase: tip, ReplayCommits: []string{own}}, control.Item{})
	if !strings.Contains(text, "git cherry-pick "+own) || !strings.Contains(text, "even if the range is empty") {
		t.Fatal(text)
	}
	dir := t.TempDir()
	o.git("", "clone", "--quiet", o.bare, dir)
	if o.git(dir, "merge-base", own, tip) != own {
		t.Fatal("candidate should be on source")
	}
	o.git(dir, "checkout", "-b", "replay", "origin/HEAD")
	o.git(dir, "cherry-pick", own)
	if files := o.git(dir, "ls-tree", "--name-only", "HEAD"); files != "own" {
		t.Fatalf("landed %q", files)
	}
}

func TestStopDoesNotUnbindAMergingPlan(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	dest := execute(t, d.c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: d.plan.Repo, Title: "Destination", Delivery: control.DeliveryTask}})
	d.g.duringMerge = func() {
		d.g.duringMerge = nil
		execute(t, d.c.Service, control.Request{Op: "task-stop", ID: d.acc.ID})
		got := execute(t, d.c.Service, control.Request{Op: "edit", ID: d.acc.ID, Set: []string{"plan"}, Item: control.Item{Plan: dest.ID}})
		if got.PlanMove == nil || got.Plan != d.plan.ID {
			t.Fatal("move applied during merge")
		}
		_, err := d.c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "create", Key: control.Secret(), Item: control.Item{Kind: "task", Repo: d.plan.Repo, Plan: d.plan.ID, Title: "Late", Body: d.acc.Body}})
		if err == nil || !strings.Contains(err.Error(), "merging the plan") {
			t.Errorf("addition: %v", err)
		}
	}
	pass(t, d.c)
	pass(t, d.c)
	if got := d.item(d.acc.ID); got.Plan != d.plan.ID || got.State != "done" || got.PlanMove != nil || d.item(d.plan.ID).Delivered == nil || d.item(dest.ID).Delivered != nil {
		t.Fatalf("late delivery: %+v", got)
	}
}

func TestAdditionWithdrawsDeliveryAfterGraphEdit(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	execute(t, d.c.Service, control.Request{Op: "edit", ID: d.acc.ID, Set: []string{"depends"}})
	execute(t, d.c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: d.plan.Repo, Plan: d.plan.ID, Title: "Late", Body: d.acc.Body}})
	pass(t, d.c)
	if d.planMerges() != 0 || d.item(d.plan.ID).Delivered != nil || d.holder() != "" {
		t.Fatal("obsolete request delivered")
	}
}
