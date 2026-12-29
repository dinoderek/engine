package controlrun

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// frees has the holder give up the turn.
func (r *contention) frees() {
	r.t.Helper()
	r.execute(r.holder, control.Request{Op: "final-release", ID: r.acc.ID, Body: "red"})
}

// turn is the repository's finalisation turn.
func (r *contention) turn() control.Finalisation {
	r.t.Helper()
	return control.Final(r.item(r.plan.Repo))
}

// wantFree fails unless no task holds or is offered the turn, first is first
// in line and other merges run.
func (r *contention) wantFree(when string) {
	r.t.Helper()
	f := r.turn()
	if f.Holder != nil || len(f.Waiting) == 0 || f.Waiting[0].Task != r.first.ID {
		r.t.Fatalf("%s: holder %+v, waiting %+v", when, f.Holder, f.Waiting)
	}
}

// wantTurn fails unless task holds the turn, from now for its whole window.
func (r *contention) wantTurn(when string, task control.Item) {
	r.t.Helper()
	h := r.turn().Holder
	if h == nil || h.Task != task.ID || h.Pending() || !h.Granted.Equal(r.now) || !h.Deadline.Equal(r.now.Add(control.FinalTurnWait)) {
		r.t.Fatalf("%s at %s: holder %+v, want %s from now", when, r.now, h, task.ID)
	}
	if n := len(r.updatesOf(task.ID, control.KindFinalTurn)); n != 1 {
		r.t.Fatalf("%s: %d grants", when, n)
	}
}

// A freed turn goes to nobody, and holds no merge, for as long as its first
// waiter has no slot it can run on, whichever kind is missing. A later waiter
// that could run does not pass it, and its window starts when it is woken.
func TestAFreedTurnWaitsForASlotItsNextHolderCanRunOn(t *testing.T) {
	t.Parallel()
	for name, fill := range map[string]func(r *contention) (free func()){
		"no slot": func(r *contention) func() {
			_, light := r.lendsHeavy()
			for i := range r.h.status.Runs {
				r.h.status.Runs[i].Record.Heavy = false
			}
			return func() { setState(r.t, r.c, light.ID, "done"); r.closes(light) }
		},
		"no heavy slot": func(r *contention) func() {
			heavy, light := r.lendsHeavy()
			setState(r.t, r.c, light.ID, "done")
			r.closes(light)
			return func() { setState(r.t, r.c, heavy.ID, "done"); r.closes(heavy) }
		},
		"its harness at the cap": func(r *contention) func() {
			limit := func(n int) {
				claude := r.c.Config.Harnesses["claude"]
				claude.MaxSessions = n
				r.c.Config.Harnesses["claude"] = claude
			}
			limit(1)
			return func() { limit(3) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			free := fill(r)
			r.frees()
			clear(r.woke)
			for i := range 40 {
				if i == 20 {
					r.restart()
				}
				r.pass(4 * time.Minute)
				r.wantFree("with no slot for it")
			}
			if len(r.woke) != 0 || len(r.updatesOf(r.first.ID, control.KindFinalOffer)) != 0 {
				t.Fatalf("woken %v with no slot", r.woke)
			}
			r.wantCalm("with no slot for it", r.first, r.second)
			free()
			r.pass(time.Minute)
			r.wantTurn("once a slot is free", r.first)
			r.pass(time.Minute)
			if !maps.Equal(r.woke, map[string]int{windowOf(r.first): 1}) {
				t.Fatalf("woken %v, want the first waiter once", r.woke)
			}
		})
	}
}

// The next holder's slot is taken for it before any fresh start's, in every
// plan's turn of the pass.
func TestTheNextHoldersSlotIsNotGivenAway(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.lendsHeavy()
	r.frees()
	r.pass(time.Minute)
	r.wantFree("on a full host")
	waiting := []control.Item{r.plan1(""), r.plan1("")}
	r.pass(time.Minute)
	// The host's one free slot is heavy too: the next holder can use it.
	r.closes(r.acc)
	for i := range r.h.status.Runs {
		if r.h.status.Runs[i].Name != windowOf(r.first) {
			r.h.status.Runs[i].Record.Heavy = false
		}
	}
	r.pass(time.Minute)
	r.wantTurn("with one slot free", r.first)
	for _, task := range waiting {
		if r.attempt(task).ID != "" {
			t.Fatalf("%s was started on the next holder's slot", task.ID)
		}
	}
}

// failsWakes has every wake of first fail, and returns how often each was
// typed and typed again.
func (r *contention) failsWakes(why error) (typed, again *int) {
	typed, again = new(int), new(int)
	r.c.Wake = func(s reconcile.Session, _ string) error {
		if s.Name != windowOf(r.first) {
			r.woke[s.Name]++
			return nil
		}
		*typed++
		return why
	}
	r.c.Rewake = func(_ reconcile.Session, text string, logged func(string) error) error {
		*again++
		if errors.Is(why, session.ErrUnsent) {
			return why // it touches nothing
		}
		return errors.Join(logged(text), why)
	}
	return typed, again
}

// An offer engine cannot deliver holds merges for ten minutes at most, spends
// none of the turn, keeps its place and reaches the operator once, as engine's
// own fault: no stall, no diagnosis. Once the wake works, all of it clears.
func TestAnUndeliverableTurnIsRetriedReturnedAndToldOnce(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	typed, again := r.failsWakes(errors.New("tmux refused"))
	r.frees()
	r.pass(time.Minute)
	offer := r.turn().Holder
	if offer == nil || !offer.Pending() || !offer.Deadline.IsZero() || *typed != 1 {
		t.Fatalf("the offer %+v after %d wakes", offer, *typed)
	}
	for range 4 {
		r.pass(2 * time.Minute)
		if h := r.turn().Holder; h == nil || h.Handoff.Offer != offer.Handoff.Offer || h.Handoff.Failure != "tmux refused" {
			t.Fatalf("a retry under another identity: %+v", h)
		}
		r.wantCalm("while it is retried", r.first, r.second)
	}
	if *typed != 1 || *again != 4 {
		t.Fatalf("typed %d times blind and %d after a look, want 1 and 4", *typed, *again)
	}
	r.pass(2 * time.Minute)
	r.wantFree("ten minutes on")
	if n := len(r.updatesOf(r.first.ID, control.KindFinalReturned)); n != 1 {
		t.Fatalf("taken back %d times", n)
	}
	for range 9 {
		r.pass(time.Minute)
		r.wantFree("between tries")
	}
	if got := entriesOf(r.stuck(), r.first.ID); !slices.Equal(got, []string{control.StuckBlocked}) {
		t.Fatalf("stuck for %q", got)
	}
	r.pass(time.Minute)
	if h := r.turn().Holder; h == nil || !h.Pending() || h.Handoff.Offer == offer.Handoff.Offer {
		t.Fatalf("not offered again: %+v", h)
	}
	r.pass(time.Minute)
	if *typed != 1 {
		t.Fatalf("typed %d times without a look, want the first alone", *typed)
	}
	notices := operatorNotices(t, r.c, r.first.ID)
	if len(notices) != 1 || !strings.Contains(notices[0].Body, "tmux refused") || r.host.diagnoses.Load() != 0 || len(incidentsOf(t, r.c, recovery.Session)) != 0 {
		t.Fatalf("%d diagnoses, notices %+v", r.host.diagnoses.Load(), notices)
	}
	r.c.Rewake = func(s reconcile.Session, _ string, _ func(string) error) error { r.woke[s.Name]++; return nil }
	r.pass(time.Minute)
	r.wantTurn("once the wake works", r.first)
	if got := entriesOf(r.stuck(), r.first.ID); len(got) != 0 || len(operatorNotices(t, r.c, r.first.ID)) != 1 {
		t.Fatalf("still stuck for %q", got)
	}
}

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
				if h := r.turn().Holder; h == nil || !h.Pending() || *again != 0 {
					t.Fatalf("while it works, after %d looks: %+v", *again, h)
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
// the wake: the turn stays unstarted, engine's try no longer counts as in
// doubt, and once the box is free the wake goes out.
func TestAnotherDraftInTheBoxStartsNoTurn(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.failsWakes(errors.New("connection lost"))
	r.frees()
	r.pass(time.Minute)
	r.failsWakes(session.ErrUnsent)
	r.pass(time.Minute)
	if h := r.turn().Holder; h == nil || !h.Pending() || !h.Handoff.Tried.IsZero() || !r.attempt(r.first).Unsure {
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

// Ten minutes count only while each read shows that the session could run:
// anything else on the pass that crosses them is no failure of engine's.
func TestTheReadThatCrossesTheBoundMustConfirmTheFailure(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		block func(r *contention)
		told  bool
	}{
		"confirmed":     {block: func(*contention) {}, told: true},
		"unread host":   {block: func(r *contention) { r.h.status.RunsError = "unread" }},
		"no heavy slot": {block: func(r *contention) { r.h.status.HeavySlots = 0 }},
		"signed out":    {block: func(r *contention) { r.h.status.SignedOut = []string{"claude"} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.failsWakes(errors.New("tmux refused"))
			r.frees()
			for range 10 { // the first of them starts the count
				r.pass(time.Minute)
			}
			failed := func() bool {
				return slices.ContainsFunc(operatorNotices(t, r.c, r.first.ID), func(u control.Update) bool { return strings.Contains(u.Body, "Engine cannot give") })
			}
			if failed() {
				t.Fatal("told early")
			}
			c.block(r)
			r.pass(time.Minute)
			if failed() != c.told || slices.Contains(entriesOf(r.stuck(), r.first.ID), control.StuckBlocked) != c.told {
				t.Fatalf("told %v, stuck for %q; want %v", failed(), entriesOf(r.stuck(), r.first.ID), c.told)
			}
		})
	}
}

// An offer holds only its own host's merges, and only while it stands.
func TestOnlyAStandingOfferHoldsMerges(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.failsWakes(errors.New("tmux refused"))
	held := func() (by map[string]string) {
		inTx(t, r.c.Service.Store, func(tx *control.Tx) {
			repo, _ := tx.Item(r.plan.Repo)
			by = reservedHosts(tx.FinalByHost(repo))
		})
		return by
	}
	r.frees()
	if got := held(); len(got) != 0 {
		t.Fatalf("a freed turn holds %v", got)
	}
	r.pass(time.Minute)
	if got := held(); !maps.Equal(got, map[string]string{"devbox": r.first.ID}) {
		t.Fatalf("the offer holds %v", got)
	}
	for range 5 {
		r.pass(2 * time.Minute)
	}
	if got := held(); len(got) != 0 {
		t.Fatalf("an offer taken back holds %v", got)
	}
}

// A host nobody can read, a usage limit and a session only the operator can
// move on are no failure of engine's, and hold no merge.
func TestATurnItsSessionCannotTakeIsNoFailure(t *testing.T) {
	t.Parallel()
	for name, block := range map[string]func(r *contention){
		"unread host": func(r *contention) { r.h.status.RunsError = "unread" },
		"usage limit": func(r *contention) {
			mutate(r.t, r.c.Service.Store, func(tx *control.Tx) error {
				at, _ := tx.Attempt(r.holder.Attempt)
				at.ID, at.State, at.Ended = "a900", "ended", r.now
				at.Limited, at.ResetsAt = true, r.now.Add(6*time.Hour).Unix()
				tx.PutAttempt(at)
				return nil
			})
		},
		"signed out": func(r *contention) { r.h.status.SignedOut = []string{"claude"} },
		"mid-turn":   func(r *contention) { r.busy(r.first) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.failsWakes(errors.New("tmux refused"))
			block(r)
			r.frees()
			for range 6 {
				r.pass(4 * time.Minute)
				r.wantFree("while it is blocked")
			}
			for _, n := range operatorNotices(t, r.c, r.first.ID) {
				if strings.Contains(n.Body, "Engine cannot give") {
					t.Fatalf("called engine's failure: %+v", n)
				}
			}
		})
	}
}

// An offer whose host stops answering goes back within its bound and counts
// nothing against engine.
func TestAnOfferOnAnUnreadHostGoesBack(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.failsWakes(errors.New("tmux refused"))
	r.frees()
	r.pass(time.Minute)
	r.h.status.RunsError = "unread"
	r.pass(4 * time.Minute)
	if h := r.turn().Holder; h == nil || !h.Pending() {
		t.Fatalf("one missed read ended the offer: %+v", h)
	}
	r.pass(4 * time.Minute)
	r.pass(4 * time.Minute)
	r.wantFree("past its bound")
	r.pass(4 * time.Minute)
	r.wantCalm("unread", r.first)
}

// An offer not yet typed ends as soon as its session cannot take it.
func TestAnUntypedOfferGoesBackWithItsSlot(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.frees()
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		if !tx.OfferTurn(r.first.ID, r.now) {
			t.Error("no offer")
		}
		return nil
	})
	r.h.status.HeavySlots = 0
	clear(r.woke)
	r.pass(time.Minute)
	r.wantFree("without a heavy slot")
	if len(r.woke) != 0 || len(r.updatesOf(r.first.ID, control.KindFinalReturned)) != 1 {
		t.Fatalf("woken %v", r.woke)
	}
	r.h.status.HeavySlots = 1
	r.pass(time.Minute)
	r.wantTurn("once it has its slot", r.first)
}

// Turns of two repositories on one host are independent, but share its slots:
// the older request is given the only one.
func TestTwoRepositoriesTurnsShareAHostsSlots(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		repo, _ := tx.Item(r.plan.Repo)
		other := repo
		other.ID = "r900"
		final := *repo.Final
		other.Final = &control.Finalisation{Waiting: slices.Clone(final.Waiting[1:])}
		final.Waiting = slices.Clone(final.Waiting[:1])
		repo.Final = &final
		tx.PutItem(repo)
		tx.PutItem(other)
		task, _ := tx.Item(r.second.ID)
		plan, _ := tx.Item(task.Plan)
		task.Repo, plan.Repo = other.ID, other.ID
		tx.PutItem(task)
		tx.PutItem(plan)
		return nil
	})
	r.h.status.Slots = 2 // one for the holder, one for either waiter
	r.frees()
	r.pass(time.Minute)
	r.wantTurn("with one slot for two", r.first)
	if f := control.Final(r.item("r900")); f.Holder != nil || len(f.Waiting) != 1 {
		t.Fatalf("the other repository's turn %+v", f)
	}
	r.h.status.Slots = 3
	r.pass(time.Minute)
	if f := control.Final(r.item("r900")); f.Holder == nil || f.Holder.Task != r.second.ID || f.Holder.Pending() {
		t.Fatalf("the other repository's turn %+v, with a slot free", f)
	}
}
