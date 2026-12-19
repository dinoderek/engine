package control

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// sha is a 40-character object name of one repeated hex digit.
func sha(c byte) string { return strings.Repeat(string(c), 40) }

// delivering is a planned, running plan in plan delivery whose integration
// branch is at sha('a'): tasks one and two are independent, and acc, its
// acceptance task, depends on both.
type delivering struct {
	s             Service
	repo, plan    Item
	one, two, acc Item
}

func newDelivering(t *testing.T) *delivering {
	t.Helper()
	d := &delivering{s: service(t)}
	d.repo = gatedRepo(t, d.s, DeliveryPlan)
	d.plan = newPlan(t, d.s, d.repo.ID, "")
	d.one = taskAfter(t, d.s, d.repo.ID, d.plan.ID)
	d.two = taskAfter(t, d.s, d.repo.ID, d.plan.ID)
	d.acc = taskAfter(t, d.s, d.repo.ID, d.plan.ID, d.one.ID, d.two.ID)
	d.plan = approve(t, d.s, d.plan)
	d.plan = *call(t, d.s, op, Request{Op: "state", ID: d.plan.ID, Version: d.plan.Version, State: "planned"}).Item
	d.plan = *call(t, d.s, op, Request{Op: "run", ID: d.plan.ID}).Item
	if err := d.s.RecordBranch(d.plan.ID, sha('a'), sha('a')); err != nil {
		t.Fatal(err)
	}
	return d
}

// review dispatches task and moves it to in-review.
func (d *delivering) review(t *testing.T, task Item) Actor {
	t.Helper()
	a, claimed := dispatch(t, d.s, task)
	call(t, d.s, a, Request{Op: "state", ID: task.ID, Version: claimed.Item.Version, State: "in-review"})
	return a
}

// evidence is a passing focused gate of head on base.
func evidence(base, head byte) Evidence {
	start := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	return Evidence{Base: sha(base), Head: sha(head), Tree: sha('f'), Scope: ScopeFocused, Verdict: "APPROVED", Text: "focused gate green",
		Runs: []GateRun{{Command: "make test-impacted", Result: RunPassed}}, Started: start, Ended: start.Add(5 * time.Minute)}
}

func integrate(id string, ev Evidence) Request {
	return Request{Op: KindIntegrateRequest, ID: id, Evidence: &ev}
}

func (d *delivering) item(t *testing.T, id string) Item { t.Helper(); return itemOf(t, d.s, id) }

func wantStatus(t *testing.T, err error, status int) {
	t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Status != status {
		t.Fatalf("got %v, want HTTP %d", err, status)
	}
}

func TestIntegrationRequestValidation(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	bad := func(edit func(*Evidence)) Request {
		ev := evidence('a', 'b')
		edit(&ev)
		return integrate(d.one.ID, ev)
	}
	for name, c := range map[string]struct {
		r      Request
		status int
	}{
		"no evidence":    {Request{Op: KindIntegrateRequest, ID: d.one.ID}, 400},
		"wrong base":     {bad(func(e *Evidence) { e.Base = sha('c') }), 409},
		"head is base":   {bad(func(e *Evidence) { e.Head = sha('a') }), 400},
		"short head":     {bad(func(e *Evidence) { e.Head = "abc" }), 400},
		"no tree":        {bad(func(e *Evidence) { e.Tree = "" }), 400},
		"no runs":        {bad(func(e *Evidence) { e.Runs = nil }), 400},
		"missing result": {bad(func(e *Evidence) { e.Runs[0].Result = "" }), 400},
		"failed result":  {bad(func(e *Evidence) { e.Runs = append(e.Runs, GateRun{Command: "make lint", Result: RunFailed}) }), 409},
		"odd result":     {bad(func(e *Evidence) { e.Runs[0].Result = "green" }), 400},
		"no text":        {bad(func(e *Evidence) { e.Text = " " }), 400},
		"no times":       {bad(func(e *Evidence) { e.Started = time.Time{} }), 400},
		"ended first":    {bad(func(e *Evidence) { e.Ended = e.Started.Add(-time.Second) }), 400},
		"unknown scope":  {bad(func(e *Evidence) { e.Scope = "smoke" }), 400},
		"unknown form":   {bad(func(e *Evidence) { e.Form = "squash" }), 400},
		"not approved":   {bad(func(e *Evidence) { e.Verdict = "CHANGES_REQUESTED" }), 409},
		"sync by a task": {bad(func(e *Evidence) { e.Form = FormSync }), 409},
		"another task":   {integrate(d.two.ID, evidence('a', 'b')), 403},
	} {
		t.Run(name, func(t *testing.T) { reject(t, d.s, a, c.r, c.status) })
	}
	reject(t, d.s, op, integrate(d.one.ID, evidence('a', 'b')), 403)
	reject(t, d.s, a, Request{Op: "say", ID: d.one.ID, Body: "hi", Evidence: &Evidence{}}, 400)
	twoAct, _ := dispatch(t, d.s, d.two)
	reject(t, d.s, twoAct, integrate(d.two.ID, evidence('a', 'c')), 409) // running, not in-review
}

func TestTheAcceptanceTaskIntegratesOnlyOnTheFullGate(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	for i, task := range []Item{d.one, d.two} {
		a := d.review(t, task)
		ev := evidence(byte('a'+i), byte('b'+i))
		req := call(t, d.s, a, integrate(task.ID, ev)).Updates[0]
		if err := d.s.RecordIntegrated(task.ID, req.ID, ev.Base, "pushed"); err != nil {
			t.Fatal(err)
		}
	}
	// Local dependants unblock on integration: the acceptance task starts.
	a := d.review(t, d.acc)
	focused := evidence('c', 'd')
	reject(t, d.s, a, integrate(d.acc.ID, focused), 409)
	full := focused
	full.Scope, full.Form = ScopeFull, FormSync
	u := call(t, d.s, a, integrate(d.acc.ID, full)).Updates[0]
	if u.Evidence.Form != FormSync || u.Evidence.Source != EvidenceWorker {
		t.Fatalf("the acceptance task's sync request: %+v", u.Evidence)
	}
	if err := d.s.RecordIntegrateTurn(d.acc.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if turn := lastUpdate(t, d.s, d.acc.ID); !strings.Contains(turn.Body, "the full gate") || !strings.Contains(turn.Body, "merge whose first parent is") || strings.Contains(turn.Body, "revalidate") {
		t.Fatalf("the acceptance task's turn names the wrong gate: %s", turn.Body)
	}
}

func TestAPlanWithNoFocusedCommandNeedsTheFullGate(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Gates.Focused = "" })
	a := d.review(t, d.one)
	reject(t, d.s, a, integrate(d.one.ID, evidence('a', 'b')), 409)
	full := evidence('a', 'b')
	full.Scope = ScopeFull
	call(t, d.s, a, integrate(d.one.ID, full))
}

func TestIntegrationNeedsAPlanInPlanDeliveryWithARecordedTip(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	_, a, _ := inReview(t, s, repo, plan)
	task := call(t, s, op, Request{Op: "list", ID: plan.ID, State: "task"}).Items[0]
	reject(t, s, a, integrate(task.ID, evidence('a', 'b')), 409)

	d := newDelivering(t)
	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Integration.Base, p.Integration.Tip = "", "" })
	reject(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b')), 409)
}

func TestAnUnchangedIntegrationRequestIsIdempotent(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	first := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b')))
	again := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b')))
	if again.Updates[0].ID != first.Updates[0].ID || again.Queue[0] != first.Queue[0] {
		t.Fatalf("a repeat made a new request: %+v then %+v", first, again)
	}
	e := first.Queue[0]
	if e.Plan != d.plan.ID || e.Repo != d.repo.ID || e.PR != "" || e.Head != sha('b') || e.Phase != QueueWaiting {
		t.Fatalf("the integration queue entry: %+v", e)
	}
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}).Queue; len(got) != 1 || got[0] != e {
		t.Fatalf("the plan's integration queue: %+v", got)
	}
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.repo.ID}).Queue; len(got) != 0 {
		t.Fatalf("an integration joined the repository's merge queue: %+v", got)
	}
	// A gate run again on the same head is another record, beside the first.
	rerun := evidence('a', 'b')
	rerun.Text, rerun.Ended = "gated again", rerun.Ended.Add(time.Minute)
	second := call(t, d.s, a, integrate(d.one.ID, rerun))
	if second.Updates[0].ID == first.Updates[0].ID || second.Queue[0].Seq != e.Seq || second.Queue[0].Request != second.Updates[0].ID {
		t.Fatalf("a rerun request: %+v", second)
	}
	if got := EvidenceOfTask(t, d.s, d.one.ID, sha('b')); len(got) != 2 || got[0].Text != "focused gate green" || got[1].Text != "gated again" || got[1].Source != EvidenceWorker {
		t.Fatalf("the head's evidence: %+v", got)
	}
	// A task in its plan's integration queue cannot also join the
	// repository's merge queue, nor extend a merge turn.
	editItem(t, d.s.Store, d.one.ID, func(i *Item) { i.PR = good().PR })
	reject(t, d.s, a, ready(d.one.ID, good()), 409)
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}).Queue; len(got) != 1 || got[0] != second.Queue[0] {
		t.Fatalf("a merge request changed the integration entry: %+v", got)
	}
	if err := d.s.RecordIntegrateTurn(d.one.ID, second.Updates[0].ID); err != nil {
		t.Fatal(err)
	}
	reject(t, d.s, a, Request{Op: "merge-extend", ID: d.one.ID, Body: "slow"}, 409)
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}).Queue; len(got) != 1 || got[0].Extensions != 0 || latestOf(t, d.s, d.one.ID, "merge-extended").ID != 0 {
		t.Fatalf("an integrate turn was extended: %+v", got)
	}
	_ = d.s.Store.Read(t.Context(), func(tx *Tx) error {
		if got := tx.QueuedRepos(); len(got) != 0 {
			t.Errorf("QueuedRepos lists a plan's integration queue: %v", got)
		}
		return nil
	})
}

// latestOf is item's newest update of kind.
func latestOf(t *testing.T, s Service, id, kind string) (u Update) {
	t.Helper()
	for _, got := range call(t, s, op, Request{Op: "updates", ID: id}).Updates {
		if got.Kind == kind {
			u = got
		}
	}
	return u
}

// EvidenceOfTask reads EvidenceOf.
func EvidenceOfTask(t *testing.T, s Service, task, head string) (out []Evidence) {
	t.Helper()
	if err := s.Store.Read(t.Context(), func(tx *Tx) error { out = EvidenceOf(tx, task, head); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTwoRequestsOnOneTipIntegrateOneAndTurnTheOther(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	oneReq := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	twoAct := d.review(t, d.two)
	twoReq := call(t, d.s, twoAct, integrate(d.two.ID, evidence('a', 'c'))).Updates[0]

	wantStatus(t, d.s.RecordIntegrated(d.one.ID, oneReq.ID, sha('9'), "pushed"), 409)
	if err := d.s.RecordIntegrated(d.one.ID, oneReq.ID, sha('a'), "pushed from the expected tip"); err != nil {
		t.Fatal(err)
	}
	if err := d.s.RecordIntegrated(d.one.ID, oneReq.ID, sha('a'), "again"); err != nil {
		t.Fatalf("the same request again: %v", err)
	}
	one := d.item(t, d.one.ID)
	if one.State != "done" || *one.Integrated != (TaskIntegration{Commit: sha('b'), Base: sha('a'), Request: oneReq.ID}) {
		t.Fatalf("the integrated task: %+v", one)
	}
	if in := d.item(t, d.plan.ID).Integration; in.Tip != sha('b') || in.Base != sha('a') {
		t.Fatalf("the plan's tip did not advance: %+v", in)
	}
	if got := EvidenceOfTask(t, d.s, d.one.ID, sha('b')); len(got) != 2 || got[1].Source != EvidenceMachine || got[1].Base != sha('a') || got[1].Text != "pushed from the expected tip" {
		t.Fatalf("the integrated head's evidence: %+v", got)
	}
	if u := lastUpdate(t, d.s, d.one.ID); u.Kind != KindIntegrated || u.ReplyTo != oneReq.ID {
		t.Fatalf("the integrated update: %+v", u)
	}
	turn := lastUpdate(t, d.s, d.two.ID)
	if turn.Kind != KindIntegrateTurn || turn.ReplyTo != twoReq.ID || !strings.Contains(turn.Body, "--base "+sha('b')) || !strings.Contains(turn.Body, "the focused gate") || !strings.Contains(turn.Body, "engine revalidate <reviewed-sha> "+sha('b')) {
		t.Fatalf("the stale sibling's turn: %+v", turn)
	}
	// The stale request cannot advance the tip, and its rebuilt one rejoins
	// at the back.
	wantStatus(t, d.s.RecordIntegrated(d.two.ID, twoReq.ID, sha('a'), "pushed"), 409)
	wantStatus(t, d.s.RecordIntegrated(d.two.ID, twoReq.ID, sha('b'), "pushed"), 409)
	reject(t, d.s, twoAct, integrate(d.two.ID, evidence('a', 'c')), 409)
	rebuilt := call(t, d.s, twoAct, integrate(d.two.ID, evidence('b', 'd')))
	if e := rebuilt.Queue[0]; e.Phase != QueueWaiting || e.Seq != rebuilt.Updates[0].ID || e.Head != sha('d') {
		t.Fatalf("the rebuilt request's entry: %+v", e)
	}
	if err := d.s.RecordIntegrated(d.two.ID, rebuilt.Updates[0].ID, sha('b'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if in := d.item(t, d.plan.ID).Integration; in.Tip != sha('d') {
		t.Fatalf("the plan's tip: %+v", in)
	}
}

func TestTheIntegrationQueueSurvivesARestart(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	d.s.Store = reopen(t, d.s)
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}).Queue; len(got) != 1 || got[0].Request != req.ID {
		t.Fatalf("the queue after a restart: %+v", got)
	}
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"); err != nil {
		t.Fatal(err)
	}
}

func TestAMissingBranchHoldsThePlansIntegrations(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	for range 2 {
		if err := d.s.RecordBranchMissing(d.plan.ID, "origin has no such branch"); err != nil {
			t.Fatal(err)
		}
	}
	if got := afterNotes(t, d.s, d.plan.ID); len(got) != 1 || !strings.Contains(got[0].Lead, "is missing") {
		t.Fatalf("the operator is told once: %+v", got)
	}
	wantStatus(t, d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"), 409)
	wantStatus(t, d.s.RecordBranch(d.plan.ID, sha('a'), sha('b')), 409)
	if err := d.s.RecordBranch(d.plan.ID, sha('a'), sha('a')); err != nil {
		t.Fatal(err)
	}
	if in := d.item(t, d.plan.ID).Integration; in.Missing {
		t.Fatalf("the branch found again still holds: %+v", in)
	}
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingABranch(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	before := len(call(t, d.s, op, Request{Op: "updates", ID: d.plan.ID}).Updates)
	if err := d.s.RecordBranch(d.plan.ID, sha('a'), sha('a')); err != nil {
		t.Fatalf("an interrupted creation recorded again: %v", err)
	}
	if after := len(call(t, d.s, op, Request{Op: "updates", ID: d.plan.ID}).Updates); after != before {
		t.Fatalf("a repeated record wrote %d updates", after-before)
	}
	wantStatus(t, d.s.RecordBranch(d.plan.ID, sha('c'), sha('c')), 409)
	wantStatus(t, d.s.RecordBranch(d.plan.ID, "abc", sha('a')), 400)
	fresh := newPlan(t, d.s, d.repo.ID, "")
	wantStatus(t, d.s.RecordBranch(fresh.ID, sha('a'), sha('b')), 409)
	wantStatus(t, d.s.RecordBranchMissing(fresh.ID, "gone"), 404)
	if err := d.s.RecordBranch(fresh.ID, sha('a'), sha('a')); err != nil {
		t.Fatal(err)
	}
	if u := lastUpdate(t, d.s, fresh.ID); u.Kind != KindIntegrationBranch || u.Author != "coordinator" {
		t.Fatalf("the branch's update: %+v", u)
	}
	task := newPlan(t, d.s, d.repo.ID, DeliveryTask)
	wantStatus(t, d.s.RecordBranch(task.ID, sha('a'), sha('a')), 404)
}

func TestARefusalOrATurnAppliesOnlyToTheRequestItNames(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	req := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	wantStatus(t, d.s.RecordIntegrateTurn(d.one.ID, req.ID+1), 409)
	for range 2 {
		if err := d.s.RecordIntegrateTurn(d.one.ID, req.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}).Queue; len(got) != 1 || got[0].Phase != QueueRefresh {
		t.Fatalf("a turned entry: %+v", got)
	}
	again := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	wantStatus(t, d.s.RecordIntegrateRefused(d.one.ID, req.ID, "stale"), 409)
	if err := d.s.RecordIntegrateRefused(d.one.ID, again.ID, "the head is not one commit on the tip"); err != nil {
		t.Fatal(err)
	}
	if u := lastUpdate(t, d.s, d.one.ID); u.Kind != KindIntegrateRefused || u.ReplyTo != again.ID || !strings.Contains(u.Body, "not one commit") {
		t.Fatalf("the refusal: %+v", u)
	}
	if got := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}).Queue; len(got) != 0 {
		t.Fatalf("a refused request stayed queued: %+v", got)
	}
}

func TestLeavingInReviewWithdrawsAnIntegrationAndALostReplyIsStillRecorded(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	req := call(t, d.s, a, integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	call(t, d.s, a, Request{Op: "state", ID: d.one.ID, Version: d.item(t, d.one.ID).Version, State: "running"})
	if u := latestOf(t, d.s, d.one.ID, KindIntegrateWithdrawn); u.ReplyTo != req.ID || !strings.Contains(u.Body, "Left the integration queue") {
		t.Fatalf("the withdrawal: %+v", u)
	}
	// The push landed before the rework: the commit is on the branch.
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "the branch is at the head"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.one.ID); got.State != "done" || got.Integrated.Commit != sha('b') {
		t.Fatalf("a lost reply's integration: %+v", got)
	}
	if got := afterNotes(t, d.s, d.one.ID); len(got) != 1 || !strings.Contains(got[0].Lead, "while its queue entry was changing") {
		t.Fatalf("the operator is told: %+v", got)
	}
	wantStatus(t, d.s.RecordIntegrated(d.one.ID, req.ID+100, sha('b'), "unknown"), 404)
}

func TestOnlyIntegrationCompletesAPlanDeliveryTaskOrPlan(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, claimed := dispatch(t, d.s, d.one)
	reject(t, d.s, a, Request{Op: "state", ID: d.one.ID, Version: claimed.Item.Version, State: "done"}, 409)
	reject(t, d.s, op, Request{Op: "complete-external", ID: d.two.ID, Version: d.two.Version, Item: Item{PR: externalPR("owner/demo")}}, 409)
	edit(t, d.s.Store, func(tx *Tx) {
		for _, task := range tx.ItemsOfPlan(d.plan.ID) {
			task.State = "done"
			tx.PutItem(task)
		}
	})
	plan := d.item(t, d.plan.ID)
	reject(t, d.s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "done"}, 409)
	reject(t, d.s, op, Request{Op: "edit", ID: d.one.ID, Version: d.item(t, d.one.ID).Version, Item: Item{Title: "x", Integrated: &TaskIntegration{}}}, 400)
}
