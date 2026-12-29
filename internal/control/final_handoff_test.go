package control

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// passOn does what a pass does for the tasks due a turn on d's repository
// whose sessions can run: it offers each the turn and starts it. Without told
// the turn is as an older server granted it, which nobody has told its session.
// It returns the first holder.
func (d *delivering) passOn(t *testing.T, told bool) string {
	t.Helper()
	storeWrite(t, d.s, func(tx *Tx) {
		for _, due := range tx.TurnsDue(d.s.now()) {
			if !tx.OfferTurn(due.Task, d.s.now()) {
				t.Errorf("%s was not offered its turn: %+v", due.Task, due)
			}
			if u, handed := tx.HandTurn(due.Task, due.Attempt, d.s.now()); handed && !told {
				u.Told = false
				tx.PutUpdate(u)
			}
		}
	})
	return d.holder(t)
}

func (d *delivering) offer(t *testing.T, task string) (offered bool) {
	t.Helper()
	storeWrite(t, d.s, func(tx *Tx) { offered = tx.OfferTurn(task, d.s.now()) })
	return offered
}

func (d *delivering) after(by time.Duration) {
	now := d.s.now().Add(by)
	d.s.Now = func() time.Time { return now }
}

// freed is waitingTurn once the holder has released the turn, with a task of
// another plan queued to merge on the same host: due is first in line.
func freed(t *testing.T) (d, due *delivering, first Actor) {
	t.Helper()
	d, due, holder, first := waitingTurn(t)
	call(t, d.s, holder, Request{Op: "final-release", ID: d.acc.ID, Body: "red"})
	return d, due, first
}

// heldBy is the task whose turn pauses a merge of d's own acceptance task.
func (d *delivering) heldBy(t *testing.T) (by string) {
	t.Helper()
	storeWrite(t, d.s, func(tx *Tx) {
		tx.PutQueueEntry(QueueEntry{Task: d.acc.ID, Repo: d.repo.ID, Request: 1, Phase: QueueWaiting})
	})
	q := call(t, d.s, op, Request{Op: "merge-queue", ID: d.repo.ID}).Queue
	storeWrite(t, d.s, func(tx *Tx) { tx.DeleteQueueEntry(d.acc.ID) })
	return q[0].HeldBy
}

// A freed turn waits, with no holder and no merge held, until its first
// waiter can run. The window starts at the handoff, however late that is.
func TestAFreedTurnStartsOnlyOnceItIsHandedOver(t *testing.T) {
	t.Parallel()
	d, due, _ := freed(t)
	for range 3 {
		d.after(time.Hour)
		sweep(t, d.s)
	}
	if f := Final(d.item(t, d.repo.ID)); f.Holder != nil || len(f.Waiting) != 1 || d.heldBy(t) != "" {
		t.Fatalf("a turn nobody can run is held: %+v", f)
	}
	if got := due.waits(t); !slices.Equal(got, []DeliveryWait{{Reason: WaitFinalTurn, Task: due.acc.ID}}) {
		t.Fatalf("the first in line waits on %+v", got)
	}
	if !d.offer(t, due.acc.ID) || d.offer(t, due.acc.ID) {
		t.Fatal("want one offer")
	}
	h := Final(d.item(t, d.repo.ID)).Holder
	if h == nil || !h.Pending() || !h.Deadline.IsZero() || d.heldBy(t) != due.acc.ID || len(kinds(t, d.s, due.acc.ID, KindFinalTurn)) != 0 {
		t.Fatalf("the offered turn %+v", h)
	}
	if got := due.waits(t); !slices.Equal(got, []DeliveryWait{{Reason: WaitFinalTurn, Task: due.acc.ID}}) {
		t.Fatalf("the offered task waits on %+v", got)
	}
	inTx(t, d.s, func(tx *Tx) {
		if got := tx.FinalByHost(tx.item(d.repo.ID))["devbox"].turnSummary(); !strings.Contains(got, "being given the turn") {
			t.Fatalf("the offered turn reads %q", got)
		}
	})
	d.after(5 * time.Minute)
	sweep(t, d.s)
	storeWrite(t, d.s, func(tx *Tx) { tx.HandTurn(due.acc.ID, h.Attempt, d.s.now()) })
	h = Final(d.item(t, d.repo.ID)).Holder
	if !h.Granted.Equal(d.s.now()) || !h.Deadline.Equal(d.s.now().Add(FinalTurnWait)) || h.Handoff != (Handoff{}) {
		t.Fatalf("the running turn %+v", h)
	}
	if got := kinds(t, d.s, due.acc.ID, KindFinalTurn); len(got) != 1 || !got[0].Told {
		t.Fatalf("the grants %+v", got)
	}
}

func (d *delivering) waits(t *testing.T) (out []DeliveryWait) {
	t.Helper()
	inTx(t, d.s, func(tx *Tx) { out = finalWaits(tx, tx.item(d.plan.ID), d.acc.ID) })
	return out
}

// Only a requester that holds a slot gets a free turn in the reply, and never
// ahead of one that is waiting.
func TestOnlyAChargedRequesterFirstInLineGetsTheTurnAtOnce(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	a, b := d.accepting(t), o.accepting(t)
	park := func(actor Actor, parked bool) {
		editAttempt(t, d.s.Store, actor.Attempt, func(at *Attempt) { at.Parked = parked })
	}
	park(a, true)
	out := call(t, d.s, a, finalTurn(d.acc.ID))
	if d.holder(t) != "" || len(out.Updates) != 1 || !strings.Contains(out.Updates[0].Body, "first in line") {
		t.Fatalf("a parked requester: holder %q, %+v", d.holder(t), out.Updates)
	}
	out = call(t, d.s, b, finalTurn(o.acc.ID))
	if d.holder(t) != "" || len(out.Updates) != 1 || !strings.Contains(out.Updates[0].Body, d.acc.ID+" is first in line") {
		t.Fatalf("a later request jumped the queue: holder %q, %+v", d.holder(t), out.Updates)
	}
	if again := call(t, d.s, b, finalTurn(o.acc.ID)); len(again.Updates) != 0 || d.holder(t) != "" {
		t.Fatalf("a repeat jumped the queue: %+v", again.Updates)
	}
	park(a, false)
	if out = call(t, d.s, a, finalTurn(d.acc.ID)); d.holder(t) != d.acc.ID || len(out.Updates) != 1 || out.Updates[0].Kind != KindFinalTurn {
		t.Fatalf("a repeat with a slot: holder %q, %+v", d.holder(t), out.Updates)
	}
	if f := Final(d.item(t, d.repo.ID)); len(f.Waiting) != 1 || f.Waiting[0].Task != o.acc.ID {
		t.Fatalf("the queue %+v", f)
	}
}

// An offer nobody could deliver goes back after FinalOfferWait: merges resume,
// the task keeps its place ahead of later requests, and the turn is offered
// again only after as long.
func TestAnUndeliveredOfferGoesBackAndKeepsItsPlace(t *testing.T) {
	t.Parallel()
	d, due, first := freed(t)
	d.offer(t, due.acc.ID)
	late := d.another(t)
	call(t, d.s, late.accepting(t), finalTurn(late.acc.ID))
	h := Final(d.item(t, d.repo.ID)).Holder
	try, begun, err := d.s.BeginHandoff(due.acc.ID, h.Handoff.Offer)
	if err != nil || !begun || try.Unsure {
		t.Fatal(try, begun, err)
	}
	if err := d.s.FailHandoff(try, "tmux refused", true); err != nil {
		t.Fatal(err)
	}
	d.after(FinalOfferWait - time.Second)
	sweep(t, d.s)
	if d.holder(t) != due.acc.ID {
		t.Fatal("taken back early")
	}
	d.after(time.Second)
	sweep(t, d.s)
	sweep(t, d.s)
	f := Final(d.item(t, d.repo.ID))
	back := kinds(t, d.s, due.acc.ID, KindFinalReturned)
	if f.Holder != nil || len(f.Waiting) != 2 || f.Waiting[0].Attempt != first.Attempt || d.heldBy(t) != "" ||
		len(back) != 1 || !strings.Contains(back[0].Body, "tmux refused") || len(kinds(t, d.s, due.acc.ID, KindFinalReleased)) != 0 {
		t.Fatalf("turn %+v, updates %+v", f, back)
	}
	if d.offer(t, due.acc.ID) || d.offer(t, late.acc.ID) {
		t.Fatal("offered again at once, or to a later request")
	}
	if _, begun, err := d.s.BeginHandoff(due.acc.ID, h.Handoff.Offer); err != nil || begun {
		t.Fatalf("the old offer could still be delivered: %v", err)
	}
	d.after(FinalOfferWait)
	if !d.offer(t, due.acc.ID) {
		t.Fatal("never offered again")
	}
	if again := Final(d.item(t, d.repo.ID)).Holder; again.Handoff.Offer == h.Handoff.Offer || again.Handoff.Failure != "tmux refused" {
		t.Fatalf("the second offer %+v", again.Handoff)
	}
	again, begun, err := d.s.BeginHandoff(due.acc.ID, Final(d.item(t, d.repo.ID)).Holder.Handoff.Offer)
	if err != nil || !begun || !again.Unsure {
		t.Fatalf("the second offer's first try forgot the last one's outcome: %+v, %v", again, err)
	}
	if err := errors.Join(d.s.FailHandoff(again, "unsent text", false), d.s.FailHandoff(try, "late", false)); err != nil {
		t.Fatal(err)
	}
	inTx(t, d.s, func(tx *Tx) {
		if now := Final(tx.item(d.repo.ID)).Holder.Handoff; now.Failure != "unsent text" || !tx.attempt(first.Attempt).Unsure {
			t.Fatalf("a try that sent nothing left %+v", now)
		}
	})
}

// Whatever its offered session does with the turn starts it, or gives it up;
// nothing it does runs on a deadline that began before.
func TestAnOfferedSessionThatActsStartsItsTurn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		act      func(t *testing.T, d, due *delivering, a Actor)
		extended int
		released bool
	}{
		"asks again": {act: func(t *testing.T, d, due *delivering, a Actor) {
			if out := call(t, d.s, a, finalTurn(due.acc.ID)); len(out.Updates) != 1 || out.Updates[0].Kind != KindFinalTurn {
				t.Fatalf("the reply %+v", out.Updates)
			}
		}},
		"extends": {act: func(t *testing.T, d, due *delivering, a Actor) {
			call(t, d.s, a, Request{Op: "final-extend", ID: due.acc.ID, Body: "slow gate"})
		}, extended: 1},
		"delivers": {act: func(t *testing.T, d, due *delivering, a Actor) {
			due.s = d.s
			due.inReview(t, a, due.acc.ID)
			call(t, d.s, a, finalRequest(due.acc.ID, 'c', fullGate('c')))
		}},
		"releases": {act: func(t *testing.T, d, due *delivering, a Actor) {
			call(t, d.s, a, Request{Op: "final-release", ID: due.acc.ID, Body: "not ready"})
		}, released: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, due, a := freed(t)
			d.offer(t, due.acc.ID)
			d.after(9 * time.Minute)
			c.act(t, d, due, a)
			h := Final(d.item(t, d.repo.ID)).Holder
			if c.released {
				if h != nil || len(kinds(t, d.s, due.acc.ID, KindFinalTurn)) != 0 {
					t.Fatalf("after its release %+v", h)
				}
				return
			}
			want := d.s.now().Add(FinalTurnWait + time.Duration(c.extended)*TurnWait)
			if h == nil || h.Pending() || !h.Deadline.Equal(want) || len(kinds(t, d.s, due.acc.ID, KindFinalTurn)) != 1 {
				t.Fatalf("the turn %+v, want deadline %s", h, want)
			}
		})
	}
}

// Nothing but the task's own turn command shows that its session knows of the
// turn: after a wake of unknown outcome, other work of its starts no window.
func TestOtherWorkOfTheOfferedSessionStartsNoTurn(t *testing.T) {
	t.Parallel()
	d, due, a := freed(t)
	d.offer(t, due.acc.ID)
	if _, begun, err := d.s.BeginHandoff(due.acc.ID, Final(d.item(t, d.repo.ID)).Holder.Handoff.Offer); err != nil || !begun {
		t.Fatal(begun, err)
	}
	call(t, d.s, a, Request{Op: "say", ID: due.acc.ID, Body: "my background job ended"})
	sweep(t, d.s)
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || !h.Pending() || len(kinds(t, d.s, due.acc.ID, KindFinalTurn)) != 0 {
		t.Fatalf("the turn started untold: %+v", h)
	}
	if out := call(t, d.s, a, finalTurn(due.acc.ID)); len(out.Updates) != 1 || out.Updates[0].Kind != KindFinalTurn {
		t.Fatalf("its own command: %+v", out.Updates)
	}
}

// An offer taken back because its session could not run leaves the next one what
// is left of its ten minutes, unless merges have run for as long since.
func TestOffersShareTenMinutesOfHeldMerges(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ free, left time.Duration }{
		"at once":           {0, 4 * time.Minute},
		"soon after":        {9 * time.Minute, 4 * time.Minute},
		"ten minutes after": {FinalOfferWait, FinalOfferWait},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, due, _ := freed(t)
			d.offer(t, due.acc.ID)
			d.after(6 * time.Minute)
			storeWrite(t, d.s, func(tx *Tx) { tx.ReturnTurn(due.acc.ID, "it is at work", false, d.s.now()) })
			d.after(c.free)
			if !d.offer(t, due.acc.ID) {
				t.Fatal("not offered again")
			}
			d.after(c.left - time.Second)
			sweep(t, d.s)
			if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || !h.Pending() {
				t.Fatalf("taken back early: %+v", h)
			}
			d.after(time.Second)
			sweep(t, d.s)
			if h := Final(d.item(t, d.repo.ID)).Holder; h != nil || d.offer(t, due.acc.ID) {
				t.Fatalf("still holds merges: %+v", h)
			}
			d.after(FinalOfferWait)
			if !d.offer(t, due.acc.ID) {
				t.Fatal("not offered after the pause")
			}
		})
	}
}

// An offer ends with its task's readiness, and the next in line follows; the
// task is told once, whatever ended it.
func TestAnOfferEndsWithItsTasksReadiness(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(t *testing.T, d, due *delivering, a Actor){
		"stop": func(t *testing.T, d, due *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "task-stop", ID: due.acc.ID})
		},
		"move": func(t *testing.T, d, due *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "task-move", ID: due.acc.ID, Move: &MoveRequest{Host: "spare"}})
		},
		"question": func(t *testing.T, d, due *delivering, a Actor) {
			call(t, d.s, a, Request{Op: "ask", ID: due.acc.ID, Body: "help"})
		},
		"question on its plan": func(t *testing.T, d, due *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "ask", ID: due.plan.ID, Body: "which way?"})
		},
		"plan stop": func(t *testing.T, d, due *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "stop", ID: due.plan.ID})
		},
		"attempt end": func(t *testing.T, d, _ *delivering, a Actor) {
			if err := d.s.SetAttempt(a.Attempt, "ended", ""); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, due, a := freed(t)
			d.s.Hosts = readFleet
			if err := d.s.SetAttempt(a.Attempt, "running", "w"); err != nil {
				t.Fatal(err)
			}
			d.offer(t, due.acc.ID)
			offer := Final(d.item(t, d.repo.ID)).Holder.Handoff.Offer
			last := d.another(t)
			call(t, d.s, last.accepting(t), finalTurn(last.acc.ID))
			lose(t, d, due, a)
			if _, begun, err := d.s.BeginHandoff(due.acc.ID, offer); err != nil || begun {
				t.Fatalf("still woken for the turn: %v", err)
			}
			// Its wake, already typed, is recorded: too late to start the turn.
			storeWrite(t, d.s, func(tx *Tx) {
				if _, handed := tx.HandTurn(due.acc.ID, a.Attempt, d.s.now()); handed {
					t.Error("the turn started for a task no longer ready")
				}
			})
			sweep(t, d.s)
			sweep(t, d.s)
			if got := kinds(t, d.s, due.acc.ID, KindFinalReleased); len(got) != 1 {
				t.Fatalf("told %+v", got)
			}
			if got := d.passOn(t, true); got != last.acc.ID {
				t.Fatalf("the turn went to %q, want the next in line", got)
			}
		})
	}
}

// A server outage spends no offer, and is no time in which engine failed to
// give a turn, unless it had failed long enough before.
func TestAnOutageIsLeftOutOfTheHandoffClocks(t *testing.T) {
	t.Parallel()
	d, due, _ := freed(t)
	d.offer(t, due.acc.ID)
	storeWrite(t, d.s, func(tx *Tx) {
		tx.EditHandoff(due.acc.ID, func(h *Handoff) { h.Failing, h.Confirmed = d.s.now(), d.s.now() })
	})
	pass := func() {
		if _, _, err := d.s.Store.StartPass(d.s.now(), 5*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	d.after(4 * time.Minute)
	pass()
	d.after(time.Hour)
	pass()
	sweep(t, d.s)
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || !h.Handoff.Offered.Equal(d.s.now().Add(-4*time.Minute)) || !h.Handoff.Failing.IsZero() {
		t.Fatalf("after an outage %+v", h)
	}
	known := d.s.now().Add(-time.Hour)
	storeWrite(t, d.s, func(tx *Tx) {
		tx.EditHandoff(due.acc.ID, func(h *Handoff) { h.Failing, h.Confirmed = known, known.Add(FinalOfferWait) })
	})
	d.after(time.Hour)
	pass()
	if h := Final(d.item(t, d.repo.ID)).Holder; !h.Handoff.Failing.Equal(known) {
		t.Fatalf("a failure the operator was told of was forgotten: %+v", h)
	}
	// Nor is it time in which merges ran, between two offers.
	for _, failed := range []bool{false, true} {
		storeWrite(t, d.s, func(tx *Tx) { tx.ReturnTurn(due.acc.ID, "why", failed, d.s.now()) })
		was := Final(d.item(t, d.repo.ID)).Waiting[0].Handoff
		d.after(time.Hour)
		pass()
		is := Final(d.item(t, d.repo.ID)).Waiting[0].Handoff
		if failed && !is.Again.Equal(was.Again.Add(time.Hour)) || !failed && !is.Returned.Equal(d.s.now()) {
			t.Fatalf("returned as failed %v: %+v became %+v", failed, was, is)
		}
		if !failed && !d.offer(t, due.acc.ID) {
			t.Fatal("not offered again")
		}
	}
}

// Turns recorded before offers existed keep their meaning: a holder its
// deadline, a waiter without a host its place.
func TestATurnFromAnOlderServerKeepsItsDeadlineAndPlace(t *testing.T) {
	t.Parallel()
	d, due, _, _ := waitingTurn(t)
	deadline := Final(d.item(t, d.repo.ID)).Holder.Deadline
	editItem(t, d.s.Store, d.repo.ID, func(r *Item) {
		final := *r.Final
		final.Waiting = slices.Clone(final.Waiting)
		final.Waiting[0].Host = ""
		r.Final = &final
	})
	sweep(t, d.s)
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || h.Pending() || !h.Deadline.Equal(deadline) {
		t.Fatalf("the older holder %+v", h)
	}
	d.after(FinalTurnWait)
	sweep(t, d.s)
	if got := kinds(t, d.s, d.acc.ID, KindFinalReleased); len(got) != 1 || !strings.Contains(got[0].Body, "deadline") {
		t.Fatalf("its release %+v", got)
	}
	if got := d.passOn(t, true); got != due.acc.ID {
		t.Fatalf("the turn went to %q", got)
	}
}
