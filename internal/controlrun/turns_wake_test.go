package controlrun

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// A try whose outcome is unknown, as after a crash between the keys and the
// record, starts nothing: engine waits for the session's prompt, looks, and
// sends the wake again, once.
func TestAnUncertainWakeIsReadBeforeItIsSentAgain(t *testing.T) {
	t.Parallel()
	for name, works := range map[string]bool{"at work": true, "at its prompt": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			typed, again := r.failsWakes(errors.New("connection lost"))
			r.frees()
			r.pass(time.Minute)
			r.c.Rewake = func(reconcile.Session, string, func(string) error) error { *again++; return nil }
			r.restart()
			if works {
				r.busy(r.first)
				r.pass(time.Minute)
				r.wantFree("while it works")
				if *again != 0 {
					t.Fatalf("looked %d times while it works", *again)
				}
				r.idle(r.first)
			}
			r.pass(time.Minute)
			r.wantTurn("at its prompt", r.first)
			r.pass(3 * time.Minute)
			if *typed != 1 || *again != 1 {
				t.Fatalf("typed %d times blind and %d after a look, want 1 and 1", *typed, *again)
			}
		})
	}
}

// A session that stops qualifying after a failed wake is not woken with its
// turn, though a wake would now go through: the offer goes back, holding no
// merge, until it can run again.
func TestARetryStartsNoTurnForASessionThatCannotRun(t *testing.T) {
	t.Parallel()
	for name, block := range map[string]func(r *contention) (heal func()){
		"signed out": func(r *contention) func() {
			r.h.status.SignedOut = []string{"claude"}
			return func() { r.h.status.SignedOut = nil }
		},
		"usage limit": func(r *contention) func() {
			reset := r.now.Add(time.Hour)
			r.limits(reset)
			return func() { r.now = reset.Add(reconcile.ResumeDelay) }
		},
		"denied": func(r *contention) func() {
			w := sessionWindow(r.h, r.first)
			w.Denial = &hostops.Denial{At: r.now, Tool: "Bash", Decision: "denied"}
			return func() { w.Denial = nil }
		},
		"no slot": func(r *contention) func() {
			r.h.status.HeavySlots = 0
			return func() { r.h.status.HeavySlots = 1 }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.failsWakes(errors.New("ssh refused"))
			r.frees()
			r.pass(time.Minute)
			if h := r.turn().Holder; h == nil || !h.Pending() {
				t.Fatalf("no offer: %+v", h)
			}
			r.c.Wake = func(s reconcile.Session, _ string) error { r.woke[s.Name]++; return nil }
			r.c.Rewake = func(s reconcile.Session, _ string, _ func(string) error) error { r.woke[s.Name]++; return nil }
			clear(r.woke)
			heal := block(r)
			for range 3 {
				r.pass(time.Minute)
				r.wantFree("while it cannot run")
			}
			heal()
			r.pass(time.Minute)
			r.wantTurn("once it can", r.first)
		})
	}
}

// holds runs 80 passes of 30 seconds and counts those whose merge step finds
// merges held, and the most in a row. One pass in every finds first at work:
// all of it, or with within only its first read.
func (r *contention) holds(every int, within bool) (held, longest int) {
	r.t.Helper()
	run := 0
	for i := 1; i <= 80; i++ {
		r.now = r.now.Add(30 * time.Second)
		if err := r.c.Service.SweepFinalTurns(nil); err != nil {
			r.t.Fatal(err)
		}
		if r.turn().Holder == nil {
			run = 0
		} else {
			held, run = held+1, run+1
		}
		longest = max(longest, run)
		if i%every == 0 {
			r.busy(r.first)
			if err := r.c.settleTurns(r.c.fleet(r.c.Config, r.c.Host)); err != nil {
				r.t.Fatal(err)
			}
		}
		if within {
			r.idle(r.first)
		}
		r.pass(0)
		r.idle(r.first)
	}
	return held, longest
}

// While its wake keeps failing, a session that is at work now and then wins its
// offers no more time: merges run as much as if it had stayed at its prompt.
func TestInterruptionsDoNotProlongAFailingOffersHold(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		every  int
		within bool // one pass: a read shows it at work, the next does not
	}{
		"never": {every: 1000}, "every other pass": {every: 2}, "now and then": {every: 6}, "rarely": {every: 19},
		"within a pass": {every: 10, within: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.failsWakes(errors.New("tmux refused"))
			r.frees()
			r.pass(30 * time.Second)
			held, longest := r.holds(c.every, c.within)
			if held > 42 || longest > 20 {
				t.Fatalf("held merges on %d of 80 passes, %d in a row", held, longest)
			}
		})
	}
}

// Nor does a server that comes and goes prolong it: its time away counts
// neither as a hold nor as time in which merges ran.
func TestOutagesDoNotProlongAFailingOffersHold(t *testing.T) {
	t.Parallel()
	const step = 30 * time.Second
	for name, every := range map[string]int{"once": 1000, "within each offer": 18, "at each return": 20} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.failsWakes(errors.New("tmux refused"))
			r.frees()
			r.pass(step)
			free, longest, run := 0, 0, 0
			for i := 1; i <= 80; i++ {
				if i == 18 || i%every == 0 {
					r.pass(OutageGap + step)
				} else {
					r.pass(step)
				}
				if run++; r.turn().Holder == nil {
					free, run = free+1, 0
				}
				longest = max(longest, run)
			}
			if free < 35 || longest > 21 {
				t.Fatalf("merges ran after %d of 80 passes and were held for %d in a row", free, longest)
			}
		})
	}
}

// What the session does for other reasons while its wake is failing is no sign
// that the wake arrived: its turn starts, whole, only once it is told.
func TestOtherWorkAfterAFailedWakeStartsNoTurn(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(r *contention){
		"its background job ends": func(r *contention) {
			w := sessionWindow(r.h, r.first)
			w.State, w.Background = session.StateWorking, false
			r.execute(r.firstW, control.Request{Op: "say", ID: r.first.ID, Body: "The job ended"})
			r.pass(time.Minute)
			r.idle(r.first)
		},
		"the server was away": func(r *contention) { r.now = r.now.Add(OutageGap) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			w := sessionWindow(r.h, r.first)
			w.State, w.Background = session.StateWorking, true
			r.failsWakes(errors.New("ssh refused"))
			var sent []string
			r.frees()
			r.pass(time.Minute)
			if h := r.turn().Holder; h == nil || !h.Pending() || h.Task != r.first.ID {
				t.Fatalf("the offer %+v", h)
			}
			act(r)
			r.pass(time.Minute)
			if h := r.turn().Holder; h != nil && !h.Pending() {
				t.Fatalf("the turn started untold: %+v", h)
			}
			r.c.Rewake = func(s reconcile.Session, text string, _ func(string) error) error {
				if s.Name == windowOf(r.first) {
					sent = append(sent, text)
				}
				return nil
			}
			r.pass(time.Minute)
			r.wantTurn("once told", r.first)
			if len(sent) == 0 || !strings.Contains(sent[0], "engine updates "+r.first.ID) {
				t.Fatalf("sent %q, want the turn's wake first", sent)
			}
			r.wantCalm("throughout", r.first)
		})
	}
}

// Text of somebody else's in the input box is never sent and never taken for
// the wake: the turn stays unstarted, and once the box is free the wake goes
// out.
func TestAnotherDraftInTheBoxStartsNoTurn(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.failsWakes(errors.New("connection lost"))
	r.frees()
	r.pass(time.Minute)
	r.failsWakes(session.ErrUnsent)
	r.pass(time.Minute)
	if h := r.turn().Holder; h == nil || !h.Pending() || !r.attempt(r.first).Unsure {
		t.Fatalf("with a draft in the box: %+v", h)
	}
	// The operator sends the draft: that is no sign of the wake.
	r.busy(r.first)
	r.pass(time.Minute)
	r.wantFree("while it works on the draft")
	r.idle(r.first)
	r.c.Rewake = func(s reconcile.Session, _ string, _ func(string) error) error { r.woke[s.Name]++; return nil }
	r.pass(time.Minute)
	r.wantTurn("once the box is free", r.first)
	if r.woke[windowOf(r.first)] != 1 || r.attempt(r.first).Unsure {
		t.Fatalf("woken %v, unsure %v", r.woke, r.attempt(r.first).Unsure)
	}
}
