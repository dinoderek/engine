package controlrun

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

func readFleetQueue(t *testing.T, c *Coordinator) *control.FleetQueue {
	t.Helper()
	c.Service.StatusPass = c.Board.StatusPass
	out, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: control.OpFleetQueue})
	if err != nil {
		t.Fatal(err)
	}
	return out.FleetQueue
}

// slotsAre fails unless the queue's one host has these slots and they add up.
func slotsAre(t *testing.T, q *control.FleetQueue, want control.HostCapacity) {
	t.Helper()
	if len(q.Hosts) != 1 || q.Hosts[0].Capacity == nil {
		t.Fatalf("hosts %+v", q.Hosts)
	}
	c := *q.Hosts[0].Capacity
	if c != want {
		t.Fatalf("capacity %+v, want %+v", c, want)
	}
	if c.Running+c.Reserved+c.Lent+c.Free != c.Slots {
		t.Fatalf("slots counted twice, or not at all: %+v", c)
	}
}

func queued(t *testing.T, q *control.FleetQueue, id string) control.QueueSession {
	t.Helper()
	for _, s := range q.Sessions {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("%s has no session in %+v", id, q.Sessions)
	return control.QueueSession{}
}

// A slot lent, recalled and returned is counted once at every step, and both
// sessions say where it is.
func TestTheFleetQueueFollowsALentSlot(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.pass(time.Minute)
	q := readFleetQueue(t, r.c)
	if got := *q.Hosts[0].Capacity; got.Lent != 1 || got.Running+got.Reserved != 0 {
		t.Fatalf("while lent: %+v", got)
	}
	owner, borrower := queued(t, q, r.acc.ID), queued(t, q, r.borrower.ID)
	if owner.Slot != control.SlotParked || owner.Loan == nil || owner.Loan.State != control.LoanLent || owner.Loan.With != r.borrower.ID || owner.Checks == nil {
		t.Fatalf("the lender %+v", owner)
	}
	if borrower.Slot != control.SlotBorrowed || borrower.Loan == nil || borrower.Loan.State != control.LoanBorrowing || borrower.Loan.With != r.acc.ID {
		t.Fatalf("the borrower %+v", borrower)
	}
	r.ci.pending = false
	r.pass(time.Minute)
	r.pass(time.Minute)
	q = readFleetQueue(t, r.c)
	if l := queued(t, q, r.acc.ID).Loan; l == nil || l.State != control.LoanRecalling {
		t.Fatalf("a recalled loan %+v", l)
	}
	if turn := q.Turns[0]; turn.ID != r.acc.ID || turn.State != control.TurnPaused || turn.Remaining == nil || turn.Paused.IsZero() {
		t.Fatalf("the turn of a recalled lender %+v", turn)
	}
	left := *q.Turns[0].Remaining
	r.now = r.now.Add(time.Minute)
	if again := readFleetQueue(t, r.c).Turns[0]; *again.Remaining != left {
		t.Fatalf("a paused clock ran from %d to %d", left, *again.Remaining)
	}
}

// Reads ask no host and start nothing, a host that stops answering keeps its
// last capacity with its time, and a restarted server says it knows nothing.
func TestTheFleetQueueOnlyReadsWhatPassesSaw(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	c.Board = &HostBoard{}
	now := fixtureTime()
	c.Service.Now = func() time.Time { return now }
	if q := readFleetQueue(t, c); q.Pass.State != control.QueueUnread || len(q.Ready)+len(q.Blocked) == 0 {
		t.Fatalf("before a pass: %+v", q)
	}
	h.status.Slots, h.status.FreeSlots = 1, 0
	h.status.Windows = []hostops.Window{{Name: "other", ID: "@9", Alive: true, State: session.StateWorking}}
	h.status.Runs = []hostops.Run{{Name: "other", Record: session.Record{Name: "other", RunID: "other", Harness: "claude"}}}
	pass(t, c)
	pass(t, c)
	q := readFleetQueue(t, c)
	slotsAre(t, q, control.HostCapacity{Slots: 1, Running: 1})
	if len(q.Ready) != 1 || q.Ready[0].ID != task.ID || !q.Ready[0].Assessed || len(q.Ready[0].Hosts) != 1 || !q.Ready[0].Hosts[0].Compatible || !strings.Contains(q.Ready[0].Hosts[0].Reason, "no free slot") {
		t.Fatalf("ready %+v", q.Ready)
	}
	if len(q.Harnesses) == 0 || q.Harnesses[0].Running+q.Harnesses[len(q.Harnesses)-1].Running == 0 {
		t.Fatalf("harnesses %+v", q.Harnesses)
	}
	launched, seen := len(h.launches), q.Hosts[0].Read
	h.status.FreeSlots = 1
	for range 3 {
		readFleetQueue(t, c)
	}
	if len(h.launches) != launched || !readFleetQueue(t, c).Pass.Read.Equal(q.Pass.Read) {
		t.Fatal("a read started work or read a host")
	}
	h.outage = true
	now = now.Add(time.Minute)
	pass(t, c)
	q = readFleetQueue(t, c)
	if got := q.Hosts[0]; got.State != control.QueueUnreachable || got.Capacity == nil || !got.Read.Equal(seen) || got.Capacity.Running != 1 {
		t.Fatalf("unreachable: %+v", got)
	}
	execute(t, c.Service, control.Request{Op: "stop", ID: plan.ID})
	pass(t, c)
	if q = readFleetQueue(t, c); q.Pass.State != control.QueueIdle || len(q.Hosts) != 1 {
		t.Fatalf("idle: %+v", q.Pass)
	}
	c.Board = &HostBoard{}
	if q = readFleetQueue(t, c); q.Pass.State != control.QueueUnread || len(q.Hosts) != 1 || q.Hosts[0].Capacity != nil || q.Pass.Ran.IsZero() {
		t.Fatalf("after a restart: %+v, hosts %+v", q.Pass, q.Hosts)
	}
}

// A slot reserved for a session being woken is neither free nor running.
func TestTheFleetQueueCountsAReservedWake(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.ci.pending = false
	r.pass(time.Minute)
	r.checkpoint("yield")
	r.idle(r.borrower)
	wake := r.c.Wake
	r.c.Wake = func(reconcile.Session, string) error { return errors.New("the pane is gone") }
	r.pass(time.Minute)
	q := readFleetQueue(t, r.c)
	c := *q.Hosts[0].Capacity
	if queued(t, q, r.acc.ID).Slot != control.SlotReserved || c.Reserved != 1 || c.Lent != 0 {
		t.Fatalf("capacity %+v, session %+v", c, queued(t, q, r.acc.ID))
	}
	if l := queued(t, q, r.borrower.ID); l.Slot != control.SlotParked || l.Loan == nil || l.Loan.State != control.LoanYielded || l.Loan.With != r.acc.ID {
		t.Fatalf("the borrower that yielded %+v", l)
	}
	r.c.Wake = wake
	r.pass(time.Minute)
	q = readFleetQueue(t, r.c)
	if c = *q.Hosts[0].Capacity; queued(t, q, r.acc.ID).Slot != control.SlotHeld || c.Running+c.Reserved != 1 {
		t.Fatalf("woken: capacity %+v, session %+v", c, queued(t, q, r.acc.ID))
	}
}

// The pass that lends a slot charges it once, even with a slot to spare that
// the harness's cap keeps the borrower from.
func TestTheFleetQueueCountsALoanOnceInThePassThatMakesIt(t *testing.T) {
	t.Parallel()
	for name, slots := range map[string]int{"full host": 1, "harness at its cap": 5} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := waitingCI(t)
			execute(t, r.c.Service, control.Request{Op: "stop", ID: r.item(r.other.ID).Plan})
			r.pass(time.Minute)
			r.h.status.Checkpoints, r.h.status.Slots = true, slots
			r.cap(1)
			for _, when := range []string{"lending", "next"} {
				r.pass(time.Minute)
				q := readFleetQueue(t, r.c)
				c := *q.Hosts[0].Capacity
				if r.attempt(r.borrower).Loan.From == "" || c.Lent != 1 || c.Running != 0 || c.Reserved != 0 || c.Free != slots-1 || c.HeavyBusy != 0 {
					t.Fatalf("%s pass: loan %+v, capacity %+v", when, r.attempt(r.borrower).Loan, c)
				}
				if len(q.Harnesses) != 1 || q.Harnesses[0].Running != 1 || q.Harnesses[0].Cap != 1 {
					t.Fatalf("%s pass: harnesses %+v", when, q.Harnesses)
				}
			}
		})
	}
}

// Busy slots that a host cannot attribute are never shown as reserved.
func TestTheFleetQueueSaysWhenItCannotSplitAHostsSlots(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := setup(t)
	c.Board = &HostBoard{}
	h.status.Slots, h.status.FreeSlots, h.status.RunsError = 3, 0, "bad run.json"
	h.status.Windows = []hostops.Window{{Name: "x", ID: "@9", Alive: true, State: session.StateWorking}}
	pass(t, c)
	q := readFleetQueue(t, c)
	slotsAre(t, q, control.HostCapacity{Slots: 3, Running: 3, Unsplit: true})
	if len(q.Hosts[0].Constraints) == 0 || !strings.Contains(q.Hosts[0].Constraints[0], "unknown") {
		t.Fatalf("constraints %q", q.Hosts[0].Constraints)
	}
}

// A task whose old window is still open is blocked by it, not ready.
func TestTheFleetQueueBlocksATaskThatPassesHoldBack(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	c.Board = &HostBoard{}
	h.status.Slots, h.status.FreeSlots = 3, 2
	h.status.Windows = []hostops.Window{{Name: windowOf(task), ID: "@9", Alive: true, State: session.StateWorking}}
	pass(t, c)
	pass(t, c)
	q := readFleetQueue(t, c)
	if len(h.launches) != 0 || len(q.Ready) != 0 || len(q.Blocked) != 1 || q.Blocked[0].ID != task.ID || !strings.Contains(q.Blocked[0].Causes[0].Text, "still open") {
		t.Fatalf("launches %d, ready %+v, blocked %+v", len(h.launches), q.Ready, q.Blocked)
	}
}

// A session that dies with its merge queued leaves a task to start again, which
// is listed with what the pass said of it, and a refresh that nobody works on.
func TestTheFleetQueueListsAQueuedTaskWhoseSessionDied(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{control.QueueRefresh, control.QueueWaiting} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			c, h, repo, _, task := setup(t)
			c.Board = &HostBoard{}
			now := fixtureTime()
			c.Service.Now = func() time.Time { return now }
			pass(t, c)
			pass(t, c)
			claim(t, c, task)
			mutate(t, c.Service.Store, func(tx *control.Tx) error {
				it, _ := tx.Item(task.ID)
				it.State = "in-review"
				tx.PutItem(it)
				tx.PutQueueEntry(control.QueueEntry{Task: task.ID, Repo: repo.ID, Seq: 1, Request: 1, Phase: phase, TurnAt: now, CheckedAt: now, Reason: "behind"})
				return nil
			})
			h.status.Windows, h.status.FreeSlots = nil, 0
			for range 3 {
				now = now.Add(30 * time.Second)
				pass(t, c)
			}
			q := readFleetQueue(t, c)
			if len(q.Sessions) != 0 || len(q.Ready) != 1 || q.Ready[0].ID != task.ID || !q.Ready[0].Assessed || !strings.Contains(q.Ready[0].Why, "no free slot") {
				t.Fatalf("sessions %+v, ready %+v, blocked %+v", q.Sessions, q.Ready, q.Blocked)
			}
			m := q.Merges[0]
			if m.State == control.WorkRefreshing || phase == control.QueueRefresh && (m.State != control.WorkRefreshWait || m.Deadline.IsZero()) {
				t.Fatalf("merge %+v", m)
			}
			board := c.Board.pass
			board.Waits, board.HeldBack = nil, []control.StatusWait{{ID: task.ID, Version: board.Waits[0].Version, Reason: "recovery holds its next start"}}
			c.Board.pass = board
			if q = readFleetQueue(t, c); len(q.Ready) != 0 || len(q.Blocked) != 1 || q.Blocked[0].Causes[0].Text != "recovery holds its next start" {
				t.Fatalf("held back: ready %+v, blocked %+v", q.Ready, q.Blocked)
			}
		})
	}
}

// What a later turn of a pass said of a task replaces an earlier turn's hold.
func TestAPlacedTaskIsNotPublishedAsHeldBack(t *testing.T) {
	t.Parallel()
	b, w := &HostBoard{}, func(id, why string) reconcile.Waiting {
		return reconcile.Waiting{Want: reconcile.Want{ID: id}, Reason: why}
	}
	b.publish([]control.SlotUse{}, &reconcile.Fleet{}, []reconcile.Waiting{w("t1", "no free slot")}, []reconcile.Waiting{w("t1", "old window"), w("t2", "held")}, control.PassCapacity{})
	if p := b.StatusPass(); len(p.Waits) != 1 || len(p.HeldBack) != 1 || p.HeldBack[0].ID != "t2" {
		t.Fatalf("published %+v and %+v", p.Waits, p.HeldBack)
	}
}

// Read from inside the host's call: the first one made on an approval follows
// none, and the one after an answer was lost asks what became of it.
func TestTheFleetQueueTellsACoordinatorsReadback(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	b.c.Board = &HostBoard{}
	var during []control.QueueWork
	b.m.reply = func(hostops.MergeRequest) (hostops.Merged, error) {
		during = append(during, readFleetQueue(t, b.c).Merges...)
		return hostops.Merged{}, errors.New("the connection dropped")
	}
	b.request()
	b.approve()
	b.passes(1)
	mutate(t, b.c.Service.Store, func(tx *control.Tx) error {
		e, _ := tx.QueueEntry(b.task.ID)
		if e.PendingApproval == 0 {
			t.Errorf("no approval is reserved: %+v", e)
		}
		e.Failures, e.FailSince, e.CheckedAt = 0, time.Time{}, time.Time{}
		tx.PutQueueEntry(e)
		return nil
	})
	b.passes(1)
	if len(during) != 2 || during[0].State != control.WorkCalling || during[0].Unsettled || during[1].State != control.WorkCalling || !during[1].Unsettled {
		t.Fatalf("during the calls %+v", during)
	}
}

// An answer to a question whose session died makes the task ready again, as
// the pass has it.
func TestTheFleetQueueFollowsAnAnswerToADeadSession(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	c.Board = &HostBoard{}
	now := fixtureTime()
	c.Service.Now = func() time.Time { return now }
	passes := func(n int) {
		for range n {
			now = now.Add(30 * time.Second)
			pass(t, c)
		}
	}
	passes(2)
	claim(t, c, task)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Items[task.ID].Attempt
	out, err := c.Service.Execute(control.Actor{Name: at, Role: "worker", Attempt: at}, control.Request{Op: "ask", ID: task.ID, Body: "Which tint?", Key: control.Secret()})
	if err != nil {
		t.Fatal(err)
	}
	h.status.Windows, h.status.FreeSlots = nil, 0
	passes(3)
	if q := readFleetQueue(t, c); len(q.Ready) != 0 || len(q.Blocked) != 1 || !q.Blocked[0].Causes[0].Operator {
		t.Fatalf("asked: ready %+v, blocked %+v", q.Ready, q.Blocked)
	}
	if _, err = c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "resolve", ReplyTo: out.Updates[0].ID, Body: "Blue", Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
	passes(2)
	if q := readFleetQueue(t, c); len(q.Ready) != 1 || q.Ready[0].ID != task.ID || !q.Ready[0].Assessed || len(q.Blocked) != 0 {
		t.Fatalf("answered: ready %+v, blocked %+v", q.Ready, q.Blocked)
	}
}

// Passes carry a session's gates from its host to the queue, keep an
// unreachable host's as old evidence, and forget them once they are gone.
func TestTheFleetQueueCarriesGatesFromTheHost(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.pass(time.Minute)
	run := r.attempt(r.borrower).RunID
	at := slices.IndexFunc(r.h.status.Runs, func(o hostops.Run) bool { return o.Record.RunID == run })
	if run == "" || at < 0 {
		t.Fatalf("no run %q in %+v", run, r.h.status.Runs)
	}
	if q := readFleetQueue(t, r.c); q.Tests != control.QueueUnavailable || q.Hosts[0].Tests != control.TestsUnsupported {
		t.Fatalf("an old host: %q, %+v", q.Tests, q.Hosts)
	}
	gate := session.TestStage{ID: "g", Source: "dev", Stage: "full", Lanes: []string{"unit"}, State: session.StageRunning, Started: r.now, LastSeen: r.now.Add(time.Minute)}
	r.h.status.TestStages, r.h.status.Runs[at].Tests = true, []session.TestStage{gate}
	r.pass(time.Minute)
	q := readFleetQueue(t, r.c)
	want := control.QueueTesting{State: control.TestRunning, Stage: "full", Lanes: []string{"unit"}, Source: "dev", Started: gate.Started, LastSeen: gate.LastSeen, Elapsed: 60}
	if got := queued(t, q, r.borrower.ID).Tests; q.Tests != control.TestsReported || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("%q, gates %+v, want %+v", q.Tests, got, want)
	}
	if got := queued(t, q, r.acc.ID).Tests; got != nil {
		t.Fatalf("another session has the gate: %+v", got)
	}
	r.h.outage = true
	r.pass(time.Minute)
	if got := queued(t, readFleetQueue(t, r.c), r.borrower.ID).Tests; len(got) != 1 || got[0].State != control.TestStale || got[0].Elapsed != 60 {
		t.Fatalf("on a host that does not answer: %+v", got)
	}
	r.h.outage, r.h.status.Runs[at].Tests = false, nil
	r.pass(time.Minute)
	if got := queued(t, readFleetQueue(t, r.c), r.borrower.ID).Tests; got != nil {
		t.Fatalf("once gone: %+v", got)
	}
}
