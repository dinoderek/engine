package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
)

// sawRefusals settles, once a pass, the fleet questions about the items of
// coordinated plans that a host × harness keeps from starting by refusing
// their launch: it records how long each has waited, asks about those that
// have waited control.RefusedAskAfter, runs the operator's answers and
// resolves questions whose items started (control.Service.SawRefusals).
// A wait recovery handles asks nothing (control.RefusedRead.Recovered). It
// reads every coordinated plan as placement would place it now; a refusal a
// plan's own recovery records later this pass is read on the next.
func (c *Coordinator) sawRefusals(fleet reconcile.Fleet) {
	var reads []control.RefusedRead
	var hosts []string
	asked := false
	err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, root := range tx.CoordinatedItems() {
			reads = append(reads, reconcile.RefusedWaits(c.view(tx, root.ID, fleet))...)
		}
		for i, r := range reads {
			reads[i].Recovered = c.recoversWait(tx, r)
		}
		for _, h := range fleet.Hosts {
			hosts = append(hosts, h.Name)
			asked = asked || len(tx.Host(h.Name).Refusals) > 0
		}
		return tx.Err()
	})
	if err != nil {
		c.log("refusals: %v", err)
		return
	}
	if len(reads) == 0 && !asked {
		return
	}
	if err := c.Service.SawRefusals(hosts, reads); err != nil {
		c.log("refusals: %v", err)
	}
}
