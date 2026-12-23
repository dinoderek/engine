package control

import (
	"strings"
	"testing"
)

// approveTip is the operator's approval of the plan's final PR at head.
func approveTip(task string, head byte) Request {
	return Request{Op: "merge-approve", ID: task, MergeHead: sha(head), Body: "the gate took 94 minutes"}
}

func standingFinal(t *testing.T, d *delivering, head byte) (id int) {
	t.Helper()
	inTx(t, d.s, func(tx *Tx) { id = StandingApproval(tx, tx.item(d.acc.ID), finalPR, sha(head), d.s.now()) })
	return id
}

// The operator approves a plan's final PR as a task's, but only the
// acceptance task's, at the plan's recorded tip.
func TestAPlansFinalPRTakesAnApprovalAtItsTip(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	reject(t, d.s, a, approveTip(d.acc.ID, 'c'), 403)
	reject(t, d.s, op, approveTip(d.acc.ID, 'b'), 409)
	reject(t, d.s, op, approveTip(d.one.ID, 'c'), 409)
	u := call(t, d.s, op, approveTip(d.acc.ID, 'c')).Updates[0]
	if standingFinal(t, d, 'c') != u.ID || !strings.Contains(u.Body, "engine task final-turn") {
		t.Fatalf("approval %+v, standing %d", u, standingFinal(t, d, 'c'))
	}
	if e, ok := d.queueEntry(t, d.acc.ID); !ok || e.Phase != QueueWaiting || !e.CheckedAt.IsZero() {
		t.Fatalf("the approved request is not due again: %+v", e)
	}
	call(t, d.s, a, Request{Op: "state", ID: d.acc.ID, Version: d.item(t, d.acc.ID).Version, State: "running"})
	if n := standingFinal(t, d, 'c'); n != 0 {
		t.Fatalf("approval %d stands after rework", n)
	}
	// Out of the queue, only the recorded tip can be approved.
	reject(t, d.s, op, approveTip(d.acc.ID, 'b'), 409)
	call(t, d.s, op, approveTip(d.acc.ID, 'c'))
	// An intermediate task has no PR to approve, whatever its state.
	editItem(t, d.s.Store, d.one.ID, func(i *Item) { i.State, i.PR = "in-review", finalPR })
	reject(t, d.s, op, approveTip(d.one.ID, 'c'), 409)
}

// The choice on a question grants it too: the question gives up the turn,
// the approval outlives it, and the same head is requested again.
func TestTheOfferedChoiceApprovesAPlansFinalPR(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	q := call(t, d.s, a, Request{Op: "ask", ID: d.acc.ID, MergeHead: sha('c'), Parts: Parts{Lead: "Merge the tested head?"}}).Updates[0]
	if d.holder(t) != "" {
		t.Fatal("a question kept the turn")
	}
	call(t, d.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: ChoiceMergeHead})
	call(t, d.s, a, finalTurn(d.acc.ID))
	call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')))
	if standingFinal(t, d, 'c') == 0 {
		t.Fatal("the approval ended with its question")
	}
}

func TestAPlansRebaseDeliveryTakesNoApproval(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	r := finalRequest(d.acc.ID, 'c', fullGate('c'))
	r.Merge.Method = "rebase"
	call(t, d.s, a, r)
	reject(t, d.s, op, approveTip(d.acc.ID, 'c'), 409)
}

// A delivery made while behind keeps the base judged, the commits behind
// and what allowed it, on the plan and on the task's merged update.
func TestADeliveryWhileBehindIsRecorded(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	b := MergedBehind{Head: sha('c'), Base: sha('8'), Commits: 2, Parent: sha('5'), Rule: 4}
	for range 2 {
		if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), &b); err != nil {
			t.Fatal(err)
		}
	}
	merged, delivered := kinds(t, d.s, d.acc.ID, MergeMerged), kinds(t, d.s, d.plan.ID, KindDelivered)
	if got := d.item(t, d.plan.ID).Delivered; got == nil || got.Behind == nil || *got.Behind != b || got.Base != sha('9') {
		t.Fatalf("delivery %+v", got)
	}
	if len(merged) != 1 || len(delivered) != 1 || merged[0].Behind == nil || *merged[0].Behind != b {
		t.Fatalf("merged %+v, delivered %+v", merged, delivered)
	}
	for _, body := range []string{merged[0].Body, delivered[0].Body} {
		for _, want := range []string{"2 commits behind " + sha('8'), "relaxed rule (repository version 4)", "landed on " + sha('5')} {
			if !strings.Contains(body, want) {
				t.Errorf("%q lacks %q", body, want)
			}
		}
	}
	inTx(t, d.s, func(tx *Tx) {
		if list := tx.recentBehind(d.repo.ID, d.s.now()); !strings.Contains(list, d.acc.ID) {
			t.Errorf("a repair plan does not list it: %q", list)
		}
	})
	if text := (MergedBehind{Base: sha('8'), Parent: sha('5'), Rule: 4}).text(); !strings.Contains(text, "current with "+sha('8')) || !strings.Contains(text, "landed on "+sha('5')) {
		t.Errorf("a merge the base moved under reads %q", text)
	}
	if text := (MergedBehind{Base: sha('8'), Commits: 1, Parent: sha('8'), Approval: 9}).text(); !strings.Contains(text, "approval (update 9)") || strings.Contains(text, "landed") {
		t.Errorf("an approved merge reads %q", text)
	}
}

// A merge call with no known outcome outlives its request: the next request
// of the same head reads it back with the permission it went out with.
func TestAnUnreadFinalMergeOutlivesItsRequest(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, req := d.requested(t)
	e, _ := d.queueEntry(t, d.acc.ID)
	to := e
	to.PendingRule = 4
	if ok, err := d.s.QueueStep(QueueStep{From: e, To: &to}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "merging failed 3 times", "", Parts{}); err != nil {
		t.Fatal(err)
	}
	again := func() QueueEntry {
		call(t, d.s, a, finalTurn(d.acc.ID))
		d.inReview(t, a, d.acc.ID)
		call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')))
		e, _ := d.queueEntry(t, d.acc.ID)
		return e
	}
	if e := again(); e.PendingRule != 4 || d.item(t, d.plan.ID).Integration.Unread != nil {
		t.Fatalf("the new request's entry %+v", e)
	}
	editItem(t, d.s.Store, d.plan.ID, func(p *Item) {
		p.Integration.Unread = &UnreadMerge{PR: finalPR, Head: sha('b'), Approval: 5}
	})
	call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "again"})
	// The entry's own permission replaced the one of another head.
	if u := d.item(t, d.plan.ID).Integration.Unread; u == nil || u.Rule != 4 || u.Head != sha('c') {
		t.Fatalf("unread %+v", u)
	}
	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Integration.Unread.Head = sha('b') })
	if e := again(); e.PendingRule != 0 || e.PendingApproval != 0 {
		t.Fatalf("another head's permission was used: %+v", e)
	}
}

// An answered call leaves no permission behind, on its entry or, when its
// request left the queue during the call, on the plan.
func TestAnAnsweredFinalCallLeavesNoPermission(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	e, _ := d.queueEntry(t, d.acc.ID)
	to := e
	to.PendingApproval = 5
	reserve := func() {
		if ok, err := d.s.QueueStep(QueueStep{From: e, To: &to}); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	settle := func(e QueueEntry) {
		if err := d.s.SettleFinal(e); err != nil {
			t.Fatal(err)
		}
	}
	reserve()
	settle(to)
	if got, _ := d.queueEntry(t, d.acc.ID); got != e {
		t.Fatalf("settled entry %+v, want %+v", got, e)
	}
	reserve()
	call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "again"})
	other := to
	other.Head = sha('b')
	settle(other)
	settle(e)
	if d.item(t, d.plan.ID).Integration.Unread == nil {
		t.Fatal("another call's answer settled this one")
	}
	settle(to)
	if u := d.item(t, d.plan.ID).Integration.Unread; u != nil {
		t.Fatalf("unread %+v after the answer", u)
	}
}
