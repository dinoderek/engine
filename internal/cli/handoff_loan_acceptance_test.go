package cli

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// tests are what q shows of the local gates of task's session.
func (r *handoff) tests(q control.FleetQueue, task control.Item) []control.QueueTesting {
	r.t.Helper()
	at := slices.IndexFunc(q.Sessions, func(s control.QueueSession) bool { return s.ID == task.ID })
	if at < 0 {
		r.t.Fatalf("%s has no session in %+v", task.ID, q.Sessions)
	}
	return q.Sessions[at].Tests
}

// wantStages has g, the session of task, run a test, and fails unless every
// surface shows it while it runs, as lost once its runner goes quiet, and as old
// evidence while its host is not read. It leaves the test running.
func (r *handoff) wantStages(g *finalist, task control.Item, began time.Time) {
	r.t.Helper()
	g.gate(began, session.StageRunning, "unit")
	r.after(0, 1)
	if got := r.tests(r.queue(), task); len(got) != 1 || got[0].State != control.TestRunning || !slices.Equal(got[0].Lanes, []string{"unit"}) {
		r.t.Fatalf("the borrower's test: %+v", got)
	}
	r.after(time.Minute, 1)
	if got := r.tests(r.queue(), task); len(got) != 1 || got[0].State != session.StageLost {
		r.t.Fatalf("a test whose runner went quiet: %+v", got)
	}
	g.gate(began, session.StageRunning, "unit")
	r.after(0, 1)
	r.breaks("mac status", true)
	r.after(time.Minute, 1)
	q := r.queue()
	if got := r.tests(q, task); len(got) != 1 || got[0].State != control.TestStale || q.Hosts[1].State != control.QueueUnreachable {
		r.t.Fatalf("on a host that does not answer: %+v, %+v", got, q.Hosts)
	}
	r.breaks("mac status", false)
}

// holding is a full mac whose holder, in review, waits for GitHub: its session,
// its pull request and the two unrelated sessions beside it.
func (r *handoff) holding() (s *finalist, pr int, beside []control.Item) {
	r.t.Helper()
	a := r.plan("Ship reader", control.DeliveryPlan, "vm")
	beside = []control.Item{r.plan("Tidy logs", control.DeliveryTask, "vm"), r.plan("Tidy flags", control.DeliveryTask, "vm")}
	r.after(time.Minute, 3)
	s = r.at(a)
	s.change()
	r.after(time.Minute, 2)
	s.must("task", "final-turn", s.task)
	return s, s.review(), beside
}

// A holder that waits for GitHub's checks lends its slot to one new session,
// and has it back only once that session's test has ended and it says so. The
// wake that gives it back outlives a restart, is sent once, and costs the turn
// none of its time; then the borrower goes on where it was.
func TestAHolderLendsItsSlotWhileItsChecksRun(t *testing.T) {
	t.Parallel()
	r := newHandoff(t)
	s, pr, beside := r.holding()

	// A light session is no match for a heavy holder's slot, though this host
	// could run it: the holder keeps its slot.
	light := r.plan("Tidy docs", control.DeliveryTask)
	r.mustOperator("host", "pause", "box")
	s.waitForCI(pr)
	r.after(time.Minute, 4)
	q := r.wantSlots("with nothing safe to lend to", 3, 0, 0)
	if len(q.Ready) != 1 || q.Ready[0].ID != light.ID || s.attempt().Parked {
		t.Fatalf("ready %+v, the holder %+v", q.Ready, s.attempt())
	}

	guest, next := r.plan("Index pages", control.DeliveryTask, "vm"), r.plan("Index words", control.DeliveryTask, "vm")
	r.after(time.Minute, 3)
	r.wantSlots("once lent", 2, 1, 1)
	if r.get(next.ID).Attempt != "" {
		t.Fatal("one slot was lent twice")
	}
	g := r.at(guest)
	first := g.attempt()
	if got := g.checkpoint(); got != "continue" {
		t.Fatalf("the borrower's first checkpoint says %q", got)
	}

	began := r.clock.now()
	r.wantStages(g, guest, began)

	// The checks end while the test runs, which nothing interrupts.
	deadline := s.deadline()
	r.github.finish(pr, "test", "SUCCESS")
	r.clock.add(time.Minute)
	g.gate(began, session.StageRunning, "unit")
	clear(r.woken)
	r.after(0, 1)
	recalled := r.clock.now()
	for range 2 {
		r.clock.add(3 * time.Minute)
		g.gate(began, session.StageRunning, "unit")
		r.after(0, 1)
	}
	q = r.wantSlots("while the test runs on", 2, 1, 1)
	if got := q.Turns[0]; got.State != control.TurnPaused || got.Remaining == nil || len(r.woken) != 0 || !slices.Contains(r.hosts["mac"].tmux.live(), g.name) {
		t.Fatalf("while the test runs on: turn %+v, woken %v", got, r.woken)
	}

	// It ends its test and gives the slot back, but the wake is late, and the
	// server restarts before it is sent.
	r.deaf = true
	g.gate(began, session.StagePassed)
	if got := g.checkpoint(); got != "yield" {
		t.Fatalf("the borrower's checkpoint after the recall says %q", got)
	}
	r.after(time.Minute, 1)
	if got := r.tests(r.queue(), guest); len(got) != 1 || got[0].State != session.StagePassed || got[0].Elapsed != int64(recalled.Add(6*time.Minute).Sub(began)/time.Second) {
		t.Errorf("the ended test: %+v", got)
	}
	r.wantSlots("before the borrower is seen idle", 2, 1, 1)
	g.idle()
	r.after(time.Minute, 1)
	r.restart()
	r.deaf = false
	r.after(time.Minute, 2)
	if r.woken[s.task] != 1 || r.woken[guest.ID] != 0 {
		t.Fatalf("woken %v, want the holder once", r.woken)
	}
	if got, want := s.deadline(), deadline.Add(r.clock.now().Add(-time.Minute).Sub(recalled)); !got.Equal(want) {
		t.Errorf("the turn ends at %s, want %s: the recall's time given back and no more", got, want)
	}

	// The holder delivers, and the borrower goes on before what is ready.
	s.busy()
	s.deliver(pr)
	r.after(time.Minute, 1)
	s.wantDelivered()
	r.after(time.Minute, 3)
	if r.woken[guest.ID] != 1 || g.attempt().ID != first.ID || g.checkpoint() != "continue" || r.get(next.ID).Attempt != "" {
		t.Fatalf("woken %v, the borrower on %s, was %s; %s on %q", r.woken, g.attempt().ID, first.ID, next.ID, r.get(next.ID).Attempt)
	}
	for _, task := range beside {
		if r.get(task.ID).State != "running" || r.woken[task.ID] != 0 {
			t.Errorf("%s, beside them, is %s and was woken %d times", task.ID, r.get(task.ID).State, r.woken[task.ID])
		}
	}
	r.wantCalm("throughout")
	for _, view := range []string{r.command("/progress"), r.mustOperator("report", "progress")} {
		if !strings.Contains(view, "Ship reader") || strings.Contains(view, "Local test") || strings.Contains(view, "waiting for turns") {
			t.Errorf("progress tells the queue, or not what was delivered:\n%s", view)
		}
	}
}

// deadline is when the session's turn ends.
func (s *finalist) deadline() time.Time {
	s.f.t.Helper()
	h, _ := s.r.turn(s.h.name)
	if h == nil || h.Task != s.task {
		s.f.t.Fatalf("%s has no turn: %+v", s.task, h)
	}
	return h.Deadline
}
