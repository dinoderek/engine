package controlrun

import (
	"cmp"
	"errors"
	"fmt"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// cleanupClass is the cleanup class's recovery. Its trigger
// (reconcile.CleanupTrigger) sees a done item's cleanup overdue, busy past
// its cap or kept by a background job, a release that keeps failing, and
// a window no attempt owns; it retries the release legacy cleanup makes
// once the run's host shows nothing unique in it, or keeps its worktree
// and branch and escalates.
type cleanupClass struct{ reconcile.CleanupTrigger }

// CleanupRecovery is the cleanup class, for Coordinator.Recovery.
func CleanupRecovery() RecoveryClass { return cleanupClass{} }

// Apply retries the release, or preserves the run. A retry first asks the
// run's host what cleaning up could lose (reconcile.UniqueWork), and fails
// rather than release anything unique or unchecked: the next round reads
// why. Releasing again under key after an uncertain end finds the window
// closed, the attempt ended, or the kept run recorded released. Every
// write's text comes from the records, never the diagnosis.
func (cleanupClass) Apply(c *Coordinator, d reconcile.Decision, _ string, v reconcile.View, cfg *hosts.Config) error {
	var t reconcile.Item
	var plan control.Item
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(d.Item)
		t = record(tx, item)
		plan, _ = tx.Item(item.Plan)
		return nil
	}); err != nil {
		return err
	}
	if t.Current.ID != d.Attempt {
		return fmt.Errorf("%s's execution changed since the decision", d.Item)
	}
	kept := d.Cause == reconcile.CauseKeptRelease
	switch d.Action {
	case recovery.RetryCleanup:
		if why := c.uniqueWork(cfg, t); why != "" {
			return fmt.Errorf("nothing was released, as cleaning up could lose %s", why)
		}
		if kept {
			return c.releaseKeptNow(plan, keptOf(t), cfg)
		}
		return c.retryRelease(v, d, cfg)
	case recovery.Preserve:
		return c.preserve(d, t, kept, cfg)
	}
	return fmt.Errorf("the cleanup class takes no %s action", d.Action)
}

// retryRelease makes the release, and its notices, legacy cleanup makes
// of d's item's session in this pass's View (reconcile.View.RetryRelease).
func (c *Coordinator) retryRelease(v reconcile.View, d reconcile.Decision, cfg *hosts.Config) error {
	acts, found := v.RetryRelease(d.Item)
	if !found {
		return fmt.Errorf("this pass holds no session of %s to release", d.Item)
	}
	for _, a := range acts {
		var err error
		if a.Kind == reconcile.Release {
			err = c.release(a, cfg)
		} else {
			err = c.mark(a)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Probe runs nothing: the cleanup class's actions hold no probe, so the
// decision checks refuse one before it reaches here.
func (cleanupClass) Probe(_ *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return recovery.ProbeResult{Name: d.Probe, Target: d.Target.ID, At: v.Now, Untrusted: "the cleanup class takes no probe"}
}

// uniqueWork asks t's run's host what cleaning it up could lose, or is
// empty when nothing: a run whose work cannot be checked holds what it
// holds.
func (c *Coordinator) uniqueWork(cfg *hosts.Config, t reconcile.Item) string {
	at := t.Current
	h, ok := cfg.Hosts[at.Host]
	switch {
	case !ok:
		return fmt.Sprintf("whatever its run holds, as host %s is not in hosts.toml", at.Host)
	case at.Branch == "":
		return "whatever its run holds, as its branch is not recorded"
	}
	w, err := remote.CheckWork(c.Client(h), at.RunID, at.Branch)
	if err != nil {
		return fmt.Sprintf("whatever its run holds, which could not be checked: %v", err)
	}
	return reconcile.UniqueWork(w, landedHead(t))
}

// landedHead is the commit done task t landed at: its PR's merged head, or
// the commit it integrated into its plan's branch.
func landedHead(t reconcile.Item) string {
	if t.Integrated != nil {
		return t.Integrated.Commit
	}
	return t.MergedHead
}

// preserve keeps t's worktree and branch on its host and hands the
// incident to the operator. A live session's window is closed as a
// stopped task's is, keeping both, so no later cleanup removes them (an
// integrated task's session is never preserved: View.Recheck); a kept run
// is recorded released without releasing it.
func (c *Coordinator) preserve(d reconcile.Decision, t reconcile.Item, kept bool, cfg *hosts.Config) error {
	if kept {
		if err := c.Service.RecordTaskReleased(t.ID); err != nil {
			return err
		}
		c.releaseDone(keptKey(t.Current.ID))
	} else {
		a := reconcile.Action{Kind: reconcile.Release, Item: t.ID, Attempt: t.Current.ID, Stopped: true,
			Session: reconcile.Session{Name: t.Name, Host: t.Current.Host}, Text: "recovery preserves its worktree"}
		if err := c.release(a, cfg); err != nil {
			c.handBack(d, fmt.Sprintf("recovery could not close %s's window on host %s to preserve its worktree and branch %s, and touched neither: %v",
				t.ID, t.Current.Host, cmp.Or(t.Current.Branch, "unknown"), err))
			return err
		}
	}
	c.handBack(d, fmt.Sprintf("recovery kept %s's worktree and branch %s on host %s, as cleaning them up could lose work: check them and remove them yourself",
		t.ID, cmp.Or(t.Current.Branch, "unknown"), t.Current.Host))
	return nil
}

// handBack escalates d's incident for why, unless it has escalated.
func (c *Coordinator) handBack(d reconcile.Decision, why string) {
	var inc control.Incident
	if err := read(c.Service.Store, func(tx *control.Tx) error { inc, _ = tx.Incident(d.Incident); return nil }); err != nil {
		c.log("recovery: %s: %v", d.Incident, err)
		return
	}
	if inc.Escalated.IsZero() {
		c.escalate(inc, why)
	}
}

// keptOf is integrated task t's kept run.
func keptOf(t reconcile.Item) keptRun {
	return keptRun{task: t.ID, attempt: t.Current.ID, host: t.Current.Host, name: t.Name, head: landedHead(t), ended: true}
}

// failureGap is how long without a failed release ends a run of them
// before it reaches ReleaseFailWait: legacy retries a release every pass,
// so a longer gap means it was not tried. A run that reached it ends only
// on a release that succeeds, as recovery then holds legacy's retries.
const failureGap = 5 * time.Minute

// releaseFailed records that releasing attempt's session or kept run
// failed with err, unless its host could not be reached: that is the host
// class's.
func (c *Coordinator) releaseFailed(attempt string, err error) {
	var unreachable *remote.UnreachableError
	if attempt == "" || errors.As(err, &unreachable) {
		return
	}
	now := c.now()
	l := c.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = map[string]reconcile.ReleaseFailure{}
	}
	f, ok := l.failures[attempt]
	if !ok || !f.Failing() && now.Sub(f.Last) > failureGap {
		f.Since = now
	}
	f.Last, f.Err = now, err.Error()
	l.failures[attempt] = f
}

// keptKey is the failure memory's key of attempt's kept run, apart from
// its session's: a session release that failed is never a kept one's.
func keptKey(attempt string) string { return "kept/" + attempt }

// releaseDone forgets attempt's failed releases.
func (c *Coordinator) releaseDone(attempt string) {
	l := c.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, attempt)
}

// releaseFailure is attempt's release failing since its last success, or
// nil.
func (c *Coordinator) releaseFailure(attempt string) *reconcile.ReleaseFailure {
	l := c.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.failures[attempt]
	if !ok {
		return nil
	}
	return &f
}

// recoversKept reports whether recovery handles r's kept release, so its
// retry and notice wait: it has failed for ReleaseFailWait, as the
// cleanup trigger observes, and recovery handles that incident.
func (c *Coordinator) recoversKept(r keptRun) bool {
	if c.recoveryClass(string(recovery.Cleanup)) == nil || !c.releaseFailure(keptKey(r.attempt)).Failing() {
		return false
	}
	k := control.IncidentKey{Class: string(recovery.Cleanup), Cause: reconcile.CauseKeptRelease, Target: r.task, Generation: r.attempt}
	out := false
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(r.task)
		t := record(tx, item)
		t.Question = control.OwnQuestion(tx, r.task)
		out = !t.AtHardStop() && !t.Stopped && c.recovers(tx, k)
		return nil
	}); err != nil {
		c.log("recovery: %s: %v", r.task, err)
	}
	return out
}

// failureOf is item t's release failing: its session's while its attempt
// runs, its kept run's once it ended. An ended attempt's session failures
// are forgotten, as nothing releases that session again.
func (c *Coordinator) failureOf(t reconcile.Item) *reconcile.ReleaseFailure {
	if t.Current.State != "ended" {
		return c.releaseFailure(t.Current.ID)
	}
	c.releaseDone(t.Current.ID)
	return c.releaseFailure(keptKey(t.Current.ID))
}
