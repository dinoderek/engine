package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
)

// sawWaits keeps why the turn's ready tasks do not start: on the board, for
// each task, and for the pass's record of the slots they leave free.
func (c *Coordinator) sawWaits(v reconcile.View, later bool) {
	waiting, fleet := reconcile.Waits(v)
	c.Board.RecordWaits(v, waiting, later)
	c.waiting = append(c.waiting, waiting...)
	c.seen = &fleet
}

// sawSlots records how the pass found every host's slots. A failure is
// logged: a report's history never holds up a pass.
func (c *Coordinator) sawSlots(uses []control.SlotUse) {
	if c.Board != nil {
		c.Board.publish(uses, c.seen, c.waiting)
	}
	if err := c.Service.SawSlots(uses); err != nil {
		c.log("slot use: %v", err)
	}
}

// publish freezes the order across all dispatch turns with the capacity
// remaining after placement. Readers never see a partially assembled pass.
func (b *HostBoard) publish(uses []control.SlotUse, fleet *reconcile.Fleet, waits []reconcile.Waiting) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if uses == nil {
		b.pass.Waits = nil
		return
	}
	p := control.StatusPass{Fleet: b.last, Uses: uses, Launch: map[string]control.StatusLaunch{}}
	for _, h := range fleet.Hosts {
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
		p.Waits = append(p.Waits, control.StatusWait{Usable: fleet.UsableSlots(w.Want), ID: w.Want.ID, Version: w.Version, Reason: w.Reason})
	}
	b.pass = p
}

func (b *HostBoard) StatusPass() control.StatusPass {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pass
}
