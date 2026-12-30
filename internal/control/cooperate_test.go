package control

import (
	"testing"
	"time"
)

func TestFinalWaitIsBoundToExecutionTurnAndTip(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	if err := d.s.Started(a.Attempt, "@1", "", "branch"); err != nil {
		t.Fatal(err)
	}
	r := Request{Op: "final-wait", ID: d.acc.ID, Merge: &MergeRequest{PR: finalPR, Head: sha('c')}}
	reject(t, d.s, a, r, 409)
	call(t, d.s, a, finalTurn(d.acc.ID))
	reject(t, d.s, a, r, 409)
	d.inReview(t, a, d.acc.ID)
	reject(t, d.s, op, r, 403)
	reject(t, d.s, a, Request{Op: "checkpoint", ID: d.one.ID}, 403)
	for _, m := range []*MergeRequest{nil, {PR: finalPR, Head: sha('b')}, {PR: finalPR + "1", Head: sha('c')}} {
		bad := r
		bad.Merge = m
		reject(t, d.s, a, bad, 409)
	}
	u := call(t, d.s, a, r).Updates[0]
	reject(t, d.s, a, r, 409)
	if err := d.s.write(func(tx *Tx) error {
		tx.ObserveCI(a.Attempt, u.ID+1, false, d.s.now())
		tx.ObserveCI(a.Attempt, u.ID, true, d.s.now())
		at := tx.attempt(a.Attempt)
		at.Wait = EngineWait{Reason: WaitCI, Request: u.ID}
		tx.PutAttempt(at)
		if !tx.WaitsOnEngine(tx.item(d.acc.ID)) || at.CI.Checked.IsZero() {
			t.Error("lost wait")
		}
		tx.ObserveCI(a.Attempt, u.ID, false, d.s.now())
		tx.ObserveCI(a.Attempt, u.ID, false, d.s.now())
		if tx.WaitsOnEngine(tx.item(d.acc.ID)) {
			t.Error("answer did not end wait")
		}
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(kinds(t, d.s, d.acc.ID, KindCIReady)) != 1 || len(kinds(t, d.s, d.acc.ID, "merge-request")) != 0 {
		t.Fatal("duplicate wake or merge request")
	}
}

func TestRecallNeverWithdrawsALiveMerge(t *testing.T) {
	t.Parallel()
	for _, credit := range []bool{false, true} {
		checkLiveRecall(t, credit)
	}
}

func checkLiveRecall(t *testing.T, credit bool) {
	t.Helper()
	d := newDelivering(t)
	a, _ := d.requested(t)
	if err := d.s.Started(a.Attempt, "@1", "", "branch"); err != nil {
		t.Fatal(err)
	}
	now := d.s.now()
	d.s.Now = func() time.Time { return now }
	var e QueueEntry
	if err := d.s.write(func(tx *Tx) error {
		e, _ = tx.QueueEntry(d.acc.ID)
		tx.QueueCI(e, true, now)
		at := tx.attempt(a.Attempt)
		if !tx.BoundCI(at) || !at.CI.Queued {
			t.Error(at.CI)
		}
		tx.TrackRecall(at, now, credit)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	release, err := d.s.BeginMerge(e, false)
	if err != nil || release == nil {
		t.Fatal(err)
	}
	now = now.Add(FinalOfferWait)
	if !credit {
		now = now.Add(3 * time.Hour)
	}
	sweep(t, d.s)
	if d.holder(t) != d.acc.ID {
		t.Fatal("withdrew live call")
	}
	storeWrite(t, d.s, func(tx *Tx) {
		if got, ok := tx.QueueEntry(e.Task); !ok || got.Request != e.Request {
			t.Error("withdrew live entry")
		}
	})
	release()
	sweep(t, d.s)
	if d.holder(t) != "" {
		t.Fatal("hold remained")
	}
}
