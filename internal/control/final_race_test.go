package control

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

// Requests, releases, offers, wakes, sweeps, final merge requests, queue steps
// and merge results race. There is one holder at a time, no request outlives
// its turn, a result ends no turn but its own request's, and each task gets the
// turn once.
func TestConcurrentTurnsAndQueueCallsKeepOneHolder(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	r := turnRace{d: d, plans: []*delivering{d, d.another(t), d.another(t), d.another(t)}, actors: map[string]Actor{}, over: make(chan struct{})}
	for i, p := range r.plans {
		p.s = d.s
		r.actors[p.acc.ID] = p.accepting(t)
		p.inReview(t, r.actors[p.acc.ID], p.acc.ID)
		// Half ask while parked: only an offer gives them the turn.
		editAttempt(t, d.s.Store, r.actors[p.acc.ID].Attempt, func(at *Attempt) { at.Parked = i%2 == 1 })
	}
	var tasks, passes sync.WaitGroup
	for i, p := range r.plans {
		tasks.Go(func() { r.takesATurn(t, p.acc.ID, i) })
	}
	for _, loop := range []func(*testing.T){r.passes, r.queue} {
		passes.Go(func() {
			for {
				select {
				case <-r.over:
					return
				default:
					loop(t)
				}
			}
		})
	}
	tasks.Wait()
	close(r.over)
	passes.Wait()
	r.wantOneHolderThroughout(t)
}

type turnRace struct {
	d      *delivering
	plans  []*delivering
	actors map[string]Actor
	over   chan struct{}
}

// takesATurn has task's session request the turn, work until it runs and
// request delivery. Every other one gives the turn up at once, racing the
// merge's result; the rest work until it is over.
func (r turnRace) takesATurn(t *testing.T, task string, i int) {
	do := func(req Request) error {
		req.Key = Secret()
		_, err := r.d.s.Execute(r.actors[task], req)
		return err
	}
	holds := func() (running bool) {
		if err := r.d.s.Store.Read(context.Background(), func(tx *Tx) error {
			h := Final(tx.item(r.d.repo.ID)).Holder
			running = h != nil && h.Task == task && !h.Pending()
			return nil
		}); err != nil {
			t.Error(err)
		}
		return running
	}
	if err := do(finalTurn(task)); err != nil {
		t.Errorf("%s asks: %v", task, err)
		return
	}
	for !holds() {
		if err := do(Request{Op: "say", ID: task, Body: "waiting"}); err != nil {
			t.Errorf("%s waits: %v", task, err)
			return
		}
	}
	if err := do(finalRequest(task, 'c', fullGate('c'))); err != nil {
		t.Errorf("%s requests delivery: %v", task, err)
		return
	}
	if i%2 == 0 {
		_ = do(Request{Op: "final-release", ID: task, Body: "done"}) // refused once the merge's result ended the turn
	}
	for holds() {
		_ = do(Request{Op: "say", ID: task, Body: "delivering"})
	}
}

// passes sweeps, offers and hands over the turns, each in a transaction of
// its own, as a pass does.
func (r turnRace) passes(t *testing.T) {
	s := r.d.s
	due := func(each func(*Tx, FinalTurn)) error {
		return s.Store.Write(context.Background(), func(tx *Tx) error {
			for _, turn := range tx.TurnsDue(s.now()) {
				each(tx, turn)
			}
			return nil
		})
	}
	if err := errors.Join(s.SweepFinalTurns(nil),
		due(func(tx *Tx, turn FinalTurn) { tx.OfferTurn(turn.Task, s.now()) }),
		due(func(tx *Tx, turn FinalTurn) { tx.HandTurn(turn.Task, turn.Attempt, true, s.now()) })); err != nil {
		t.Error(err)
	}
}

// queue reads the merge queue, checks each request against the turn, moves it
// on and records its result: delivered or refused, in turn.
func (r turnRace) queue(t *testing.T) {
	s := r.d.s
	for i, p := range r.plans {
		var e QueueEntry
		var queued bool
		if err := s.Store.Read(context.Background(), func(tx *Tx) error {
			h := Final(tx.item(r.d.repo.ID)).Holder
			if e, queued = tx.QueueEntry(p.acc.ID); queued && (h == nil || h.Pending() || h.Task != e.Task || h.Request != e.Request) {
				t.Errorf("%s is queued while the turn is %+v", e.Task, h)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
		if !queued {
			continue
		}
		to := e
		to.CheckedAt = s.now()
		if _, err := s.QueueStep(QueueStep{From: e, To: &to}); err != nil {
			t.Error(err)
		}
		// The task may have given the turn up since the read, as while a merge
		// call is in flight: its late result must not end another's turn.
		if i < 2 {
			_ = s.RecordFinalRefused(e.Task, e.Request, "check test is not green", "", Parts{})
		} else {
			_ = s.RecordDelivered(e.Task, e.Request, e.Head, sha('7'), nil)
		}
	}
}

// history is every offer, grant, merge result and release, in order.
func (r turnRace) history(t *testing.T) []Update {
	t.Helper()
	var all []Update
	for _, p := range r.plans {
		granted, released := kinds(t, r.d.s, p.acc.ID, KindFinalTurn), kinds(t, r.d.s, p.acc.ID, KindFinalReleased)
		if len(granted) != 1 || len(released) != 1 {
			t.Fatalf("%s was granted the turn %d times and released it %d times", p.acc.ID, len(granted), len(released))
		}
		if _, queued := p.queueEntry(t, p.acc.ID); queued {
			t.Fatalf("%s is still queued", p.acc.ID)
		}
		all = slices.Concat(all, granted, released, kinds(t, r.d.s, p.acc.ID, KindFinalOffer),
			kinds(t, r.d.s, p.acc.ID, MergeRefused), kinds(t, r.d.s, p.acc.ID, MergeMerged))
	}
	slices.SortFunc(all, func(a, b Update) int { return a.ID - b.ID })
	return all
}

// wantOneHolderThroughout replays the history.
func (r turnRace) wantOneHolderThroughout(t *testing.T) {
	t.Helper()
	holder, results, released := "", 0, map[string]bool{}
	for _, u := range r.history(t) {
		mine := holder == u.Item
		switch u.Kind {
		case KindFinalOffer, KindFinalTurn:
			if holder != "" && !mine {
				t.Fatalf("%s for %s while %s had the turn", u.Kind, u.Item, holder)
			}
			holder = u.Item
		case KindFinalReleased:
			if !mine {
				t.Fatalf("%s released the turn while %q had it", u.Item, holder)
			}
			holder, released[u.Item] = "", true
		default:
			results++
			if !mine && !released[u.Item] {
				t.Fatalf("%s for %s, which never had the turn", u.Kind, u.Item)
			}
		}
	}
	if f := r.d.item(t, r.d.repo.ID).Final; f != nil || results < 2 {
		t.Fatalf("a turn was left behind: %+v, after %d merge results", f, results)
	}
}
