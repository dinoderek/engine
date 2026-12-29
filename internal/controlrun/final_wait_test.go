package controlrun

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// contended is a host that counts the diagnoses it is asked for.
type contended struct {
	*gitHost
	diagnoses atomic.Int32
}

func (h *contended) Diagnose(hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	h.diagnoses.Add(1)
	return hostops.Diagnosis{}, nil
}

// contention is a delivery whose acceptance task holds its repository's
// finalisation turn on a host with three slots, one of them heavy, while the
// acceptance tasks first, a heavy one, and second of two other plans wait for
// it. Every recovery class is registered.
type contention struct {
	*delivery
	host                  *contended
	now                   time.Time
	first, second         control.Item
	holder, firstW, nextW control.Actor
	// woke are the sessions typed into, by window name.
	woke map[string]int
}

func newContention(t *testing.T, mode recovery.Mode) *contention {
	t.Helper()
	d, _, _ := integratedDelivery(t, false)
	r := &contention{delivery: d, host: &contended{gitHost: d.g}, now: d.c.now(), woke: map[string]int{}}
	d.c.Service.Now = func() time.Time { return r.now }
	d.c.Client = func(hosts.Host) remote.Client { return r.host }
	d.c.Service.Hosts = readHosts(d.c, "devbox")
	d.c.Wake = func(s reconcile.Session, _ string) error { r.woke[s.Name]++; return nil }
	d.c.Board = &HostBoard{}
	claude := d.c.Config.Harnesses["claude"]
	claude.MaxSessions = 3
	d.c.Config.Harnesses["claude"] = claude
	d.h.status.Slots, d.h.status.HeavySlots = 3, 1
	everyClass(d.c, mode)
	r.first, r.second = r.plan1(control.DeliveryPlan), r.plan1(control.DeliveryPlan)
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.run(r.first).Record.Heavy = true
	r.holder, r.firstW, r.nextW = d.worker(d.acc), d.worker(r.first), d.worker(r.second)
	d.takeTurn(r.holder)
	d.execute(r.firstW, control.Request{Op: "final-turn", ID: r.first.ID})
	d.execute(r.nextW, control.Request{Op: "final-turn", ID: r.second.ID})
	// One waiter is in review already: both states wait alike.
	d.execute(r.nextW, control.Request{Op: "state", ID: r.second.ID, Version: d.item(r.second.ID).Version, State: "in-review"})
	r.idle(r.first)
	r.idle(r.second)
	return r
}

// plan1 is the one task of a new running plan in delivery.
func (r *contention) plan1(delivery string) control.Item {
	r.t.Helper()
	s, repo := r.c.Service, r.plan.Repo
	plan := execute(r.t, s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Other", Repo: repo, Body: "Requirements", Delivery: delivery}})
	task := execute(r.t, s, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Other task", Repo: repo, Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	plan = execute(r.t, s, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	execute(r.t, s, control.Request{Op: "run", ID: plan.ID, Version: plan.Version})
	return task
}

func (r *contention) pass(d time.Duration) {
	r.t.Helper()
	r.now = r.now.Add(d)
	pass(r.t, r.c)
	r.c.state().wg.Wait()
}

func (r *contention) run(task control.Item) *hostops.Run {
	i := slices.IndexFunc(r.h.status.Runs, func(run hostops.Run) bool { return run.Name == windowOf(task) })
	return &r.h.status.Runs[i]
}

func (r *contention) idle(task control.Item) { sessionWindow(r.h, task).State = session.StateWaiting }
func (r *contention) busy(task control.Item) { sessionWindow(r.h, task).State = session.StateWorking }

// closes ends task's window, as its release does, freeing its slot.
func (r *contention) closes(task control.Item) {
	r.h.status.Windows = slices.DeleteFunc(r.h.status.Windows, func(w hostops.Window) bool { return w.Name == windowOf(task) })
}

func (r *contention) attempt(task control.Item) control.Attempt {
	r.t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		r.t.Fatal(err)
	}
	return st.Attempts[st.Items[task.ID].Attempt]
}

// wantUse fails unless every count of the host agrees that busy sessions,
// heavy of them heavy, hold its three slots and its one heavy one.
func (r *contention) wantUse(when string, busy, heavy int) {
	r.t.Helper()
	f := capacity(r.t, r.c)
	h, row := f.Hosts[0], r.c.Board.Status().Hosts[0]
	freeHeavy := min(1-heavy, 3-busy)
	if h.FreeSlots != 3-busy || h.FreeHeavySlots != freeHeavy || h.Heavy != heavy || f.Running()["claude"] != busy ||
		h.Status.FreeSlots != h.FreeSlots || h.Status.FreeHeavySlots != h.FreeHeavySlots {
		r.t.Fatalf("%s: free %d and %d heavy, %d heavy held, running %v; want %d busy, %d heavy", when, h.FreeSlots, h.FreeHeavySlots, h.Heavy, f.Running(), busy, heavy)
	}
	if row.FreeSlots != 3-busy || row.FreeHeavySlots != freeHeavy {
		r.t.Fatalf("%s: the board shows %d free, %d heavy", when, row.FreeSlots, row.FreeHeavySlots)
	}
}

// wantCalm fails if waiting on engine cost any of tasks a stall, an incident,
// a diagnosis or a message to the operator.
func (r *contention) wantCalm(when string, tasks ...control.Item) {
	r.t.Helper()
	for _, inc := range slices.Concat(incidentsOf(r.t, r.c, recovery.Session), incidentsOf(r.t, r.c, recovery.Merge)) {
		if slices.ContainsFunc(tasks, func(task control.Item) bool { return task.ID == inc.Target }) {
			r.t.Fatalf("%s: incident %+v", when, inc)
		}
	}
	for _, s := range stuckNow(r.t, r.c) {
		if slices.ContainsFunc(tasks, func(task control.Item) bool { return task.ID == s.Item }) {
			r.t.Fatalf("%s: stuck %+v", when, s)
		}
	}
	for _, task := range tasks {
		if n := operatorNotices(r.t, r.c, task.ID); len(n) != 0 {
			r.t.Fatalf("%s: told the operator of %s: %+v", when, task.ID, n)
		}
	}
}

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
}

var wakeCauses = map[string]wakeCause{
	"a late grant": {cause: func(r *contention) {
		r.execute(r.holder, control.Request{Op: "final-release", ID: r.acc.ID, Body: "red"})
	}, kind: control.KindFinalTurn},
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

// wakesOnceHeavyFrees has c happen while other work fills the host: the heavy
// waiter is woken once, and only when the heavy slot frees.
func (r *contention) wakesOnceHeavyFrees(c wakeCause) {
	r.t.Helper()
	heavy, light := r.plan1(""), r.plan1("")
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.run(heavy).Record.Heavy = true
	clear(r.woke)
	c.cause(r)
	for range 4 {
		r.pass(4 * time.Minute)
		r.wantUse("on a full host", 3, 1)
	}
	if w := r.attempt(r.first).Wait; len(r.woke) != 0 || w.Reason != control.WaitCapacity {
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
	for name, c := range map[string]struct {
		edit func()
		kept bool
	}{
		"nothing":                     {edit: func() {}},
		"working":                     {edit: func() { w.State = session.StateWorking }, kept: true},
		"a background job":            {edit: func() { w.State, w.Background = session.StateWorking, true }, kept: true},
		"unknown":                     {edit: func() { w.State = "" }, kept: true},
		"at a dialog":                 {edit: func() { w.Dialog = true }, kept: true},
		"at a limit":                  {edit: func() { w.State = session.StateLimited }, kept: true},
		"waiting for a reset":         {edit: func() { w.ResetsAt = 8 }, kept: true},
		"another run":                 {edit: func() { run.Record.RunID = "other" }, kept: true},
		"another window":              {edit: func() { w.ID = "@other" }, kept: true},
		"signed out":                  {edit: func() { r.h.status.SignedOut = []string{"claude"} }, kept: true},
		"denied since it asked":       {edit: func() { w.Denial = &hostops.Denial{At: ask.At.Add(time.Second)} }, kept: true},
		"denied, then asked for more": {edit: func() { w.Denial = &hostops.Denial{At: ask.At.Add(-time.Second)} }},
	} {
		window, record := *w, *run
		c.edit()
		f := capacity(t, r.c)
		_, parked := f.Parked[r.attempt(r.first).ID]
		waits := f.Waits[r.attempt(r.first).ID].Reason != ""
		if parked == c.kept || waits == c.kept {
			t.Errorf("%s: parked %v, waits %v; want %v", name, parked, waits, !c.kept)
		}
		*w, *run, r.h.status.SignedOut = window, record, nil
	}
	r.h.status.RunsError = "unread"
	if f := capacity(t, r.c); len(f.Parked) != 0 || len(f.Waits) != 0 {
		t.Errorf("an unread host's sessions are parked: %v", f.Parked)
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
