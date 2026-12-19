package controlrun

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// hostClass is the host class's recovery. Its trigger
// (reconcile.HostTrigger) sees host events, one fleet incident each, with
// a child per attempt the event holds or took. It pauses placement on the
// host, a pause of its own; evacuates the host's tasks through recovery's
// move, only off a host the pass read; and lifts only its own pause, once
// the host is healthy, as its incident closes.
type hostClass struct{ reconcile.HostTrigger }

// HostRecovery is the host class, for Coordinator.Recovery.
func HostRecovery() RecoveryClass { return hostClass{} }

// Apply pauses d's host for d's incident, or lifts that pause, or pauses
// it and moves each of its running tasks off it, each under a key derived
// from key, so applying again replays. A move the transition refuses (a
// task held, waiting on the operator or with nowhere else to go) leaves
// the task where it is.
func (hostClass) Apply(c *Coordinator, d reconcile.Decision, key string) error {
	switch d.Action {
	case recovery.Pause, recovery.Unpause:
		return c.hostPause("recovery-"+string(d.Action), d, key)
	case recovery.Evacuate:
		if err := c.hostPause("recovery-pause", d, key+"/pause"); err != nil {
			return err
		}
		return c.evacuate(d, key)
	}
	return fmt.Errorf("the host class takes no %s action", d.Action)
}

// hostPause runs op, recovery's pause or lift of d's host for d's
// incident, under key.
func (c *Coordinator) hostPause(op string, d reconcile.Decision, key string) error {
	_, err := c.Service.Execute(coordinatorActor, control.Request{Op: op, ID: d.Host, Key: key, Transition: &control.Transition{
		Reason: clip(d.Reason), Pause: &control.RecoveryPause{Incident: d.Incident, Cause: d.Cause, Generation: d.Generation}}})
	return err
}

// evacuate moves each task whose session runs on d's host to any other
// host, by recovery's move (Coordinator.Replace's), under key and the
// task's ID.
func (c *Coordinator) evacuate(d reconcile.Decision, key string) error {
	var moving []control.Attempt
	err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, at := range tx.AttemptsOnHost(d.Host) {
			item, _ := tx.Item(at.Item)
			if item.Kind == "task" && item.Attempt == at.ID && at.State == "running" && at.Window != "" {
				moving = append(moving, at)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, at := range moving {
		_, err := c.Service.Execute(coordinatorActor, control.Request{Op: "recovery-move", ID: at.Item, Key: key + "/" + at.Item,
			Transition: &control.Transition{Attempt: at.ID, Run: at.RunID, Reason: clip("evacuating host " + d.Host + ": " + d.Reason)}})
		var p *control.Problem
		switch {
		case errors.As(err, &p) && p.Status == 409:
			c.log("recovery: evacuate %s off %s: %v", at.Item, d.Host, err)
		case err != nil:
			return err
		}
	}
	return nil
}

// Probe reads what the View holds (reconcile.View.HostProbe).
func (hostClass) Probe(_ *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return v.HostProbe(d)
}

// Closed lifts the pause a fleet incident set, as it closes, whatever
// closed it.
func (hostClass) Closed(c *Coordinator, inc control.Incident, why string) {
	if inc.Target != "" {
		return
	}
	d := reconcile.Decision{Incident: inc.ID, Cause: inc.Cause, Generation: inc.Generation, Host: inc.Host, Reason: "its incident closed: " + why}
	if err := c.hostPause("recovery-unpause", d, "recovery/"+inc.ID+"/lift"); err != nil {
		c.log("recovery: lift the pause of %s: %v", inc.Host, err)
	}
}

// recoversReach reports whether recovery handles host's unreachable
// stretch, as rec saves it, so its question is not asked: its incident is
// open and has not escalated, or, with none open yet, the host class would
// open one, as a coordinated plan's task runs there, and its rounds are not
// spent.
func (c *Coordinator) recoversReach(tx *control.Tx, host string, rec control.HostRecord) bool {
	if c.recoveryClass(string(recovery.Host)) == nil {
		return false
	}
	k := control.IncidentKey{Class: string(recovery.Host), Cause: reconcile.CauseUnreachable, Host: host,
		Generation: strconv.FormatInt(rec.UnreachableSince.Unix(), 10)}
	if _, open := tx.OpenIncident(k); open {
		return c.recovers(tx, k)
	}
	if !c.recovers(tx, k) {
		return false
	}
	for _, at := range tx.AttemptsOnHost(host) {
		item, _ := tx.Item(at.Item)
		if item.Kind == "task" && item.Attempt == at.ID && at.State != "ended" && control.Root(tx, item).Coordinating {
			return true
		}
	}
	return false
}
