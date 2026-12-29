package control

import (
	"strings"
	"sync"
	"testing"
)

func acceptingOn(t *testing.T, d *delivering, host string) Actor {
	t.Helper()
	a := d.accepting(t)
	storeWrite(t, d.s, func(tx *Tx) {
		at := tx.attempt(a.Attempt)
		at.Host = host
		tx.PutAttempt(at)
	})
	return a
}

func TestConcurrentFinalTurnsAndDelivery(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	a, b := d.accepting(t), acceptingOn(t, o, "spare")
	var wg sync.WaitGroup
	for actor, task := range map[Actor]string{a: d.acc.ID, b: o.acc.ID} {
		wg.Go(func() {
			r := finalTurn(task)
			r.Key = Secret()
			if out, err := d.s.Execute(actor, r); err != nil || len(out.Updates) != 2 {
				t.Errorf("%s grant: %+v, %v", task, out, err)
			}
		})
	}
	wg.Wait()
	for actor, plan := range map[Actor]*delivering{a: d, b: o} {
		plan.inReview(t, actor, plan.acc.ID)
		call(t, d.s, actor, finalRequest(plan.acc.ID, 'c', fullGate('c')))
	}
	q := call(t, d.s, op, Request{Op: "merge-queue", ID: d.repo.ID})
	if len(q.Queue) != 2 || len(q.Final.Others) != 1 || q.Queue[0].Host == q.Queue[1].Host {
		t.Fatalf("queue %+v turns %+v", q.Queue, q.Final)
	}
	for _, e := range q.Queue {
		if e.HeldBy != "" || !strings.Contains(kinds(t, d.s, e.Task, KindFinalTurn)[0].Body, e.Host) {
			t.Fatalf("wrong reservation %+v", e)
		}
		if err := d.s.RecordDelivered(e.Task, e.Request, e.Head, sha('d'), nil); err != nil {
			t.Fatal(err)
		}
	}
	if d.item(t, d.repo.ID).Final != nil || d.item(t, d.plan.ID).Delivered == nil || d.item(t, o.plan.ID).Delivered == nil {
		t.Fatal("incomplete delivery")
	}
}

func TestLegacyTurnSplitsWaitersInOrder(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	first, remote, last := d.another(t), d.another(t), d.another(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	for _, p := range []*delivering{first, remote, last} {
		call(t, d.s, p.accepting(t), finalTurn(p.acc.ID))
	}
	storeWrite(t, d.s, func(tx *Tx) {
		r := tx.item(d.repo.ID)
		r.Final.Holder.Host = ""
		for i := range r.Final.Waiting {
			r.Final.Waiting[i].Host = ""
		}
		at := tx.attempt(r.Final.Waiting[1].Attempt)
		at.Host = "mac"
		tx.PutAttempt(at)
		tx.PutItem(r)
	})
	sweep(t, d.s)
	d.passOn(t, true)
	f := Final(d.item(t, d.repo.ID))
	if f.Holder.Task != d.acc.ID || f.Holder.Host != "devbox" || len(f.Others) != 1 || f.Others[0].Task != remote.acc.ID || len(f.Waiting) != 2 || f.Waiting[0].Task != first.acc.ID || f.Waiting[1].Task != last.acc.ID {
		t.Fatalf("upgrade %+v", f)
	}
	call(t, d.s, op, Request{Op: "stop", ID: first.plan.ID})
	call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
	d.passOn(t, true)
	inTx(t, d.s, func(tx *Tx) {
		turns := tx.FinalByHost(tx.item(d.repo.ID))
		if turns["mac"].Holder.Task != remote.acc.ID || turns["devbox"].Holder.Task != last.acc.ID {
			t.Fatalf("handoff %+v", turns)
		}
	})
}

func TestWaitingExecutionReplacedOnAnotherHost(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	call(t, d.s, d.accepting(t), finalTurn(d.acc.ID))
	a := o.accepting(t)
	call(t, d.s, a, finalTurn(o.acc.ID))
	if err := d.s.SetAttempt(a.Attempt, "ended", ""); err != nil {
		t.Fatal(err)
	}
	b, _ := dispatch(t, d.s, o.acc)
	storeWrite(t, d.s, func(tx *Tx) {
		at := tx.attempt(b.Attempt)
		at.Host = "mac"
		tx.PutAttempt(at)
	})
	call(t, d.s, b, finalTurn(o.acc.ID))
	f := Final(d.item(t, d.repo.ID))
	if len(f.Waiting) != 0 || len(f.Others) != 1 || f.Others[0].Attempt != b.Attempt || f.Holder.Task != d.acc.ID {
		t.Fatalf("after replacement %+v", f)
	}
}
