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
	if err := c.Service.SawSlots(uses); err != nil {
		c.log("slot use: %v", err)
	}
}
