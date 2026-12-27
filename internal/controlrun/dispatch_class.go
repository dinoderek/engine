package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// dispatchClass is the dispatch class's recovery. Its trigger
// (reconcile.DispatchTrigger) sees dispatches refused, reserved unlaunched
// or of unknown outcome, and ready tasks nowhere can start; it reassigns a
// dispatch to another host or harness, or ends one its host shows nothing
// of. The legacy retries and replays carry on meanwhile: a retry that
// launches is the progress verification looks for.
type dispatchClass struct{ reconcile.DispatchTrigger }

// DispatchRecovery is the dispatch class, for Coordinator.Recovery.
func DispatchRecovery() RecoveryClass { return dispatchClass{} }

// Apply reassigns d's dispatch, or reconciles it once a fresh read of its
// host shows nothing of it, by the operator's attempt reconcile's rule
// (ConfirmEnded). Each transition acts only on d's attempt and run, so
// applying again under key after an uncertain end finds it ended and
// changes nothing; its text comes from the records, never the diagnosis.
func (dispatchClass) Apply(c *Coordinator, d reconcile.Decision, _ string, _ reconcile.View, _ *hosts.Config) error {
	switch d.Action {
	case recovery.Reassign:
		_, err := c.Service.Reassign(d.Attempt, d.Run, d.Version, reconcile.DispatchCause(d.Cause))
		return err
	case recovery.Reconcile:
		if err := c.ConfirmEnded(d.Attempt); err != nil {
			return err
		}
		_, err := c.Service.EndUnlaunched(d.Attempt, d.Run, fmt.Sprintf("recovery reconciled it: host %s showed no window of it and no run record", d.Host))
		return err
	}
	return fmt.Errorf("the dispatch class takes no %s action", d.Action)
}

// Probe reads what the View holds (reconcile.View.DispatchProbe).
func (dispatchClass) Probe(_ *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return v.DispatchProbe(d)
}

// dispatchKey is the dispatch incident key of cause on item, whose current
// attempt is attempt: the dispatch trigger's.
func dispatchKey(cause, item, attempt string) control.IncidentKey {
	return control.IncidentKey{Class: string(recovery.Dispatch), Cause: cause, Target: item, Generation: attempt}
}

// recoversRefusal reports whether recovery handles the refusals of item's
// dispatch at now, so the 30-minute notice waits: under the launch's
// unknown outcome when an earlier one is unresolved, else as refused.
func (c *Coordinator) recoversRefusal(item string, at control.Attempt) bool {
	if c.recoveryClass(string(recovery.Dispatch)) == nil {
		return false
	}
	cause := reconcile.CauseRefused
	if at.Unresolved {
		cause = reconcile.CauseUncertain
	}
	out := false
	if err := read(c.Service.Store, func(tx *control.Tx) error { out = c.recovers(tx, dispatchKey(cause, item, at.ID)); return nil }); err != nil {
		c.log("recovery: %s: %v", item, err)
	}
	return out
}

// recoversWait reports whether recovery handles the wait r reads, so no
// refused-launch question asks about it: a reserved dispatch's refusals the
// dispatch trigger watches, or a ready task's hold it has seen. A hold is
// seen at once, so one with no open incident, as a task of a later
// priority group or one resumed after a stop may have, is asked about.
func (c *Coordinator) recoversWait(tx *control.Tx, r control.RefusedRead) bool {
	if c.recoveryClass(string(recovery.Dispatch)) == nil {
		return false
	}
	item, _ := tx.Item(r.Item)
	at, _ := tx.Attempt(item.Attempt)
	if at.State != "dispatching" {
		k := dispatchKey(reconcile.CauseHeld, item.ID, item.Attempt)
		inc, open := tx.OpenIncident(k)
		return open && inc.Escalated.IsZero() && c.recovers(tx, k)
	}
	watched := !control.Closed(item.State) && item.Dropped == nil && !item.Held && at.Ending == ""
	return watched && c.recovers(tx, dispatchKey(reconcile.CauseRefused, item.ID, item.Attempt))
}
