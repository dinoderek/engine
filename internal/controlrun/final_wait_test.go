package controlrun

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// The holder integrates its sync while two plans wait for its turn, across
// passes and a restart, in every recovery mode: the waiters' slots run
// unrelated work, the holder keeps its own, no wait is a stall, and the
// unrelated session's stall and question still show.
func TestFinalisationWaitersLendTheirCapacityAndNeverStall(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Advise, recovery.Auto} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			r := newContention(t, mode)
			r.requestSync(r.holder, r.acc, r.o.change(r.o.main, "main.txt", "x\n", "main"))
			r.idle(r.acc)
			r.g.unreachable = true
			asking, stalling := r.lends()
			r.execute(r.worker(asking), control.Request{Op: "ask", ID: asking.ID, Body: "Which index?"})
			r.idle(asking)
			r.idle(stalling)
			for i := range 4 {
				if i == 2 {
					r.restart()
				}
				r.pass(4 * time.Minute)
				r.wantUse("while the holder integrates", 3, 0)
				r.wantCalm("while the holder integrates", r.acc, r.first, r.second)
			}
			if w := r.attempt(r.first); w.Wait.Reason != control.WaitFinalTurn || !w.WaitingSince.IsZero() || w.IdleSince.IsZero() {
				t.Fatalf("the waiter's clocks: waits on %+v since %v, idle since %v", w.Wait, w.WaitingSince, w.IdleSince)
			}
			r.wantTrouble(mode, asking, stalling)
			r.g.unreachable = false
			clear(r.woke)
			r.pass(time.Minute)
			if r.woke[windowOf(r.acc)] != 1 || r.delivery.holder() != r.acc.ID {
				t.Fatalf("the holder was not woken on a full host: %v", r.woke)
			}
			r.wantUse("once the holder is woken", 3, 0)
			r.wantCalm("once the holder is woken", r.acc, r.first, r.second)
		})
	}
}

// lends starts unrelated work in the two waiters' slots, and no more, while
// the holder integrates.
func (r *contention) lends() (one, two control.Item) {
	r.t.Helper()
	one, two = r.plan1(""), r.plan1("")
	unplaced := r.plan1("")
	r.pass(time.Minute)
	r.pass(time.Minute)
	if r.attempt(one).ID == "" || r.attempt(two).ID == "" || r.attempt(unplaced).ID != "" {
		r.t.Fatalf("dispatched %q, %q and %q beside the holder, want the first two", r.attempt(one).ID, r.attempt(two).ID, r.attempt(unplaced).ID)
	}
	r.wantUse("with the lent slots used", 3, 0)
	if w := r.attempt(r.acc).Wait; w.Reason != control.WaitIntegration {
		r.t.Fatalf("the holder waits on %+v", w)
	}
	return one, two
}

// wantTrouble fails unless asking's question and stalling's stall show, and
// recovery took up nothing but that stall.
func (r *contention) wantTrouble(mode recovery.Mode, asking, stalling control.Item) {
	r.t.Helper()
	if got := entriesOf(r.stuck(), asking.ID); !slices.Equal(got, []string{control.StuckQuestion}) {
		r.t.Fatalf("the unrelated question is stuck for %q", got)
	}
	incidents, diagnoses := incidentsOf(r.t, r.c, recovery.Session), r.host.diagnoses.Load()
	if mode == recovery.Legacy {
		if got := entriesOf(r.stuck(), stalling.ID); !slices.Equal(got, []string{control.StuckWaiting}) || len(incidents) != 0 || diagnoses != 0 {
			r.t.Fatalf("legacy: the unrelated stall is stuck for %q, with %d diagnoses", got, diagnoses)
		}
		return
	}
	if len(incidents) != 1 || incidents[0].Target != stalling.ID || diagnoses == 0 {
		r.t.Fatalf("%d diagnoses, incidents %+v: want the unrelated stall's alone", diagnoses, incidents)
	}
}

// wakeCause is something a waiter must hear.
type wakeCause struct {
	cause func(r *contention)
	kind  string
	// waits is whether it still waits for the turn once told.
	waits bool
	// offered is whether it hears nothing until it has a slot: the turn is
	// not even offered before.
	offered bool
}

var wakeCauses = map[string]wakeCause{
	"a late grant": {cause: func(r *contention) {
		r.execute(r.holder, control.Request{Op: "final-release", ID: r.acc.ID, Body: "red"})
	}, kind: control.KindFinalOffer, offered: true},
	"unsolicited mail": {cause: func(r *contention) {
		execute(r.t, r.c.Service, control.Request{Op: "say", ID: r.first.ID, Body: "Mind the docs"})
	}, kind: "say", waits: true},
	"a lost place": {cause: func(r *contention) {
		mutate(r.t, r.c.Service.Store, func(tx *control.Tx) error {
			repo, _ := tx.Item(r.plan.Repo)
			final := *repo.Final
			ask := final.Waiting[0].Asked
			final.Waiting = final.Waiting[1:]
			repo.Final = &final
			tx.PutItem(repo)
			tx.AppendUpdate(coordinatorActor, control.Request{ID: r.first.ID, ReplyTo: ask}, control.KindFinalReleased, "Not granted.", r.now)
			return nil
		})
	}, kind: control.KindFinalReleased},
}

// Whatever a waiter must hear, it is charged for first: a late grant, mail it
// did not ask for and the loss of its place all wait for a slot, a heavy
// waiter for a heavy one, and none of those waits is a stall.
func TestAParkedWaiterIsChargedBeforeItIsWoken(t *testing.T) {
	t.Parallel()
	for name, c := range wakeCauses {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.wakesOnceHeavyFrees(c)
			// Before a read can show the turn its wake starts, it stays charged.
			r.pass(time.Minute)
			r.wantUse("just after the wake", 2, 1)
			r.busy(r.first)
			r.pass(4 * time.Minute)
			r.wantUse("at work", 2, 1)
			r.idle(r.first)
			r.pass(time.Minute)
			if waits := r.attempt(r.first).Wait.Reason == control.WaitFinalTurn; waits != c.waits || r.woke[windowOf(r.first)] != 1 {
				t.Fatalf("idle again, it waits %v, want %v; woken %v", waits, c.waits, r.woke)
			}
			if c.waits {
				r.wantUse("parked again", 1, 0)
				return
			}
			r.wantUse("idle with nothing to wait for", 2, 1)
			for range 4 {
				r.pass(4 * time.Minute)
			}
			if got := incidentsOf(t, r.c, recovery.Session); len(got) != 1 || got[0].Target != r.first.ID {
				t.Fatalf("its own stall, once it could act, went unseen: %+v", got)
			}
		})
	}
}

// lendsHeavy fills the waiters' slots with unrelated work, one heavy.
func (r *contention) lendsHeavy() (heavy, light control.Item) {
	r.t.Helper()
	heavy, light = r.plan1(""), r.plan1("")
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.run(heavy).Record.Heavy = true
	clear(r.woke)
	return heavy, light
}

// wakesOnceHeavyFrees has c happen while other work fills the host: the heavy
// waiter is woken once, and only when the heavy slot frees.
func (r *contention) wakesOnceHeavyFrees(c wakeCause) {
	r.t.Helper()
	heavy, light := r.lendsHeavy()
	c.cause(r)
	for range 4 {
		r.pass(4 * time.Minute)
		r.wantUse("on a full host", 3, 1)
	}
	want := control.WaitCapacity
	if c.offered {
		want = control.WaitFinalTurn
	}
	if w := r.attempt(r.first).Wait; len(r.woke) != 0 || w.Reason != want {
		r.t.Fatalf("woken %v on a full host, waiting on %+v", r.woke, w)
	}
	r.wantCalm("while it waits for capacity", r.first)
	setState(r.t, r.c, light.ID, "done")
	r.closes(light)
	r.pass(time.Minute)
	if len(r.woke) != 0 {
		r.t.Fatalf("a heavy waiter was woken with no heavy slot: %v", r.woke)
	}
	r.wantUse("with one slot free", 2, 1)
	setState(r.t, r.c, heavy.ID, "done")
	r.closes(heavy)
	r.pass(time.Minute)
	if !maps.Equal(r.woke, map[string]int{windowOf(r.first): 1}) {
		r.t.Fatalf("woken %v, want the waiter once", r.woke)
	}
	at := r.attempt(r.first)
	if u, ok := lastUpdate(r.t, r.c, r.first.ID, c.kind); !ok || at.Seen < u.ID || at.Wait.Reason != "" || !at.WaitingSince.Equal(r.now) {
		r.t.Fatalf("after its %s: seen %d, waits on %+v since %v", c.kind, at.Seen, at.Wait, at.WaitingSince)
	}
}

// Only an idle session that nothing but engine holds gives up its capacity
// and its stall clock.
func TestOnlyAVerifiedFinalisationWaitIsParked(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.pass(time.Minute)
	r.wantUse("with both parked", 1, 0)
	ask, _ := lastUpdate(t, r.c, r.first.ID, control.KindFinalAsk)
	w, run := sessionWindow(r.h, r.first), r.run(r.first)
	denied := func(at time.Time) func() { return func() { w.Denial = &hostops.Denial{At: at} } }
	for name, c := range map[string]struct {
		edit func()
		// kept is whether it keeps its capacity, and stalls whether a parked
		// one shows no wait, since only the operator can move it on.
		kept, stalls bool
	}{
		"nothing":               {edit: func() {}},
		"working":               {edit: func() { w.State = session.StateWorking }, kept: true},
		"a background job":      {edit: func() { w.State, w.Background = session.StateWorking, true }, kept: true},
		"unknown":               {edit: func() { w.State = "" }, kept: true},
		"at a dialog":           {edit: func() { w.Dialog = true }, kept: true},
		"at a limit":            {edit: func() { w.State = session.StateLimited }, kept: true},
		"waiting for a reset":   {edit: func() { w.ResetsAt = 8 }, kept: true},
		"another run":           {edit: func() { run.Record.RunID = "other" }, kept: true},
		"another window":        {edit: func() { w.ID = "@other" }, kept: true},
		"signed out":            {edit: func() { r.h.status.SignedOut = []string{"claude"} }, stalls: true},
		"denied since it asked": {edit: denied(ask.At.Add(time.Second)), stalls: true},
		"denied, then asked":    {edit: denied(ask.At.Add(-time.Second))},
	} {
		window, record := *w, *run
		c.edit()
		f := capacity(t, r.c)
		_, parked := f.Parked[r.attempt(r.first).ID]
		waits := f.Waits[r.attempt(r.first).ID].Reason != ""
		if parked == c.kept || waits != (!c.kept && !c.stalls) {
			t.Errorf("%s: parked %v, waits %v; want kept %v, stalls %v", name, parked, waits, c.kept, c.stalls)
		}
		*w, *run, r.h.status.SignedOut = window, record, nil
	}
	r.h.status.RunsError = "unread"
	if f := capacity(t, r.c); len(f.Parked) != 0 || len(f.Waits) != 0 {
		t.Errorf("an unread host's sessions are parked: %v", f.Parked)
	}
}

// A free slot is not enough where the harness is at its cap: the waiter is
// woken only once a session of the harness ends.
func TestAParkedWaiterIsNotWokenOverItsHarnessCap(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	claude := r.c.Config.Harnesses["claude"]
	claude.MaxSessions = 2
	r.c.Config.Harnesses["claude"] = claude
	other := r.plan1("")
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.wantUse("at the cap", 2, 0)
	clear(r.woke)
	execute(t, r.c.Service, control.Request{Op: "say", ID: r.second.ID, Body: "Mind the docs"})
	r.pass(time.Minute)
	if w := r.attempt(r.second).Wait; len(r.woke) != 0 || w.Reason != control.WaitCapacity {
		t.Fatalf("woken %v at the harness's cap, waiting on %+v", r.woke, w)
	}
	r.wantUse("still at the cap", 2, 0)
	setState(t, r.c, other.ID, "done")
	r.closes(other)
	r.pass(time.Minute)
	if !maps.Equal(r.woke, map[string]int{windowOf(r.second): 1}) {
		t.Fatalf("woken %v under the cap, want the waiter once", r.woke)
	}
	r.wantUse("once it is woken", 2, 0)
}

// The turn's holder keeps its slot only while its sync integrates: on its
// final merge request it is parked as any merge waiter is.
func TestAHolderIsParkedOnItsFinalMerge(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.g.mergeReply = &hostops.Merged{Outcome: hostops.MergePending, Code: hostops.CodePendingChecks, Reason: "pending"}
	r.deliver(r.holder, gate)
	r.idle(r.acc)
	r.pass(time.Minute) // delivers its grant
	r.pass(time.Minute)
	if w := r.attempt(r.acc).Wait; w.Reason != control.WaitMerge || r.delivery.holder() != r.acc.ID {
		t.Fatalf("the holder waits on %+v, the turn held by %q", w, r.delivery.holder())
	}
	r.wantUse("while its merge waits", 0, 0)
}

// Trouble only the operator can end shows as a stall, yet earns no slot: what
// the waiter must hear still waits for one.
func TestABlockedWaiterStallsButIsNotWokenOnALentSlot(t *testing.T) {
	t.Parallel()
	for name, block := range map[string]func(r *contention){
		"signed out": func(r *contention) { r.h.status.SignedOut = []string{"claude"} },
		"denied": func(r *contention) {
			sessionWindow(r.h, r.first).Denial = &hostops.Denial{At: r.attempt(r.first).IdleSince, Tool: "Bash", Decision: "denied"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newContention(t, recovery.Auto)
			r.lendsHeavy()
			wakeCauses["a late grant"].cause(r)
			r.pass(time.Minute)
			block(r)
			for range 4 {
				r.pass(4 * time.Minute)
				r.wantUse("blocked on a full host", 3, 1)
			}
			if at := r.attempt(r.first); len(r.woke) != 0 || at.Wait != (control.EngineWait{}) || at.WaitingSince.IsZero() {
				t.Fatalf("woken %v, waits on %+v since %v", r.woke, at.Wait, at.WaitingSince)
			}
			i := slices.IndexFunc(incidentsOf(t, r.c, recovery.Session), func(inc control.Incident) bool { return inc.Target == r.first.ID })
			if i < 0 || incidentsOf(t, r.c, recovery.Session)[i].State != control.IncidentEscalated {
				t.Fatalf("the blocked waiter's trouble is hidden: %+v", incidentsOf(t, r.c, recovery.Session))
			}
		})
	}
}

// A denial the waiter worked past, an hour before it went idle, costs it
// neither its parking nor a stall.
func TestADenialAWaiterWorkedPastIsNoStall(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.busy(r.first)
	sessionWindow(r.h, r.first).Denial = &hostops.Denial{At: r.now.Add(time.Second), Tool: "Bash", Decision: "denied"}
	for range 15 {
		r.pass(4 * time.Minute)
	}
	r.idle(r.first)
	for range 4 {
		r.pass(4 * time.Minute)
	}
	r.wantUse("idle again", 1, 0)
	r.wantCalm("idle again", r.first)
}

// An outage restarts the session's clocks, not its denial: the waiter still
// goes to the operator as denied, with no diagnosis.
func TestADeniedWaiterIsStillDeniedAfterAnOutage(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.pass(time.Minute)
	w := sessionWindow(r.h, r.first)
	w.Denial, w.LastActivity = &hostops.Denial{At: r.now, Tool: "Bash", Decision: "denied"}, r.now.Unix()
	r.pass(30 * time.Minute)
	for range 4 {
		r.pass(4 * time.Minute)
	}
	got := incidentsOf(t, r.c, recovery.Session)
	i := slices.IndexFunc(got, func(inc control.Incident) bool { return inc.Target == r.first.ID })
	if i < 0 || !strings.Contains(got[i].Escalation, "denied permission") || len(got[i].Rounds) != 0 {
		t.Fatalf("the denied waiter's incident after an outage: %+v", got)
	}
}

// A stall found before the wait was verified ends with it: its incident
// closes by the usual rule, and a denial inside the wait is told.
func TestAnEngineWaitSettlesAStaleStallButHidesNoDenial(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	sessionWindow(r.h, r.first).Denial = &hostops.Denial{At: r.now, Tool: "Bash", Decision: "denied"}
	for range 4 {
		r.pass(4 * time.Minute)
	}
	got := incidentsOf(t, r.c, recovery.Session)
	if len(got) != 1 || got[0].State != control.IncidentEscalated || !strings.Contains(got[0].Escalation, "denied permission") {
		t.Fatalf("a denied waiter's incident %+v", got)
	}
	if got := entriesOf(r.stuck(), r.first.ID); !slices.Contains(got, control.StuckRecovery) {
		t.Fatalf("a denied waiter is stuck for %q", got)
	}
	sessionWindow(r.h, r.first).Denial = nil
	clear(r.woke)
	r.pass(4 * time.Minute)
	if got = incidentsOf(t, r.c, recovery.Session); len(got) != 1 || got[0].State != control.IncidentClosed || !strings.Contains(got[0].Reason, "no longer observed") {
		t.Fatalf("the stale incident %+v", got)
	}
	if got := entriesOf(r.stuck(), r.first.ID); len(got) != 0 {
		t.Fatalf("a verified wait is stuck for %q", got)
	}
	if n := len(operatorNotices(t, r.c, r.first.ID)); n != 1 || r.woke[windowOf(r.first)] != 1 {
		t.Fatalf("%d operator notices, woken %v: want the denial's alone", n, r.woke)
	}
}

func (r *contention) stuck() []control.Stuck { return stuckNow(r.t, r.c) }

// entriesOf are the reasons item id is stuck for in entries.
func entriesOf(entries []control.Stuck, id string) []string {
	var out []string
	for _, s := range entries {
		if s.Item == id {
			out = append(out, s.Reason)
		}
	}
	return out
}

// A wake that keeps failing hides nothing: the clock starts when a slot is
// first reserved for it, and the stall shows.
func TestAWaiterThatCannotBeWokenStalls(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.pass(time.Minute)
	tried := 0
	r.c.Wake = func(reconcile.Session, string) error { tried++; return errors.New("tmux refused") }
	execute(t, r.c.Service, control.Request{Op: "say", ID: r.first.ID, Body: "Mind the docs"})
	started := r.now.Add(time.Minute)
	for range 4 {
		r.pass(4 * time.Minute)
	}
	if tried != 4 {
		t.Fatalf("%d wakes tried, want one a pass", tried)
	}
	if at := r.attempt(r.first); at.Wait.Reason != "" || at.WaitingSince.IsZero() || at.WaitingSince.Before(started) {
		t.Fatalf("waits on %+v since %v", at.Wait, at.WaitingSince)
	}
	if got := incidentsOf(t, r.c, recovery.Session); len(got) != 1 || got[0].Target != r.first.ID {
		t.Fatalf("a waiter that cannot be woken shows no stall: %+v", got)
	}
}

// After a server outage a parked waiter, whose request stands, is not typed
// into: it has no capacity to run on.
func TestAnOutageWakesNoParkedWaiter(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Auto)
	r.pass(time.Minute)
	clear(r.woke)
	r.idle(r.acc)
	r.pass(OutageGap + time.Minute)
	if len(r.woke) != 1 || r.woke[windowOf(r.acc)] == 0 {
		t.Fatalf("woken after the outage: %v, want the holder alone", r.woke)
	}
	r.wantUse("after the outage", 1, 0)
}
