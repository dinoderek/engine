package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// sawTmux records each host's tmux server as this pass read it, which marks
// a host-wide loss before any plan decides on its attempts. A host that
// could not be read shows nothing of its server.
func (c *Coordinator) sawTmux(f reconcile.Fleet) {
	for _, h := range f.Hosts {
		if h.Unreachable != "" {
			continue
		}
		read := control.TmuxRead{Known: h.Status.TmuxKnown, Start: h.Status.TmuxStart, Next: c.afterLoss(h.Name)}
		if _, err := c.Service.SawTmux(h.Name, read, windowAlive(h)); err != nil {
			c.log("tmux of %s: %v", h.Name, err)
		}
	}
}

// afterLoss is what follows a host-wide loss on host for its tasks while
// recovery's death class handles it in place of their resume, for the
// host's notice; empty when they simply resume.
func (c *Coordinator) afterLoss(host string) string {
	mode := c.RecoveryPolicy().Class(recovery.Death).Mode
	if c.recoveryClass(string(recovery.Death)) == nil || mode != recovery.Auto && mode != recovery.Advise {
		return ""
	}
	handled := false
	k := control.IncidentKey{Class: string(recovery.Death), Cause: reconcile.CauseHostLoss, Host: host}
	if err := read(c.Service.Store, func(tx *control.Tx) error { handled = !c.hostTakesLoss(tx, host) && c.recovers(tx, k); return nil }); err != nil || !handled {
		return ""
	}
	if mode == recovery.Advise {
		return "they resume after recovery's advice (engine recovery status)"
	}
	return "recovery chooses how they go on (engine recovery status)"
}

// sawReach records whether this pass could read each host, which asks the
// operator about one unreachable for long, unless recovery handles it,
// runs their answer, and settles the question once the host answers
// (control.Service.SawReach).
func (c *Coordinator) sawReach(f reconcile.Fleet) {
	for _, h := range f.Hosts {
		quiet := func(tx *control.Tx, rec control.HostRecord) bool { return c.recoversReach(tx, h.Name, rec) }
		if err := c.Service.SawReachQuiet(h.Name, h.Unreachable == "", windowAlive(h), quiet); err != nil {
			c.log("reach of %s: %v", h.Name, err)
		}
	}
}

// windowAlive reports whether an attempt's window runs on host h, as this
// pass read it.
func windowAlive(h reconcile.HostLoad) func(*control.Tx, control.Attempt) bool {
	return func(tx *control.Tx, at control.Attempt) bool {
		item, _ := tx.Item(at.Item)
		repo, _ := tx.Item(item.Repo)
		w, ok := matchWindow(at, h.Status, sessionName(repo.Slug, control.Number(item.ID)))
		return ok && w.Alive
	}
}
