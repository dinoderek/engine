package controlrun

import (
	"fmt"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// finalPRNumber is the plan's one PR, from its integration branch.
const finalPRNumber = 42

var finalPRURL = fmt.Sprintf("https://github.com/owner/demo/pull/%d", finalPRNumber)

// integrateAll has one, two and three each integrate a change in turn, on
// the tip, then report their cleanup, so their sessions are released keeping
// worktree and branch; the acceptance task then starts. It returns the
// plan's tip and the tasks' integrated commits.
func (d *delivery) integrateAll() (string, map[string]string) {
	d.t.Helper()
	d.started()
	return d.integrateStarted()
}

// integrateStarted is integrateAll from a delivery that has started.
func (d *delivery) integrateStarted() (string, map[string]string) {
	d.t.Helper()
	d.c.Wake = func(reconcile.Session, string) error { return nil }
	commits := map[string]string{}
	for i, task := range []control.Item{d.one, d.two, d.three} {
		w := d.worker(task)
		commits[task.ID] = d.request(w, task, fmt.Sprintf("file%d.txt", i), "change\n")
		sessionWindow(d.h, task).State = session.StateWaiting
		pass(d.t, d.c)
		if got := d.item(task.ID); got.Integrated == nil || got.Integrated.Commit != commits[task.ID] {
			d.t.Fatalf("%s was not integrated: %+v", task.ID, got)
		}
		reportCleaned(d.t, d.c, w, task.ID, "")
	}
	pass(d.t, d.c)
	pass(d.t, d.c)
	if d.item(d.acc.ID).State != "running" {
		d.t.Fatalf("the acceptance task did not start: %+v", d.item(d.acc.ID))
	}
	return d.integration().Tip, commits
}

// execute runs r as actor, failing the test on an error.
func (d *delivery) execute(actor control.Actor, r control.Request) control.Response {
	d.t.Helper()
	r.Key = control.Secret()
	out, err := d.c.Service.Execute(actor, r)
	if err != nil {
		d.t.Fatal(r.Op, err)
	}
	return out
}

// takeTurn has the acceptance task, running or in-review, request its
// repository's finalisation turn, and fails unless it is granted.
func (d *delivery) takeTurn(w control.Actor) {
	d.t.Helper()
	d.execute(w, control.Request{Op: "final-turn", ID: d.acc.ID})
	if d.holder() != d.acc.ID {
		d.t.Fatalf("the turn went to %q", d.holder())
	}
}

// holder is the task holding the repository's turn, or empty.
func (d *delivery) holder() string {
	if h := control.Final(d.item(d.plan.Repo)).Holder; h != nil {
		return h.Task
	}
	return ""
}

// deliver has the acceptance task, holding the turn, open the plan's PR if
// it is not open yet, move in-review and request delivery at the tip with
// a passing full gate started at start. It returns the request.
func (d *delivery) deliver(w control.Actor, start time.Time) control.Update {
	d.t.Helper()
	in := d.integration()
	if d.g.gh.prs[finalPRNumber] == nil {
		d.g.gh.open(finalPRNumber, in.Branch)
	}
	if item := d.item(d.acc.ID); item.State != "in-review" {
		d.execute(w, control.Request{Op: "state", ID: d.acc.ID, Version: item.Version, State: "in-review", Item: control.Item{PR: finalPRURL}})
	}
	ev := control.Evidence{Base: d.o.tip("main"), Head: in.Tip, Tree: d.o.git(d.o.work, "rev-parse", in.Tip+"^{tree}"), Scope: control.ScopeFull,
		Runs: []control.GateRun{{Command: "make test", Result: control.RunPassed}}, Verdict: "APPROVED", Text: "full gate green",
		Started: start, Ended: start.Add(time.Hour)}
	out := d.execute(w, control.Request{Op: "merge-request", ID: d.acc.ID, Evidence: &ev,
		Merge: &control.MergeRequest{PR: finalPRURL, Head: in.Tip, Method: "squash", Verdict: "APPROVED"}})
	return out.Updates[0]
}

// released are the releases the host made with outcome, by session name,
// with the head each passed.
func (d *delivery) released(outcome hostops.Outcome) map[string]string {
	out := map[string]string{}
	for i, name := range d.h.released {
		if d.h.outcomes[i] == outcome {
			out[name] = d.h.heads[i]
		}
	}
	return out
}

// updatesOf are id's updates of kind.
func (d *delivery) updatesOf(id, kind string) []control.Update {
	d.t.Helper()
	st, _ := snapshotOf(d.c.Service.Store)
	var out []control.Update
	for _, u := range st.Updates {
		if u.Item == id && u.Kind == kind {
			out = append(out, u)
		}
	}
	return out
}

// planMerges are the merge calls that carried the plan's binding.
func (d *delivery) planMerges() int {
	return len(slices.DeleteFunc(slices.Clone(d.g.mergeRequests), func(r hostops.MergeRequest) bool { return r.Plan == nil }))
}

// gate is when the acceptance task's first full gate started.
var gate = time.Date(2026, 11, 7, 7, 0, 0, 0, time.UTC)
