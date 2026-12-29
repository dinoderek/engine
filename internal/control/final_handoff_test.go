package control

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// passOn does what a pass does for the tasks due a turn on d's repository
// whose sessions can run: it offers each the turn and starts it. told is
// whether the wake is known to have arrived. It returns the first holder.
func (d *delivering) passOn(t *testing.T, told bool) string {
	t.Helper()
	storeWrite(t, d.s, func(tx *Tx) {
		for _, due := range tx.TurnsDue(d.s.now()) {
			if !tx.OfferTurn(due.Task, d.s.now()) {
				t.Errorf("%s was not offered its turn: %+v", due.Task, due)
			}
			tx.HandTurn(due.Task, due.Attempt, told, d.s.now())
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
	storeWrite(t, d.s, func(tx *Tx) { tx.HandTurn(due.acc.ID, h.Attempt, true, d.s.now()) })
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
	if begun, err := d.s.BeginHandoff(due.acc.ID, h.Handoff.Offer); err != nil || !begun {
		t.Fatal(begun, err)
	}
	if err := d.s.FailHandoff(due.acc.ID, h.Handoff.Offer, "tmux refused", true); err != nil {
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
	if begun, err := d.s.BeginHandoff(due.acc.ID, h.Handoff.Offer); err != nil || begun {
		t.Fatalf("the old offer could still be delivered: %v", err)
	}
	d.after(FinalOfferWait)
	if !d.offer(t, due.acc.ID) {
		t.Fatal("never offered again")
	}
	if again := Final(d.item(t, d.repo.ID)).Holder; again.Handoff.Offer == h.Handoff.Offer || !again.Handoff.Tried.IsZero() || again.Handoff.Failure != "tmux refused" {
		t.Fatalf("the second offer %+v", again.Handoff)
	}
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
		"writes after its wake": {act: func(t *testing.T, d, due *delivering, a Actor) {
			offer := Final(d.item(t, d.repo.ID)).Holder.Handoff.Offer
			if begun, err := d.s.BeginHandoff(due.acc.ID, offer); err != nil || !begun {
				t.Fatal(begun, err)
			}
			call(t, d.s, a, Request{Op: "say", ID: due.acc.ID, Body: "validating"})
			sweep(t, d.s)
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
			if begun, err := d.s.BeginHandoff(due.acc.ID, offer); err != nil || begun {
				t.Fatalf("still woken for the turn: %v", err)
			}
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
func TestAnOutageRestartsTheHandoffClocks(t *testing.T) {
	t.Parallel()
	d, due, _ := freed(t)
	d.offer(t, due.acc.ID)
	storeWrite(t, d.s, func(tx *Tx) { tx.EditHandoff(due.acc.ID, func(h *Handoff) { h.Failing = d.s.now() }) })
	pass := func() {
		if _, _, err := d.s.Store.StartPass(d.s.now(), 5*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	d.after(time.Hour)
	pass()
	sweep(t, d.s)
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || !h.Handoff.Offered.Equal(d.s.now()) || !h.Handoff.Failing.IsZero() {
		t.Fatalf("after an outage %+v", h)
	}
	known := d.s.now().Add(-time.Hour)
	storeWrite(t, d.s, func(tx *Tx) { tx.EditHandoff(due.acc.ID, func(h *Handoff) { h.Failing = known }) })
	d.after(time.Hour)
	pass()
	if h := Final(d.item(t, d.repo.ID)).Holder; !h.Handoff.Failing.Equal(known) {
		t.Fatalf("a failure the operator was told of was forgotten: %+v", h)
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

// Requests, releases, offers, wakes and sweeps race: there is one holder at a
// time, no task is granted the turn while another holds it, and each gets it
// in the end.
func TestConcurrentRequestsReleasesAndOffersKeepOneHolder(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	plans := []*delivering{d, d.another(t), d.another(t), d.another(t)}
	actors := map[string]Actor{}
	for i, p := range plans {
		actors[p.acc.ID] = p.accepting(t)
		// Half ask while parked: only an offer gives them the turn.
		editAttempt(t, d.s.Store, actors[p.acc.ID].Attempt, func(at *Attempt) { at.Parked = i%2 == 1 })
	}
	var wg sync.WaitGroup
	for task, a := range actors {
		wg.Go(func() { d.takesATurn(t, a, task) })
	}
	done := make(chan struct{})
	var passes sync.WaitGroup
	passes.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
				d.passes(t)
			}
		}
	})
	wg.Wait()
	close(done)
	passes.Wait()
	d.wantOneHolderThroughout(t, plans)
}

// takesATurn has a request task's turn, work until it runs and release it.
func (d *delivering) takesATurn(t *testing.T, a Actor, task string) {
	do := func(r Request) bool {
		r.Key = Secret()
		_, err := d.s.Execute(a, r)
		if err != nil {
			t.Errorf("%s of %s: %v", r.Op, task, err)
		}
		return err == nil
	}
	ok := do(finalTurn(task))
	for running := false; ok && !running; {
		ok = do(Request{Op: "say", ID: task, Body: "working"}) && d.s.Store.Read(context.Background(), func(tx *Tx) error {
			h := Final(tx.item(d.repo.ID)).Holder
			running = h != nil && h.Task == task && !h.Pending()
			return nil
		}) == nil
	}
	if ok {
		do(Request{Op: "final-release", ID: task, Body: "done"})
	}
}

// passes sweeps, offers and hands over d's turns, each in a transaction of
// its own, as a pass does.
func (d *delivering) passes(t *testing.T) {
	due := func(each func(*Tx, FinalTurn)) error {
		return d.s.Store.Write(context.Background(), func(tx *Tx) error {
			for _, turn := range tx.TurnsDue(d.s.now()) {
				each(tx, turn)
			}
			return nil
		})
	}
	if err := errors.Join(d.s.SweepFinalTurns(nil),
		due(func(tx *Tx, turn FinalTurn) { tx.OfferTurn(turn.Task, d.s.now()) }),
		due(func(tx *Tx, turn FinalTurn) { tx.HandTurn(turn.Task, turn.Attempt, true, d.s.now()) })); err != nil {
		t.Error(err)
	}
}

// wantOneHolderThroughout replays the grants and releases of plans' tasks.
func (d *delivering) wantOneHolderThroughout(t *testing.T, plans []*delivering) {
	t.Helper()
	var all []Update
	for _, p := range plans {
		granted, released := kinds(t, d.s, p.acc.ID, KindFinalTurn), kinds(t, d.s, p.acc.ID, KindFinalReleased)
		if len(granted) != 1 || len(released) != 1 {
			t.Fatalf("%s was granted the turn %d times and released it %d times", p.acc.ID, len(granted), len(released))
		}
		all = append(all, granted[0], released[0])
	}
	slices.SortFunc(all, func(a, b Update) int { return a.ID - b.ID })
	holder := ""
	for _, u := range all {
		if u.Kind == KindFinalTurn && holder != "" || u.Kind == KindFinalReleased && holder != u.Item {
			t.Fatalf("%s for %s while %q held it", u.Kind, u.Item, holder)
		}
		holder = ""
		if u.Kind == KindFinalTurn {
			holder = u.Item
		}
	}
	if f := d.item(t, d.repo.ID).Final; f != nil {
		t.Fatalf("a turn was left behind: %+v", f)
	}
}
