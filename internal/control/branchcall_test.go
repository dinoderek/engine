package control

import (
	"strings"
	"testing"
	"time"
)

// A creation call is recorded once, from a full commit, while the plan has
// no branch; the creation's record clears it.
func TestACreationCallIsRecordedThenClearedByTheBranch(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	fresh := newPlan(t, d.s, d.repo.ID, "")
	create := BranchCall{Base: sha('c'), Host: "devbox"}
	wantStatus(t, d.s.RecordBranchCall(fresh.ID, BranchCall{Base: "abc"}), 409)
	wantStatus(t, d.s.RecordBranchCall(d.plan.ID, create), 409) // its branch is recorded
	for range 2 {
		if err := d.s.RecordBranchCall(fresh.ID, create); err != nil {
			t.Fatal(err)
		}
	}
	wantStatus(t, d.s.RecordBranchCall(fresh.ID, BranchCall{Base: sha('d')}), 409)
	if c := d.item(t, fresh.ID).Integration.Call; c == nil || !c.Creation() || c.Base != sha('c') || c.At.IsZero() {
		t.Fatalf("the recorded call: %+v", c)
	}
	if err := d.s.RecordBranch(fresh.ID, sha('c'), sha('c')); err != nil {
		t.Fatal(err)
	}
	if in := d.item(t, fresh.ID).Integration; in.Call != nil || in.Tip != sha('c') {
		t.Fatalf("the created branch: %+v", in)
	}
	task := newPlan(t, d.s, d.repo.ID, DeliveryTask)
	wantStatus(t, d.s.RecordBranchCall(task.ID, create), 404)
	wantStatus(t, d.s.ClearBranchCall(task.ID, create), 404)
}

// An integrate call names its request; clearing it needs the same call, and
// recording its outcome clears it.
func TestAnIntegrateCallIsClearedByItsOutcome(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	wantStatus(t, d.s.RecordBranchCall(d.plan.ID, BranchCall{Task: d.one.ID, Request: req.ID, Head: "b"}), 400)
	c := BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: sha('a'), Head: sha('b'), Form: FormTask, Host: "devbox"}
	if err := d.s.RecordBranchCall(d.plan.ID, c); err != nil {
		t.Fatal(err)
	}
	other := c
	other.Head = sha('c')
	if err := d.s.ClearBranchCall(d.plan.ID, other); err != nil || d.item(t, d.plan.ID).Integration.Call == nil {
		t.Fatalf("another call cleared it: %v", err)
	}
	if err := d.s.ClearBranchCall(d.plan.ID, c); err != nil || d.item(t, d.plan.ID).Integration.Call != nil {
		t.Fatalf("the call was not cleared: %v", err)
	}
	for _, outcome := range []func() error{
		func() error { return d.s.RecordIntegrateTurn(d.one.ID, req.ID) },
		func() error { return d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed") },
	} {
		if err := d.s.RecordBranchCall(d.plan.ID, c); err != nil {
			t.Fatal(err)
		}
		if err := outcome(); err != nil {
			t.Fatal(err)
		}
		if got := d.item(t, d.plan.ID).Integration.Call; got != nil {
			t.Fatalf("an outcome left the call: %+v", got)
		}
	}
}

// A refusal clears its request's call too.
func TestARefusalClearsItsCall(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	if err := d.s.RecordBranchCall(d.plan.ID, BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: sha('a'), Head: sha('b')}); err != nil {
		t.Fatal(err)
	}
	if err := d.s.RecordIntegrateRefused(d.one.ID, req.ID, "not a commit", Parts{}); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.plan.ID).Integration.Call; got != nil {
		t.Fatalf("the refusal left the call: %+v", got)
	}
}

// A branch moved where engine did not put it holds the plan's integrations,
// telling the operator once per tip, until it is found at its recorded tip.
// A held plan integrates only the call found at its head, which ends the
// hold.
func TestAMovedBranchHoldsUntilFoundOrSettledByItsCall(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	for range 2 {
		if err := d.s.RecordBranchMoved(d.plan.ID, sha('e'), "found elsewhere"); err != nil {
			t.Fatal(err)
		}
	}
	if got := afterNotes(t, d.s, d.plan.ID); len(got) != 1 || !strings.Contains(got[0].Lead, sha('e')) {
		t.Fatalf("the operator is told once: %+v", got)
	}
	if in := d.item(t, d.plan.ID).Integration; in.Usable() || in.Moved != sha('e') {
		t.Fatalf("a moved branch: %+v", in)
	}
	wantStatus(t, d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "pushed"), 409)
	if err := d.s.RecordBranch(d.plan.ID, sha('a'), sha('a')); err != nil || !d.item(t, d.plan.ID).Integration.Usable() {
		t.Fatalf("found again: %v, %+v", err, d.item(t, d.plan.ID).Integration)
	}
	c := BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: sha('a'), Head: sha('b')}
	if err := d.s.RecordBranchCall(d.plan.ID, c); err != nil {
		t.Fatal(err)
	}
	if err := d.s.RecordBranchMissing(d.plan.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, sha('a'), "found at the head"); err != nil {
		t.Fatal(err)
	}
	if in := d.item(t, d.plan.ID).Integration; !in.Usable() || in.Tip != sha('b') || in.Call != nil {
		t.Fatalf("the settled call: %+v", in)
	}
	fresh := newPlan(t, d.s, d.repo.ID, "")
	wantStatus(t, d.s.RecordBranchMoved(fresh.ID, sha('e'), "x"), 404)
}

// A spell of failed host ops keeps its start until one answers; an
// integrate failure counts on its request's entry, keeping why.
func TestFailedBranchOpsAreCountedFromTheirStart(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	first, err := d.s.RecordBranchFailure(d.plan.ID)
	if err != nil || first.IsZero() {
		t.Fatal(first, err)
	}
	d.s.Now = func() time.Time { return first.Add(time.Hour) }
	if again, err := d.s.RecordBranchFailure(d.plan.ID); err != nil || !again.Equal(first) {
		t.Fatalf("the spell restarted: %v, %v", again, err)
	}
	if err := d.s.ClearBranchFailure(d.plan.ID); err != nil || !d.item(t, d.plan.ID).Integration.FailSince.IsZero() {
		t.Fatalf("not cleared: %v", err)
	}
	req := call(t, d.s, d.review(t, d.one), integrate(d.one.ID, evidence('a', 'b'))).Updates[0]
	for want := 1; want <= 2; want++ {
		if n, err := d.s.RecordIntegrateFailure(d.one.ID, req.ID, "connection reset"); err != nil || n != want {
			t.Fatalf("failure %d counted %d: %v", want, n, err)
		}
	}
	var e QueueEntry
	if err := d.s.Store.Read(t.Context(), func(tx *Tx) error { e, _ = tx.QueueEntry(d.one.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if e.Failures != 2 || e.Reason != "connection reset" || e.FailSince.IsZero() {
		t.Fatalf("entry %+v", e)
	}
	call := BranchCall{Task: d.one.ID, Request: req.ID, ExpectedTip: d.item(t, d.plan.ID).Integration.Tip, Head: strings.Repeat("b", 40), Host: "devbox"}
	if err := d.s.RecordBranchCall(d.plan.ID, call); err != nil {
		t.Fatal(err)
	}
	// A call cleared without an answer keeps the count: its outcome was
	// unknown.
	if err := d.s.ClearBranchCall(d.plan.ID, call); err != nil {
		t.Fatal(err)
	}
	if err := d.s.Store.Read(t.Context(), func(tx *Tx) error { e, _ = tx.QueueEntry(d.one.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if e.Failures != 2 || d.item(t, d.plan.ID).Integration.Call != nil {
		t.Fatalf("a settled call left %+v", e)
	}
	if err := d.s.RecordBranchCall(d.plan.ID, call); err != nil {
		t.Fatal(err)
	}
	if err := d.s.AnswerBranchCall(d.plan.ID, call); err != nil {
		t.Fatal(err)
	}
	if err := d.s.Store.Read(t.Context(), func(tx *Tx) error { e, _ = tx.QueueEntry(d.one.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if e.Failures != 0 || !e.FailSince.IsZero() || d.item(t, d.plan.ID).Integration.Call != nil {
		t.Fatalf("an answered call left %+v", e)
	}
	_, err = d.s.RecordIntegrateFailure(d.one.ID, req.ID+1, "x")
	wantStatus(t, err, 409)
	task := newPlan(t, d.s, d.repo.ID, DeliveryTask)
	_, err = d.s.RecordBranchFailure(task.ID)
	wantStatus(t, err, 404)
}

// A plan with a call on its branch whose outcome is unrecorded keeps its
// mode: the call may have integrated a commit.
func TestAPlanWithAnUnsettledCallKeepsItsMode(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	err := s.Store.Write(t.Context(), func(tx *Tx) error {
		p, _ := tx.Item(plan.ID)
		in := *p.Integration
		in.Base, in.Tip = sha('a'), sha('a')
		in.Call = &BranchCall{Task: "t9", Request: 1, ExpectedTip: sha('a'), Head: sha('b'), Host: "devbox"}
		p.Integration = &in
		tx.PutItem(p)
		plan = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.BranchTip = func(Item, string) string { return sha('a') }
	if blockers := previewMode(t, s, plan).Blockers; len(blockers) != 1 || blockers[0] != "unrecorded branch call outcome" {
		t.Fatal(blockers)
	}
	reject(t, s, op, Request{Op: "delivery", ID: plan.ID, Version: plan.Version, Item: Item{Delivery: DeliveryTask}}, 409)
}
