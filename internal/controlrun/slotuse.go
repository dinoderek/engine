package controlrun

import (
	"maps"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
)

// sawWaits keeps why the turn's ready tasks do not start: on the board, for
// each task, and for the pass's record of the slots they leave free.
func (c *Coordinator) sawWaits(tx *control.Tx, v reconcile.View, later bool) {
	waiting, fleet := reconcile.Waits(v)
	c.Board.RecordWaits(v, waiting, later)
	c.waiting = append(c.waiting, waiting...)
	c.heldBack = append(c.heldBack, reconcile.HeldBack(v)...)
	c.seen, c.capacity = &fleet, capacityOf(tx, v.Fleet, fleet)
}

// capacityOf is how a turn charged the fleet: before is what it read, and
// after the same once the tasks it places are started, whose slots count as
// reserved. A lent slot is its borrower's from the pass that lends it.
func capacityOf(tx *control.Tx, before, after reconcile.Fleet) control.PassCapacity {
	out := control.PassCapacity{Hosts: map[string]control.HostCapacity{}, Waking: map[string]bool{}}
	parked, waking, lent := map[string]int{}, map[string]int{}, map[string]int{}
	for _, at := range tx.ActiveAttempts() {
		deferred, sleeps := after.Parked[at.ID]
		switch {
		case sleeps && deferred:
			parked[at.Host]++
		case sleeps:
			waking[at.Host]++
			out.Waking[at.ID] = true
		case at.Loan.From != "":
			lent[at.Host]++
		}
	}
	for i, h := range after.Hosts {
		if h.Unreachable != "" {
			continue
		}
		free := max(0, h.FreeSlots)
		row := control.HostCapacity{Slots: h.Status.Slots, Free: free, Parked: parked[h.Name],
			HeavySlots: h.Status.HeavySlots, HeavyBusy: h.Heavy, HeavyFree: min(free, max(0, h.FreeHeavySlots))}
		if !counted(h) {
			row.Unsplit = true
			row.Running = max(0, row.Slots-max(0, before.Hosts[i].FreeSlots))
			row.Reserved = max(0, row.Slots-free-row.Running)
			out.Hosts[h.Name] = row
			continue
		}
		live := -waking[h.Name]
		for _, n := range before.Hosts[i].Sessions {
			live += n
		}
		row.Lent = min(lent[h.Name]+h.Lending, max(0, live))
		row.Running = max(0, live-row.Lent)
		row.Reserved = max(waking[h.Name], row.Slots-free-row.Running-row.Lent)
		out.Hosts[h.Name] = row
	}
	running := after.Running()
	for _, name := range slices.Sorted(maps.Keys(after.Caps)) {
		out.Harnesses = append(out.Harnesses, control.HarnessUse{Harness: name, Running: running[name], Cap: after.Caps[name] + after.Held[name], Held: after.Held[name]})
	}
	return out
}

// sawSlots records how the pass found every host's slots. A failure is
// logged: a report's history never holds up a pass.
func (c *Coordinator) sawSlots(uses []control.SlotUse) {
	if c.Board != nil {
		c.Board.publish(uses, c.seen, c.waiting, c.heldBack, c.capacity)
	}
	if err := c.Service.SawSlots(uses); err != nil {
		c.log("slot use: %v", err)
	}
}

// publish freezes the order across all dispatch turns with the capacity
// remaining after placement. Readers never see a partially assembled pass. A
// host the pass could not read keeps what its last successful read showed.
func (b *HostBoard) publish(uses []control.SlotUse, fleet *reconcile.Fleet, waits, held []reconcile.Waiting, capacity control.PassCapacity) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if uses == nil {
		b.pass.Waits, b.pass.HeldBack, b.pass.Idle = nil, nil, true
		return
	}
	p := control.StatusPass{Fleet: b.last, Uses: uses, Launch: map[string]control.StatusLaunch{}, Capacity: capacity, Seen: map[string]control.HostSeen{}}
	for _, h := range fleet.Hosts {
		if row, ok := capacity.Hosts[h.Name]; ok {
			p.Seen[h.Name] = control.HostSeen{At: b.last.At, Capacity: row, Reports: h.Status.TestStages, Tests: testsOf(h.Status.Runs)}
		} else if old, ok := b.pass.Seen[h.Name]; ok {
			p.Seen[h.Name] = old
		}
		failed := map[string]string{}
		for _, name := range h.Harnesses {
			if why := h.Unlaunchable(name); why != "" {
				failed[name] = why
			}
		}
		if len(failed) > 0 {
			p.Launch[h.Name] = control.StatusLaunch{Unlaunchable: failed, Broken: len(failed) == len(h.Harnesses)}
		}
	}
	for _, w := range waits {
		p.Waits = append(p.Waits, control.StatusWait{Usable: fleet.UsableSlots(w.Want), ID: w.Want.ID, Version: w.Version, Reason: w.Reason, Hosts: fleet.HostReasons(w.Want)})
	}
	for _, w := range held {
		if slices.ContainsFunc(waits, func(o reconcile.Waiting) bool { return o.Want.ID == w.Want.ID }) {
			continue // a later turn of the pass found it released
		}
		p.HeldBack = append(p.HeldBack, control.StatusWait{ID: w.Want.ID, Version: w.Version, Reason: w.Reason})
	}
	b.pass = p
}

// testsOf are the gates a host reported, by the run they belong to.
func testsOf(runs []hostops.Run) map[string][]control.QueueTesting {
	out := map[string][]control.QueueTesting{}
	for _, r := range runs {
		for _, t := range r.Tests {
			out[r.Record.RunID] = append(out[r.Record.RunID], control.QueueTesting{State: t.State, Stage: t.Stage, Lanes: t.Lanes,
				Source: t.Source, Started: t.Started, Ended: t.Ended, LastSeen: t.LastSeen})
		}
	}
	return out
}

func (b *HostBoard) StatusPass() control.StatusPass {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pass
}
