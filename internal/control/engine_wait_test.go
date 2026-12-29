package control

import (
	"testing"
	"time"
)

// waitingTurn is d's plan holding the turn while o's acceptance task waits
// for it, a minute later on the clock.
func waitingTurn(t *testing.T) (d, o *delivering, holder, waiter Actor) {
	t.Helper()
	d = newDelivering(t)
	o = d.another(t)
	holder, waiter = d.accepting(t), o.accepting(t)
	call(t, d.s, holder, finalTurn(d.acc.ID))
	call(t, d.s, waiter, finalTurn(o.acc.ID))
	now := d.s.now().Add(time.Minute)
	d.s.Now = func() time.Time { return now }
	o.s = d.s
	return d, o, holder, waiter
}

// awaits is the request task's current execution waits for the turn on, 0
// for none, and whether it holds the turn.
func awaits(t *testing.T, s Service, task string) (ask int, holds bool) {
	t.Helper()
	inTx(t, s, func(tx *Tx) {
		item := tx.item(task)
		at := tx.attempt(item.Attempt)
		if u, ok := tx.AwaitsTurn(item, at); ok {
			ask = u.ID
		}
		holds = tx.HoldsTurn(item, at)
	})
	return ask, holds
}

func TestAnExecutionAwaitsTheTurnUntilItLearnsTheAnswer(t *testing.T) {
	t.Parallel()
	seen := func(tx *Tx, task string, id int) {
		changeAttempt(tx, tx.item(task).Attempt, func(at *Attempt) { at.Seen = id })
	}
	for name, c := range map[string]struct {
		do    func(t *testing.T, d, o *delivering, holder, waiter Actor)
		waits bool
		holds bool
	}{
		"in the wait list": {do: func(*testing.T, *delivering, *delivering, Actor, Actor) {}, waits: true},
		"in review": {do: func(t *testing.T, _, o *delivering, _, waiter Actor) {
			o.inReview(t, waiter, o.acc.ID)
		}, waits: true},
		"after mail it was woken for": {do: func(t *testing.T, d, o *delivering, _, _ Actor) {
			u := call(t, d.s, op, Request{Op: "say", ID: o.acc.ID, Body: "unsolicited"}).Updates[0]
			storeWrite(t, d.s, func(tx *Tx) { seen(tx, o.acc.ID, u.ID) })
		}, waits: true},
		"granted late, not told": {do: func(t *testing.T, d, _ *delivering, holder, _ Actor) {
			call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
			d.passOn(t, false)
		}, waits: true, holds: true},
		"granted late, told": {do: func(t *testing.T, d, o *delivering, holder, _ Actor) {
			call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
			d.passOn(t, false)
			grant := kinds(t, d.s, o.acc.ID, KindFinalTurn)[0]
			storeWrite(t, d.s, func(tx *Tx) { seen(tx, o.acc.ID, grant.ID) })
		}, holds: true},
		"granted late, at work since": {do: func(t *testing.T, d, o *delivering, holder, waiter Actor) {
			call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
			d.passOn(t, false)
			call(t, d.s, waiter, Request{Op: "say", ID: o.acc.ID, Body: "validating"})
		}, holds: true},
		"offered, not woken": {do: func(t *testing.T, d, o *delivering, holder, _ Actor) {
			call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
			storeWrite(t, d.s, func(tx *Tx) { tx.OfferTurn(o.acc.ID, d.s.now()) })
		}, waits: true, holds: true},
		"woken with it": {do: func(t *testing.T, d, _ *delivering, holder, _ Actor) {
			call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
			d.passOn(t, true)
		}, holds: true},
		"first in line": {do: func(t *testing.T, d, _ *delivering, holder, _ Actor) {
			call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
		}, waits: true},
		"released, not told": {do: func(t *testing.T, d, o *delivering, _, _ Actor) {
			storeWrite(t, d.s, func(tx *Tx) { leaveFinal(tx, coordinatorActor, tx.item(o.acc.ID), "no longer ready", d.s.now()) })
		}, waits: true},
		"released by itself": {do: func(t *testing.T, d, o *delivering, _, waiter Actor) {
			call(t, d.s, waiter, Request{Op: "final-release", ID: o.acc.ID, Body: "not ready"})
		}},
		"on another host now": {do: func(t *testing.T, d, o *delivering, _, waiter Actor) {
			storeWrite(t, d.s, func(tx *Tx) { changeAttempt(tx, waiter.Attempt, func(at *Attempt) { at.Host = "mac" }) })
		}},
		"at a hard stop": {do: func(t *testing.T, d, o *delivering, _, _ Actor) {
			storeWrite(t, d.s, func(tx *Tx) { changeItem(tx, o.acc.ID, func(it *Item) { it.State = "needs-human" }) })
		}},
		"replaced by a later execution": {do: func(t *testing.T, d, o *delivering, _, waiter Actor) {
			if err := d.s.SetAttempt(waiter.Attempt, "ended", ""); err != nil {
				t.Fatal(err)
			}
			dispatch(t, d.s, o.acc)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, o, holder, waiter := waitingTurn(t)
			c.do(t, d, o, holder, waiter)
			ask, holds := awaits(t, d.s, o.acc.ID)
			if (ask != 0) != c.waits || holds != c.holds {
				t.Fatalf("awaits request %d, want %v; holds %v, want %v", ask, c.waits, holds, c.holds)
			}
			if want := kinds(t, d.s, o.acc.ID, KindFinalAsk)[0].ID; c.waits && ask != want {
				t.Fatalf("awaits request %d, want its own %d", ask, want)
			}
		})
	}
	t.Run("granted at once", func(t *testing.T) {
		t.Parallel()
		d, _, _, _ := waitingTurn(t)
		if ask, holds := awaits(t, d.s, d.acc.ID); ask != 0 || !holds {
			t.Fatalf("the holder awaits %d, holds %v", ask, holds)
		}
	})
}

// A stored wait hides a stale waiting cause only while its records stand,
// and nothing else.
func TestAVerifiedEngineWaitIsNotStuck(t *testing.T) {
	t.Parallel()
	const ask, mail = 20, 30
	waits := func(w EngineWait) func(*Tx) {
		return func(tx *Tx) {
			sessionCause(StuckWaiting)(tx)
			changeAttempt(tx, "a4", func(at *Attempt) { at.Wait = w })
		}
	}
	turn := func(tx *Tx) {
		waits(EngineWait{Reason: WaitFinalTurn, Request: ask})(tx)
		tx.PutUpdate(Update{ID: ask, Item: "t3", Kind: KindFinalAsk, Author: "a4", At: stuckAt})
		changeItem(tx, "r1", func(it *Item) {
			it.Final = &Finalisation{Holder: &FinalTurn{Host: "devbox", Task: "t9", Attempt: "a8"},
				Waiting: []FinalTurn{{Host: "devbox", Task: "t3", Plan: "p2", Attempt: "a4", Asked: ask}}}
		})
	}
	queued := func(tx *Tx) {
		changeItem(tx, "t3", func(it *Item) { it.State = "in-review" })
		waits(EngineWait{Reason: WaitMerge, Request: ask})(tx)
		tx.PutQueueEntry(QueueEntry{Task: "t3", Repo: "r1", Request: ask, Phase: QueueWaiting})
	}
	for name, c := range map[string]struct {
		set  []func(*Tx)
		want bool
	}{
		"no wait":   {set: []func(*Tx){sessionCause(StuckWaiting)}, want: true},
		"the turn":  {set: []func(*Tx){turn}},
		"the queue": {set: []func(*Tx){queued}},
		"capacity":  {set: []func(*Tx){waits(EngineWait{Reason: WaitCapacity, Message: mail})}},
		"a delivered message": {set: []func(*Tx){waits(EngineWait{Reason: WaitCapacity, Message: mail}),
			func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.Seen = mail }) }}, want: true},
		"another request": {set: []func(*Tx){turn,
			func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.Wait.Request = ask - 1 }) }}, want: true},
		"a turn given up": {set: []func(*Tx){turn, func(tx *Tx) { changeItem(tx, "r1", func(it *Item) { it.Final = nil }) }}, want: true},
		"a raised hand": {set: []func(*Tx){waits(EngineWait{Reason: WaitCapacity, Message: mail}),
			func(tx *Tx) { changeItem(tx, "t3", func(it *Item) { it.State = "needs-human" }) }}, want: true},
		"a quiet session": {set: []func(*Tx){turn, sessionCause(StuckQuiet)}, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			storeWrite(t, s, func(tx *Tx) {
				stuckWorld(tx)
				for _, set := range c.set {
					set(tx)
				}
			})
			if got := entryIDs(readStuck(t, s, stuckAt.Add(time.Hour))); (len(got) == 1) != c.want {
				t.Fatalf("stuck %q, want one: %v", got, c.want)
			}
		})
	}
	t.Run("a queue entry's own end", func(t *testing.T) {
		t.Parallel()
		s := service(t)
		storeWrite(t, s, func(tx *Tx) {
			stuckWorld(tx)
			queued(tx)
			if !tx.WaitsOnEngine(tx.item("t3")) {
				t.Error("a queued request is no wait")
			}
			change(tx.PutQueueEntry, QueueEntry{Task: "t3", Repo: "r1", Request: ask}, func(e *QueueEntry) { e.Phase = QueueRefresh })
			if tx.WaitsOnEngine(tx.item("t3")) {
				t.Error("a refresh turn, the session's own work, is a wait")
			}
		})
	})
}
