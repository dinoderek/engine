package controlrun

import (
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// hostTakes reports whether the host class handles an event on host now,
// so that a death there is its and not the death class's: legacy then
// dispatches the item again, under whatever pause the host class keeps. It
// does while it recovers an open fleet incident of host, or one host's
// record shows it opening.
func (c *Coordinator) hostTakes(tx *control.Tx, host string) bool {
	if host == "" {
		return false
	}
	keys := reconcile.HostEvents(host, tx.Host(host), c.now())
	for _, inc := range tx.OpenIncidents() {
		if inc.Class == string(recovery.Host) && inc.Target == "" && inc.Host == host {
			keys = append(keys, inc.IncidentKey)
		}
	}
	return slices.ContainsFunc(keys, func(k control.IncidentKey) bool { return c.recovers(tx, k) })
}

// hostTakesLoss reports whether the host class would handle a host-wide
// loss of host settled now: its incident for it is not open yet.
func (c *Coordinator) hostTakesLoss(tx *control.Tx, host string) bool {
	return c.recovers(tx, control.IncidentKey{Class: string(recovery.Host), Cause: reconcile.CauseLost, Host: host})
}
