package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// Unchanged answers that no run holds a change.
func (g *gitHost) Unchanged(_, _, base string) (hostops.Work, error) {
	g.checked = append(g.checked, base)
	return hostops.Work{Head: g.t.Name()}, nil
}

// finish has task's session finish it without a change, and clean up.
func (d *delivery) finish(task control.Item) {
	d.t.Helper()
	d.c.Service.CheckUnchanged = d.c.CheckUnchanged
	d.c.Wake = func(reconcile.Session, string) error { return nil }
	w := d.worker(task)
	d.execute(w, control.Request{Op: control.OpTaskFinish, ID: task.ID, Result: "Nothing to change"})
	sessionWindow(d.h, task).State = session.StateWaiting
	reportCleaned(d.t, d.c, w, task.ID, "")
	pass(d.t, d.c)
	pass(d.t, d.c)
}

// A plan in plan delivery whose every task finished without a change ends with
// no pull request, and its unused branch leaves origin.
func TestAPlanWithNoChangeEndsWithoutAPullRequest(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	in, main := d.integration(), d.o.tip("main")
	for _, task := range []control.Item{d.one, d.two, d.three} {
		d.finish(task)
	}
	if p := d.item(d.plan.ID); d.item(d.acc.ID).State != "running" || p.State == "done" || d.o.tip(in.Branch) == "" {
		t.Fatalf("the plan %s, its final task %s", p.State, d.item(d.acc.ID).State)
	}
	d.finish(d.acc)
	pass(t, d.c)
	p := d.item(d.plan.ID)
	if p.State != "done" || p.Coordinating || p.Delivered != nil || p.NoChange == nil || !p.NoChange.BranchDeleted || p.PR != "" {
		t.Fatalf("the plan: %+v, %+v", p, p.NoChange)
	}
	if d.o.tip(in.Branch) != "" || d.o.tip("main") != main || len(d.g.mergeRequests) != 0 || len(d.g.integrates) != 0 {
		t.Fatalf("origin's %s is at %q, main moved from %s to %s", in.Branch, d.o.tip(in.Branch), main, d.o.tip("main"))
	}
	for _, base := range d.g.checked {
		if base != in.Branch {
			t.Errorf("a finish was checked against %q, want %s", base, in.Branch)
		}
	}
	if u := d.updatesOf(d.plan.ID, control.KindDeliveryCleaned); len(u) != 1 || !strings.Contains(u[0].Body, "deleted "+in.Branch) {
		t.Errorf("the cleanup's record: %+v", u)
	}
	if len(d.released(hostops.RunDone)) != 4 {
		t.Errorf("released as done %v, want every session's", d.released(hostops.RunDone))
	}
}

// The operator reopens such a plan with one more task: the plan's branch is
// created again before that task starts from it.
func TestAReopenedPlanWithNoChangeGetsItsBranchBack(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	in := d.integration()
	for _, task := range []control.Item{d.one, d.two, d.three, d.acc} {
		d.finish(task)
	}
	pass(t, d.c)
	d.h.status.FreeSlots, d.h.status.FreeHeavySlots = 4, 4
	if d.o.tip(in.Branch) != "" {
		t.Fatal("its branch was not deleted")
	}
	s := d.c.Service
	execute(t, s, control.Request{Op: control.KindOverride, ID: d.plan.ID, State: "planned", Body: "more to do"})
	more := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "More", Plan: d.plan.ID, Repo: d.plan.Repo, Body: card}})
	execute(t, s, control.Request{Op: "run", ID: d.plan.ID})
	pass(t, d.c)
	pass(t, d.c)
	st, _ := snapshotOf(s.Store)
	launch, started := d.h.launches[st.Attempts[st.Items[more.ID].Attempt].RunID]
	if tip := d.o.tip(in.Branch); !started || tip == "" || launch.BaseTip != tip || d.integration().Tip != tip {
		t.Fatalf("the task started %v from %q; origin's branch is at %q, recorded %+v", started, launch.BaseTip, tip, d.integration())
	}
}

// A branch another writer moved is not engine's to delete: it stays, and the
// operator is told.
func TestAnUnusedBranchThatMovedIsKept(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	in := d.integration()
	for _, task := range []control.Item{d.one, d.two, d.three, d.acc} {
		if task.ID == d.acc.ID {
			d.o.change(in.Tip, "theirs.txt", "theirs\n", in.Branch)
		}
		d.finish(task)
	}
	pass(t, d.c)
	p, theirs := d.item(d.plan.ID), d.o.tip(in.Branch)
	if p.State != "done" || p.NoChange == nil || p.NoChange.BranchDeleted || p.NoChange.BranchKept != theirs || theirs == in.Tip {
		t.Fatalf("the plan: %+v; origin's branch at %s", p.NoChange, theirs)
	}
	kept := 0
	for _, u := range operatorNotices(t, d.c, d.plan.ID) {
		if strings.Contains(u.Lead, "was kept on origin after it ended with nothing to deliver") {
			kept++
		}
	}
	if kept != 1 {
		t.Errorf("the operator was told %d times that the branch stays", kept)
	}
}

// A task reopened long after its integration, which finishes with nothing to
// add, gets a cleanup turn of its own, and its branch is still kept for the
// plan's delivery.
func TestAReopenedIntegratedTaskGetsItsCleanupTurn(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	d.c.Service.CheckUnchanged = d.c.CheckUnchanged
	d.c.Wake = func(reconcile.Session, string) error { return nil }
	w := d.worker(d.one)
	commit := d.request(w, d.one, "one.txt", "change\n")
	sessionWindow(d.h, d.one).State = session.StateWaiting
	pass(t, d.c)
	reportCleaned(t, d.c, w, d.one.ID, "")
	pass(t, d.c)
	later(d.c, 24*time.Hour)
	execute(t, d.c.Service, control.Request{Op: control.KindOverride, ID: d.one.ID, State: "todo", Body: "look again"})
	d.h.status.FreeSlots, d.h.status.FreeHeavySlots = 4, 4
	d.h.status.Windows = slices.DeleteFunc(d.h.status.Windows, func(w hostops.Window) bool { return w.Name == windowOf(d.one) })
	pass(t, d.c)
	pass(t, d.c)
	before := len(d.h.released)
	w = d.worker(d.one)
	d.execute(w, control.Request{Op: control.OpTaskFinish, ID: d.one.ID, Result: "Nothing to add"})
	sessionWindow(d.h, d.one).State = session.StateWaiting
	pass(t, d.c)
	if got := d.item(d.one.ID); got.State != "done" || got.Integrated == nil || got.Integrated.Commit != commit || got.NoChange != nil || len(d.h.released) != before {
		t.Fatalf("finished again: %+v; released %v before its cleanup", got, d.h.outcomes[before:])
	}
	reportCleaned(t, d.c, w, d.one.ID, "")
	pass(t, d.c)
	if len(d.h.released) != before+1 || d.h.outcomes[before] == hostops.RunDone {
		t.Fatalf("released %v as %v, want once, its branch kept", d.h.released[before:], d.h.outcomes[before:])
	}
}

// Where some tasks integrate and one finishes without a change, the final task
// starts after all of them, must deliver what the plan's branch holds, and
// delivers it as ever.
func TestATaskWithNoChangeLeavesThePlansDeliveryAlone(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	d.finish(d.one)
	commits := map[string]string{}
	for _, task := range []control.Item{d.two, d.three} {
		w := d.worker(task)
		commits[task.ID] = d.request(w, task, task.ID+".txt", "change\n")
		sessionWindow(d.h, task).State = session.StateWaiting
		pass(t, d.c)
		reportCleaned(t, d.c, w, task.ID, "")
	}
	pass(t, d.c)
	pass(t, d.c)
	w, tip := d.worker(d.acc), d.integration().Tip
	if _, err := d.c.Service.Execute(w, control.Request{Op: control.OpTaskFinish, ID: d.acc.ID, Result: "Nothing", Key: control.Secret()}); err == nil || !strings.Contains(err.Error(), "deliver") {
		t.Fatalf("the final task finished over integrated work: %v", err)
	}
	d.takeTurn(w)
	d.deliver(w, gate)
	pass(t, d.c)
	if dl := d.item(d.plan.ID).Delivered; dl == nil || dl.Head != tip || d.planMerges() != 1 {
		t.Fatalf("delivered: %+v", dl)
	}
	pass(t, d.c)
	if done := d.released(hostops.RunDone); done[windowOf(d.two)] != commits[d.two.ID] || done[windowOf(d.three)] != commits[d.three.ID] {
		t.Fatalf("released as done %v, want %v among them", done, commits)
	}
}
