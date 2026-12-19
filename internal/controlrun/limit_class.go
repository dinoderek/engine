package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

type limitClass struct{ reconcile.LimitTrigger }

// LimitRecovery registers usage limit recovery on the coordinator.
func LimitRecovery() RecoveryClass { return limitClass{} }

func (limitClass) Apply(c *Coordinator, d reconcile.Decision, key string, v reconcile.View, cfg *hosts.Config) error {
	switch d.Action {
	case recovery.Move:
		host, harness, ok := v.LimitDestination(d.Item)
		if !ok {
			return fmt.Errorf("no eligible host has room for %s", d.Item)
		}
		return c.replaceAt(d, key, host, harness)
	case recovery.Resume:
		if a, live := v.LimitResumeAction(d.Item); live {
			return c.resumeChecked(a, cfg, &d)
		}
		// A recorded resume of a dead attempt lets placement reserve the
		// replacement in the next pass. It needs no pane input.
		return nil
	}
	return fmt.Errorf("the limit class takes no %s action", d.Action)
}

func (limitClass) Probe(_ *Coordinator, _ reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return recovery.ProbeResult{Name: d.Probe, Target: d.Target.ID}
}

// autoLimit is true when the registered class handles this item in auto
// mode. An existing fleet question stays with the operator.
func (c *Coordinator) autoLimit(tx *control.Tx, t reconcile.Item) bool {
	if c.RecoveryPolicy().Class(recovery.Limit).Mode != recovery.Auto || t.Session != nil && t.Session.LimitAsked {
		return false
	}
	o, seen := reconcile.LimitObservation(t)
	return seen && c.recovers(tx, o.IncidentKey)
}

// limitPlacement holds a replacement until a decision authorizes it. A
// recorded resume pins the old execution's host and harness; a move uses
// the replacement transition and no longer qualifies for this hold.
func (c *Coordinator) limitPlacement(tx *control.Tx, t *reconcile.Item) {
	at := t.Current
	if at.State != "ended" || c.recoveryClass(string(recovery.Limit)) == nil || c.RecoveryPolicy().Class(recovery.Limit).Mode != recovery.Auto {
		return
	}
	if at.APIKeyRejected && (at.Reason == control.EndVanished || at.Reason == control.EndEarlyDeath) {
		t.LimitHeld = true
		return
	}
	if t.PriorLimit.ID != "" {
		c.pinLimitResume(t, t.PriorLimit)
		return
	}
	if !at.Limited || at.Reason != control.EndVanished {
		return
	}
	if !c.autoLimit(tx, *t) {
		// A fallback probe can use the local branch at the usual time.
		// Only the move transition can authorize a different destination.
		c.pinLimitResume(t, at)
		return
	}
	t.LimitHeld = true
	o, _ := reconcile.LimitObservation(*t)
	if inc, ok := tx.OpenIncident(o.IncidentKey); ok {
		if a := inFlight(inc); a != nil && a.Action == string(recovery.Resume) && a.Status == control.ActionApplied &&
			a.Seen.Version == t.Version && a.Seen.Attempt == at.ID && a.Seen.Run == at.RunID &&
			c.RecoveryPolicy().Allows(recovery.Limit, recovery.Resume) {
			c.pinLimitResume(t, at)
		}
	}
}

func (c *Coordinator) pinLimitResume(t *reconcile.Item, origin control.Attempt) {
	key, _ := control.DispatchAuthentication(t.Item, t.Current)
	t.LimitHeld = origin.APIKeyRejected || key != origin.APIKeyName || c.now().Before(reconcile.LimitDeathRetryAt(origin))
	t.LimitResume = origin
}
