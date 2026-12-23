package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// mergeClass is the merge class's recovery. Its trigger
// (reconcile.MergeTrigger) sees the merge requests the queue holds overdue
// and the finalisation turns the sweep keeps past their deadline, each
// only while recovery handles it (Coordinator.recovers); it wakes the
// executor or returns the task for rework.
type mergeClass struct{ reconcile.MergeTrigger }

// MergeRecovery is the merge class, for Coordinator.Recovery.
func MergeRecovery() RecoveryClass { return mergeClass{} }

// Apply wakes the task's executor with a message saying what is held and
// what to do, or returns the task to running, which withdraws its merge
// request, then says why. Every write's text comes from the
// incident's records, never the diagnosis, so a replay under key matches.
func (mergeClass) Apply(c *Coordinator, d reconcile.Decision, key string, _ reconcile.View, _ *hosts.Config) error {
	var inc control.Incident
	if err := read(c.Service.Store, func(tx *control.Tx) error { inc, _ = tx.Incident(d.Incident); return nil }); err != nil {
		return err
	}
	what, advice := reconcile.MergeCause(inc.Cause), reconcile.MergeAdvice(inc.Cause)
	switch d.Action {
	case recovery.Wake:
		return c.tellTask(d.Item, key, fmt.Sprintf("Recovery: %s is held, as %s, and keeps its place meanwhile. %s.", heldWhat(inc.Cause), what, advice))
	case recovery.Rework:
		// The state first: the message says only what took effect.
		if _, err := c.Service.Execute(coordinatorActor, control.Request{Op: "state", ID: d.Item, State: "running", Version: d.Version, Key: key}); err != nil {
			return err
		}
		return c.tellTask(d.Item, key+"/why", fmt.Sprintf("Recovery returned the task to running for corrective work, as %s. %s.", what, advice))
	}
	return fmt.Errorf("the merge class takes no %s action", d.Action)
}

// tellTask posts text on task id's thread under key, which wakes its
// executor.
func (c *Coordinator) tellTask(id, key, text string) error {
	_, err := c.Service.Execute(coordinatorActor, control.Request{Op: "say", ID: id, Key: key, Body: text})
	return err
}

// Probe reads what the View holds (reconcile.View.MergeProbe).
func (mergeClass) Probe(_ *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return v.MergeProbe(d)
}

// heldWhat is what of the task recovery holds for cause.
func heldWhat(cause string) string {
	if cause == reconcile.CauseFinalTurn {
		return "your finalisation turn"
	}
	return "your merge request"
}

// keepTurn reports whether the sweep keeps h, a finalisation turn past its
// deadline, for recovery to handle: on the merge trigger's terms, its task
// in review on the turn's execution, no other task waiting for the turn,
// and while recovery handles it.
func (c *Coordinator) keepTurn(tx *control.Tx, h control.FinalTurn) bool {
	item, ok := tx.Item(h.Task)
	if !ok || item.State != "in-review" || item.Attempt != h.Attempt {
		return false
	}
	repo, _ := tx.Item(item.Repo)
	return len(tx.FinalByHost(repo)[h.Host].Waiting) == 0 && c.recovers(tx, mergeKey(reconcile.CauseFinalTurn, h.Task, h.Attempt))
}

// queueRecovers are the causes whose give-up recovery handles for task
// item's merge queue entry now.
func (c *Coordinator) queueRecovers(tx *control.Tx, item control.Item) []string {
	if c.recoveryClass(string(recovery.Merge)) == nil {
		return nil
	}
	var out []string
	for _, cause := range reconcile.QueueCauses {
		if c.recovers(tx, mergeKey(cause, item.ID, item.Attempt)) {
			out = append(out, cause)
		}
	}
	return out
}

// mergeKey is the merge incident key of cause on task, in execution
// attempt: the merge trigger's.
func mergeKey(cause, task, attempt string) control.IncidentKey {
	return control.IncidentKey{Class: string(recovery.Merge), Cause: cause, Target: task, Generation: attempt}
}
