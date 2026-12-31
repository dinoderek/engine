package cli

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Three plans finish on a host with three heavy slots while a fourth finishes
// on another host. The two that wait for the holder give their slots to other
// work at once, which costs no stall, diagnosis or message; the turn goes to
// them in the order they asked, each only once it has a slot; the other host
// waits for none of it; and every surface tells the same at every step.
func TestFinalisationKeepsMovingOnAFullHost(t *testing.T) {
	t.Parallel()
	r := newHandoff(t)
	a, b, c := r.plan("Ship reader", control.DeliveryPlan, "vm"), r.plan("Ship writer", control.DeliveryPlan, "vm"), r.plan("Ship index", control.DeliveryPlan, "vm")
	far := r.plan("Ship docs", control.DeliveryPlan, "linux")
	r.after(time.Minute, 3)
	sa, sb, sc, sf := r.at(a), r.at(b), r.at(c), r.at(far)
	for _, s := range []*finalist{sa, sb, sc, sf} {
		s.change()
	}
	r.after(time.Minute, 4)
	for _, s := range []*finalist{sa, sb, sc, sf} {
		s.must("task", "final-turn", s.task)
	}
	r.wantTurn("once asked", a.ID, b.ID, c.ID)
	if h, _ := r.turn("box"); h == nil || h.Task != far.ID {
		t.Fatalf("box's turn: %+v", h)
	}
	sb.idle()
	sc.idle()

	// The other host delivers while mac's turn is held, which leaves the
	// holder behind: it syncs, and its integration's answer is lost.
	sf.deliver(0)
	r.after(time.Minute, 1)
	sf.wantDelivered()
	sf.cleansUp()
	r.breaks("mac integrate", true)
	sa.sync()
	r.after(time.Minute, 2)
	q := r.wantSlots("while the holder integrates", 1, 0, 2)
	waits := map[string]string{}
	for _, s := range q.Sessions {
		waits[s.ID] = s.Wait
	}
	if want := map[string]string{a.ID: control.WaitIntegration, b.ID: control.WaitFinalTurn, c.ID: control.WaitFinalTurn}; !maps.Equal(waits, want) {
		t.Errorf("on engine wait %v, want %v", waits, want)
	}
	r.wantCalm("while the holder integrates")

	// The waiters' slots take other work, and no more than that.
	one, two := r.plan("Tidy logs", control.DeliveryTask, "vm"), r.plan("Tidy flags", control.DeliveryTask, "vm")
	late := r.plan("Tidy tests", control.DeliveryTask, "vm")
	r.after(time.Minute, 3)
	for i := range 4 {
		q := r.wantSlots("with the waiters' slots lent out", 3, 0, 2)
		if len(q.Ready) != 1 || q.Ready[0].ID != late.ID || !strings.Contains(q.Ready[0].Hosts[1].Reason, "slot") {
			t.Fatalf("ready %+v, want only %s, for want of a slot", q.Ready, late.ID)
		}
		if i == 2 {
			r.restart()
			r.pass() // the first only asks whether the hosts are ready
		}
		r.after(4*time.Minute, 1)
		r.wantCalm("on a full host")
	}
	r.wantTurn("on a full host", a.ID, b.ID, c.ID)

	// The answer comes: the holder is woken in the slot it kept, and merges.
	clear(r.woken)
	r.breaks("mac integrate", false)
	r.after(time.Minute, 2)
	if r.woken[a.ID] != 1 || r.woken[b.ID]+r.woken[c.ID] != 0 {
		t.Fatalf("woken %v, want the holder once", r.woken)
	}
	sa.busy()
	sa.deliver(0)
	r.after(time.Minute, 1)
	sa.wantDelivered()

	// Its slot goes down the line, each behind its predecessor's merge, before
	// it goes to a cleanup or to the task that is ready.
	clear(r.woken)
	r.after(time.Minute, 3)
	r.wantTurn("after the first merge", b.ID, c.ID)
	r.wantSlots("after the first merge", 3, 0, 2)
	r.passTheTurn(sb, sc)
	if r.woken[a.ID] != 0 || r.get(late.ID).Attempt != "" {
		t.Errorf("woken %v, %s on %q: want the line served first", r.woken, late.ID, r.get(late.ID).Attempt)
	}
	r.passTheTurn(sc, nil)
	for _, s := range []*finalist{sa, sb, sc} {
		if r.woken[s.task] == 0 || r.get(late.ID).Attempt != "" {
			t.Fatalf("woken %v, %s on %q: want %s to clean up first", r.woken, late.ID, r.get(late.ID).Attempt, s.task)
		}
		s.cleansUp()
		r.after(time.Minute, 3)
	}
	if r.get(late.ID).State != "running" {
		t.Errorf("%s is %s with a slot free", late.ID, r.get(late.ID).State)
	}
	r.wantSlots("after every merge", 3, 0, 0)
	r.wantCalm("after every merge")
	if got := r.github.merges; len(got) != 4 {
		t.Errorf("merges %v, want each plan's one", got)
	}
	for _, task := range []control.Item{one, two} {
		if s := r.get(task.ID).State; s != "running" {
			t.Errorf("%s is %s, want its work undisturbed", task.ID, s)
		}
	}
}

// passTheTurn has s, given the turn, sync, deliver and clean up, and fails
// unless next has the turn then.
func (r *handoff) passTheTurn(s, next *finalist) {
	r.t.Helper()
	s.busy()
	s.sync()
	r.after(time.Minute, 2)
	s.busy()
	s.deliver(0)
	r.after(time.Minute, 1)
	s.wantDelivered()
	r.after(time.Minute, 3)
	if next == nil {
		r.wantTurn("after the last merge", "")
		return
	}
	r.wantTurn("after "+s.task+"'s merge", next.task)
	if n := len(r.said(next.task, control.KindFinalTurn)); n != 1 || r.woken[next.task] == 0 {
		r.t.Errorf("%s was granted the turn %d times and woken %d", next.task, n, r.woken[next.task])
	}
	if !slices.Contains(updateKinds(r.opsFleet, next.task), control.KindFinalOffer) {
		r.t.Errorf("%s was never offered the turn", next.task)
	}
}
