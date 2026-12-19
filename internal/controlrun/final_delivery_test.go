package controlrun

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// The happy path: three tasks integrate on focused gates, the acceptance
// task takes the turn and requests delivery with one full gate, and one
// pinned merge of the plan's one PR lands on main. Only then is the plan
// delivered, each integrated task's kept worktree and branch released and
// the integration branch deleted from origin, keeping the records.
func TestAPlanIsDeliveredByOneVerifiedMergeThenCleanedUp(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	tip, commits := d.integrateAll()
	in := d.integration()
	if done := d.released(hostops.RunDone); len(done) != 0 || d.o.tip(in.Branch) != tip {
		t.Fatalf("before delivery: released %v as done, origin's branch at %q", done, d.o.tip(in.Branch))
	}
	w := d.worker(d.acc)
	d.takeTurn(w)
	req := d.deliver(w, gate)
	if e, queued := entry(t, d.c, d.acc.ID); !queued || e.Request != req.ID || e.Plan != "" {
		t.Fatalf("the final request's queue entry %+v", e)
	}
	pass(t, d.c)
	main := d.o.tip("main")
	plan := d.item(d.plan.ID)
	if len(d.g.gh.merges) != 1 || d.planMerges() != 1 || len(d.g.mergeRequests) != 1 {
		t.Fatalf("merges %v from %d calls, want the plan's one", d.g.gh.merges, len(d.g.mergeRequests))
	}
	if r := d.g.mergeRequests[0]; r.Head != tip || !reflect.DeepEqual(*r.Plan, hostops.PlanMerge{Branch: in.Branch, Tip: tip, Checks: []string{"test"}}) {
		t.Fatalf("the merge call %+v, binding %+v", r, r.Plan)
	}
	if dl := plan.Delivered; plan.State != "done" || dl == nil || dl.Commit != main || dl.Head != tip || dl.FullGates != 1 || dl.PR != finalPRURL {
		t.Fatalf("the plan %s, delivery %+v; main at %s", plan.State, plan.Delivered, main)
	}
	if d.o.git(d.o.bare, "rev-parse", main+"^{tree}") != d.o.git(d.o.bare, "rev-parse", tip+"^{tree}") {
		t.Fatal("main does not hold the plan's tip")
	}
	if acc := d.item(d.acc.ID); acc.State != "done" || d.holder() != "" {
		t.Fatalf("the acceptance task %s, the turn %q", acc.State, d.holder())
	}
	pass(t, d.c)
	d.wantCleanedUp(commits)
	// The acceptance session gets the merged cleanup turn, then the plan
	// stops being coordinated.
	sessionWindow(d.h, d.acc).State = session.StateWaiting
	reportCleaned(t, d.c, w, d.acc.ID, "")
	pass(t, d.c)
	if head, ok := d.released(hostops.RunDone)[windowOf(d.acc)]; !ok || head != tip {
		t.Fatalf("the acceptance session released at %q, %v", head, ok)
	}
	pass(t, d.c)
	if d.item(d.plan.ID).Coordinating || len(d.g.gh.merges) != 1 {
		t.Fatalf("still coordinated %v, merges %v", d.item(d.plan.ID).Coordinating, d.g.gh.merges)
	}
}

// wantCleanedUp fails unless each integrated task's kept run was released
// as done at its integrated commit, and the integration branch is gone from
// origin, while the delivery, integration and evidence records stay.
func (d *delivery) wantCleanedUp(commits map[string]string) {
	t := d.t
	t.Helper()
	in, main := d.integration(), d.o.tip("main")
	want := map[string]string{}
	for id, commit := range commits {
		want[windowOf(d.item(id))] = commit
	}
	if got := d.released(hostops.RunDone); !maps.Equal(got, want) {
		t.Fatalf("released as done %v, want each integrated task's at its commit %v", got, want)
	}
	if d.o.tip(in.Branch) != "" || !d.item(d.plan.ID).Delivered.BranchDeleted {
		t.Fatalf("origin's %s is at %q after the delivery", in.Branch, d.o.tip(in.Branch))
	}
	cleaned := d.updatesOf(d.plan.ID, control.KindDeliveryCleaned)
	if len(cleaned) != 1 || !strings.Contains(cleaned[0].Body, "git revert "+main) || !strings.Contains(cleaned[0].Body, finalPRURL) {
		t.Fatalf("the cleanup's record %+v", cleaned)
	}
	for id, commit := range commits {
		if got := d.item(id); got.Integrated == nil || got.Integrated.Commit != commit || len(d.updatesOf(id, control.KindIntegrated)) != 1 {
			t.Fatalf("%s lost its integration record: %+v", id, got)
		}
	}
	if len(d.updatesOf(d.acc.ID, "merge-request")) != 1 {
		t.Fatal("the final request's record is gone")
	}
}
