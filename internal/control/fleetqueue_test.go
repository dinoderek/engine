package control

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// queueWorld is a store with one repository and a running plan p2 on it, for
// the fleet queue's tests to fill.
type queueWorld struct {
	t    *testing.T
	s    Service
	now  time.Time
	pass StatusPass
}

func newQueueWorld(t *testing.T) *queueWorld {
	t.Helper()
	w := &queueWorld{t: t, s: service(t)}
	w.now = w.s.now()
	w.s.Now = func() time.Time { return w.now }
	w.s.StatusPass = func() StatusPass { return w.pass }
	w.edit(func(tx *Tx) {
		tx.PutItem(Item{ID: "r1", Kind: "repo", Slug: "owner/demo"})
		tx.PutItem(Item{ID: "p2", Kind: "plan", Repo: "r1", State: "planned", Coordinating: true, ApprovedVersion: 1})
	})
	return w
}

func (w *queueWorld) edit(fn func(*Tx)) { w.t.Helper(); edit(w.t, w.s.Store, fn) }

func (w *queueWorld) read(host string) FleetQueue {
	w.t.Helper()
	got := call(w.t, w.s, op, Request{Op: OpFleetQueue, ID: host}).FleetQueue
	if got == nil {
		w.t.Fatal("no fleet queue")
	}
	return *got
}

// onSlot puts task id of plan p2 on host, in state, with attempt "a"+id.
func onSlot(tx *Tx, id, host, state string, now time.Time) Attempt {
	at := Attempt{ID: "a" + id[1:], Item: id, Host: host, Harness: "demo", State: "running", Started: now.Add(-time.Hour)}
	tx.PutItem(Item{ID: id, Kind: "task", Plan: "p2", Repo: "r1", State: state, Attempt: at.ID, Title: "Task " + id, PR: "https://github.com/owner/demo/pull/" + id[1:]})
	tx.PutAttempt(at)
	return at
}

func find[T any](t *testing.T, rows []T, what string, match func(T) bool) T {
	t.Helper()
	i := slices.IndexFunc(rows, match)
	if i < 0 {
		t.Fatalf("no row %s in %+v", what, rows)
	}
	return rows[i]
}

func queueRow(t *testing.T, rows []QueueWork, id string) QueueWork {
	t.Helper()
	return find(t, rows, id, func(r QueueWork) bool { return r.ID == id })
}

// Before the first pass nothing is known of any host, which is not the same as
// an empty fleet, while the records are known to be empty.
func TestAColdFleetQueueTellsUnknownFromEmpty(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.s.StatusPass = nil
	editItem(t, w.s.Store, "p2", func(p *Item) { p.Coordinating = false })
	got := w.read("")
	if got.Pass.State != QueueUnread || got.Tests != QueueUnavailable {
		t.Fatalf("pass %+v, tests %q", got.Pass, got.Tests)
	}
	text, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{"harnesses", "hosts", "sessions", "turns", "merges", "integrations", "ready", "blocked"} {
		if !strings.Contains(string(text), `"`+list+`":[]`) {
			t.Errorf("%s is not an empty list in %s", list, text)
		}
	}
	// The history names the host, and so does a session on another; neither has
	// a capacity to show. A host nobody named cannot be denied yet.
	if err := w.s.SawSlots([]SlotUse{{Host: "mac", Slots: 3}}); err != nil {
		t.Fatal(err)
	}
	editItem(t, w.s.Store, "p2", func(p *Item) { p.Coordinating = true })
	w.edit(func(tx *Tx) {
		onSlot(tx, "t10", "devbox", "running", w.now)
		tx.PutItem(Item{ID: "t11", Kind: "task", Plan: "p2", Repo: "r1", State: "todo"})
	})
	got = w.read("")
	if len(got.Hosts) != 2 || got.Hosts[0].Name != "devbox" || got.Hosts[1].Name != "mac" || got.Hosts[0].State != QueueUnread || got.Hosts[1].Capacity != nil {
		t.Fatalf("hosts %+v", got.Hosts)
	}
	if len(got.Ready) != 1 || got.Ready[0].Assessed || got.Ready[0].Why == "" {
		t.Fatalf("ready before a pass: %+v", got.Ready)
	}
	if h := w.read("elsewhere").Hosts; len(h) != 1 || h[0].State != QueueUnread {
		t.Fatalf("a host asked for before a pass: %+v", h)
	}
	w.pass.Fleet.At = w.now
	w.s.StatusPass = func() StatusPass { return w.pass }
	reject(t, w.s, op, Request{Op: OpFleetQueue, ID: "elsewhere"}, 404)
	reject(t, w.s, Actor{Name: "w", Role: "coordinator"}, Request{Op: OpFleetQueue}, 403)
}

func TestTheFleetQueueRefusesASession(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	reject(t, w.s, w.worker, Request{Op: OpFleetQueue}, 403)
	reject(t, w.s, w.planner, Request{Op: OpFleetQueue}, 403)
}

// A host that no longer answers keeps what it last showed, dated, and a pass
// that is old makes every host's part stale.
func TestTheFleetQueueKeepsOldEvidenceAndDatesIt(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	seen := w.now.Add(-time.Minute)
	capacity := HostCapacity{Slots: 3, Running: 1, Reserved: 1, Lent: 1, Parked: 2}
	w.pass = StatusPass{Fleet: HostStatus{At: seen, Hosts: []HostRow{{Name: "mac", SignedOut: []string{"demo"}, Unready: "no directory", RunsError: "bad"}, {Name: "down", Unreachable: "ssh: timed out"}}},
		Launch:   map[string]StatusLaunch{"mac": {Unlaunchable: map[string]string{"demo": "missing"}}},
		Uses:     []SlotUse{{Host: "mac", Limited: []string{"demo"}}},
		Capacity: PassCapacity{Harnesses: []HarnessUse{{Harness: "demo", Running: 3, Cap: 4, Held: 1}}},
		Seen:     map[string]HostSeen{"mac": {At: seen, Capacity: capacity}, "down": {At: seen.Add(-time.Hour), Capacity: capacity}}}
	w.edit(func(tx *Tx) {
		tx.PutHost("mac", HostRecord{Paused: true, Upgrade: &UpgradeHold{}, Quiet: &QuietHold{Until: w.now.Add(time.Hour)}})
		tx.PutHost("down", HostRecord{Paused: true, PauseSubscriptionsOnly: true})
	})
	got := w.read("")
	down, mac := got.Hosts[0], got.Hosts[1]
	if got.Pass.State != QueueFresh || mac.State != QueueFresh || *mac.Capacity != capacity || len(got.Harnesses) != 1 {
		t.Fatalf("fresh: %+v %+v", got.Pass, mac)
	}
	if len(mac.Constraints) != 8 {
		t.Fatalf("constraints %q", mac.Constraints)
	}
	if down.State != QueueUnreachable || down.Capacity == nil || !down.Read.Equal(seen.Add(-time.Hour)) || !slices.Contains(down.Constraints, "unreachable: ssh: timed out") {
		t.Fatalf("unreachable: %+v", down)
	}
	w.now = w.now.Add(PassFresh)
	if got = w.read("mac"); got.Pass.State != QueueStale || len(got.Hosts) != 1 || got.Hosts[0].State != QueueStale || got.Hosts[0].Capacity == nil {
		t.Fatalf("stale: %+v %+v", got.Pass, got.Hosts)
	}
	w.pass.Idle = true
	if got = w.read(""); got.Pass.State != QueueStale {
		t.Fatalf("a plan started since an idle pass: %+v", got.Pass)
	}
	editItem(t, w.s.Store, "p2", func(p *Item) { p.Coordinating = false })
	if got = w.read(""); got.Pass.State != QueueIdle || len(got.Hosts) != 2 {
		t.Fatalf("idle: %+v", got.Pass)
	}
}

func TestTheFleetQueueShowsSessionsLoansAndChecks(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.pass = StatusPass{Fleet: HostStatus{At: w.now}, Capacity: PassCapacity{Waking: map[string]bool{"a14": true}}}
	w.edit(func(tx *Tx) {
		put := func(id, state string, change func(*Attempt)) {
			at := onSlot(tx, id, "mac", state, w.now)
			change(&at)
			tx.PutAttempt(at)
		}
		put("t10", "in-review", func(at *Attempt) { at.Parked, at.CI.Borrower = true, "a11" })
		put("t11", "running", func(at *Attempt) { at.Loan = Loan{From: "a10", Recall: true} })
		put("t12", "in-review", func(at *Attempt) { at.CI.Borrower = "a13" })
		put("t13", "running", func(at *Attempt) { at.Loan.From = "a12" })
		put("t14", "running", func(at *Attempt) { at.Loan.Resume = 9 })
		put("t15", "running", func(at *Attempt) { at.State = "dispatching" })
		put("t16", "running", func(at *Attempt) { at.Seen, at.Wait = 1, EngineWait{Reason: WaitCapacity, Message: 5} })
	})
	want := []struct{ slot, loan, with, wait string }{{SlotParked, LoanRecalling, "t11", ""}, {SlotBorrowed, LoanRecalled, "t10", ""},
		{SlotHeld, LoanLent, "t13", ""}, {SlotBorrowed, LoanBorrowing, "t12", ""}, {SlotReserved, LoanYielded, "", ""}, {SlotStarting, "", "", ""}, {SlotHeld, "", "", WaitCapacity}}
	got := w.read("").Sessions
	if len(got) != len(want) {
		t.Fatalf("sessions %+v", got)
	}
	for i, s := range got {
		loan := QueueLoan{}
		if s.Loan != nil {
			loan = *s.Loan
		}
		if s.Slot != want[i].slot || loan.State != want[i].loan || loan.With != want[i].with || s.Wait != want[i].wait || s.Tests != nil || s.Repo != "owner/demo" {
			t.Errorf("%s: %+v, loan %+v; want %+v", s.ID, s, loan, want[i])
		}
	}
	if n := len(w.read("mac").Sessions); n != len(want) {
		t.Errorf("%d sessions on the host", n)
	}
}

// The checks a holder waits for are running only while an observation is
// fresh.
func TestTheFleetQueueDatesAFinalPRsChecks(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	if err := d.s.Started(a.Attempt, "@1", "", "branch"); err != nil {
		t.Fatal(err)
	}
	storeWrite(t, d.s, func(tx *Tx) {
		e, _ := tx.QueueEntry(d.acc.ID)
		tx.QueueCI(e, true, d.s.now())
	})
	since := d.s.now()
	state := func() string {
		t.Helper()
		rows := call(t, d.s, op, Request{Op: OpFleetQueue}).FleetQueue.Sessions
		s := find(t, rows, d.acc.ID, func(s QueueSession) bool { return s.ID == d.acc.ID })
		if s.Checks == nil || s.Checks.PR != finalPR {
			t.Fatalf("checks %+v", s.Checks)
		}
		if s.Checks.Head != sha('c') || !s.Checks.Since.Equal(since) {
			t.Fatalf("checks at %s since %s, want %s since %s", s.Checks.Head, s.Checks.Since, sha('c'), since)
		}
		return s.Checks.State
	}
	if got := state(); got != checksRunning {
		t.Fatalf("fresh checks are %s", got)
	}
	again := func() {
		storeWrite(t, d.s, func(tx *Tx) {
			e, _ := tx.QueueEntry(d.acc.ID)
			tx.QueueCI(e, true, d.s.now())
		})
	}
	d.after(time.Minute)
	again()
	if got := state(); got != checksRunning {
		t.Fatalf("checks seen again are %s", got)
	}
	// A wait stored without a start gets one when it is next seen.
	editAttempt(t, d.s.Store, a.Attempt, func(at *Attempt) { at.CI.Since = time.Time{} })
	d.after(time.Minute)
	again()
	since = d.s.now()
	if got := state(); got != checksRunning {
		t.Fatalf("checks first dated now are %s", got)
	}
	// After a gap nobody knows that they ran all along.
	d.after(PassFresh + time.Minute)
	again()
	since = d.s.now()
	if got := state(); got != checksRunning {
		t.Fatalf("checks seen after a gap are %s", got)
	}
	d.after(PassFresh + time.Minute)
	if got := state(); got != checksUnproven {
		t.Fatalf("old checks are %s", got)
	}
	editAttempt(t, d.s.Store, a.Attempt, func(at *Attempt) { at.CI.Ready = 1 })
	if got := state(); got != checksEnded {
		t.Fatalf("answered checks are %s", got)
	}
	// Checks of a head the plan has left say nothing of the one it is at.
	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Integration.Tip = sha('d') })
	rows := call(t, d.s, op, Request{Op: OpFleetQueue}).FleetQueue.Sessions
	if s := find(t, rows, d.acc.ID, func(s QueueSession) bool { return s.ID == d.acc.ID }); s.Checks != nil {
		t.Fatalf("checks of an old head: %+v", s.Checks)
	}
}

func TestTheFleetQueueOrdersTurnsWithTheirClocks(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	at := func(d time.Duration) time.Time { return w.now.Add(d) }
	turn := func(id, host string, change func(*FinalTurn)) FinalTurn {
		out := FinalTurn{Host: host, Task: id, Plan: "p2", Attempt: "a" + id[1:], Asked: Number(id)}
		change(&out)
		return out
	}
	held := func(left time.Duration) func(*FinalTurn) {
		return func(f *FinalTurn) { f.Granted, f.Deadline = at(-time.Hour), at(left) }
	}
	offered := func(f *FinalTurn) { f.Handoff = Handoff{Offer: 7, Failure: "tmux"} }
	set := func(f Finalisation) {
		w.edit(func(tx *Tx) {
			for i := 10; i < 16; i++ {
				onSlot(tx, fmt.Sprintf("t%d", i), "mac", "running", w.now)
			}
			owner := tx.attempt("a10")
			owner.CI.Borrower = "a15"
			tx.PutAttempt(owner)
			repo := tx.item("r1")
			repo.Final = &f
			tx.PutItem(repo)
		})
	}
	paused := turn("t10", "mac", func(f *FinalTurn) { held(30 * time.Minute)(f); f.Paused = at(-10 * time.Minute) })
	other := turn("t11", "devbox", held(5*time.Minute+time.Second))
	back := turn("t12", "mac", func(f *FinalTurn) { f.Remaining = 20 * time.Minute })
	set(Finalisation{Holder: &paused, Others: []FinalTurn{other}, Waiting: []FinalTurn{back, turn("t13", "mac", func(*FinalTurn) {}), turn("t14", "pi", func(f *FinalTurn) { f.Handoff.Again = at(time.Minute) })}})
	got := w.read("").Turns
	type row struct {
		id, host, state string
		place           int
		left            int64
	}
	want := []row{{"t11", "devbox", TurnHeld, 0, 301}, {"t10", "mac", TurnPaused, 0, 2400}, {"t12", "mac", TurnWaiting, 1, 1200}, {"t13", "mac", TurnWaiting, 2, -1}, {"t14", "pi", TurnWaiting, 1, -1}}
	for i, r := range got {
		left := int64(-1)
		if r.Remaining != nil {
			left = *r.Remaining
		}
		if g := (row{r.ID, r.Host, r.State, r.Place, left}); i >= len(want) || g != want[i] {
			t.Errorf("turn %d is %+v", i, g)
		}
	}
	if len(got) != len(want) || !strings.Contains(got[1].Why, "t15") || got[2].Why != "behind demo-t10" || got[3].Why != "behind demo-t12" || !strings.Contains(got[4].Why, "offered again") {
		t.Fatalf("turns %+v", got)
	}
	if on := w.read("mac"); len(on.Turns) != 3 || len(on.Hosts) != 1 {
		t.Fatalf("the turns of one host: %+v", on.Turns)
	}
	for name, c := range map[string]struct {
		change func(*FinalTurn)
		state  string
	}{"offered": {offered, TurnOffered}, "overdue": {held(-time.Minute), TurnOverdue},
		"kept": {func(f *FinalTurn) { held(-time.Minute)(f); f.Kept = true }, TurnKept}} {
		h := turn("t10", "mac", c.change)
		set(Finalisation{Holder: &h})
		if r := w.read("").Turns[0]; r.State != c.state || r.Why == "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	set(Finalisation{Waiting: []FinalTurn{turn("t10", "mac", func(*FinalTurn) {}), turn("t11", "pi", func(*FinalTurn) {})}})
	editAttempt(t, w.s.Store, "a10", func(at *Attempt) { at.Parked = true })
	if r := w.read("").Turns; !strings.Contains(r[0].Why, "waits for a slot") || !strings.Contains(r[1].Why, "prompt") {
		t.Errorf("first in line: %+v", r)
	}
}
