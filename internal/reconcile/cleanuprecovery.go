package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The cleanup class's incident causes: each way a done item's cleanup can
// stall. Outside legacy, recovery handles each in place of the release or
// notice it ends in otherwise, or of a silent retry each pass.
const (
	// CauseOverdue is a landed task's live session, idle CleanupWait after
	// its merge with no cleanup report: legacy releases it.
	CauseOverdue = "cleanup-overdue"
	// CauseBusy is a landed task's session still in a turn CleanupCap
	// after its merge: legacy notices it, or releases it if it reported
	// its cleanup.
	CauseBusy = "cleanup-busy"
	// CauseBackground is a done item's session that only a background job
	// keeps busy when its release is due: legacy releases it, job and all.
	CauseBackground = "background-job"
	// CauseReleaseFailed is a done item's session whose release has kept
	// failing for ReleaseFailWait: legacy retries it each pass.
	CauseReleaseFailed = "release-failed"
	// CauseKeptRelease is an integrated task's kept worktree and branch
	// whose release after its plan's delivery has kept failing for
	// ReleaseFailWait: legacy retries it each pass, telling the operator
	// once per error.
	CauseKeptRelease = "kept-release-failed"
	// CauseOrphan is a live window of an item's session name on a host
	// that answered, owned by none of its attempts: legacy leaves it.
	CauseOrphan = "orphaned-session"
)

// ReleaseFailWait is how long a release must keep failing before recovery
// looks at it: a transient failure clears on the next pass's retry.
const ReleaseFailWait = 10 * time.Minute

// ReleaseFailure is a release that keeps failing, of an item's session or
// of its kept worktree after its plan's delivery: when it first failed in
// this run of failures, when it last did, and the latest error.
type ReleaseFailure struct {
	Since time.Time
	Last  time.Time
	Err   string
}

// Failing reports whether f has failed for ReleaseFailWait.
func (f *ReleaseFailure) Failing() bool {
	return f != nil && f.Last.Sub(f.Since) >= ReleaseFailWait
}

// CleanupTrigger is the cleanup class's detection: a done item's session
// whose cleanup is overdue, busy past its cap or kept by a background job,
// a release that keeps failing, and a window no attempt owns.
type CleanupTrigger struct{}

// Class is cleanup.
func (CleanupTrigger) Class() recovery.Class { return recovery.Cleanup }

// Observe is every stalled cleanup and orphaned window v shows, but an
// item waiting on the operator's answer or stopped, whose cleanup legacy
// keeps, as no round runs on it, and a session at a usage limit, which is
// the limit class's. A
// session whose release keeps failing is observed for that alone.
func (CleanupTrigger) Observe(v View) []Observation {
	var out []Observation
	failed := map[string]bool{}
	for _, t := range v.items() {
		if o, ok := releaseFailed(t); ok && (o.Cause != CauseKeptRelease || v.Root.Delivered != nil && !v.Root.Delivered.TaskReleased(t.ID)) {
			out = append(out, o)
			failed[t.Current.ID] = true
		}
	}
	for _, a := range cleanupActions(v) {
		if o, ok := v.stalled(a); ok && !failed[a.Attempt] {
			out = append(out, o)
		}
	}
	for _, t := range v.items() {
		out = append(out, v.orphans(t)...)
	}
	return slices.DeleteFunc(out, func(o Observation) bool {
		t, ok := v.recoveryItem(o.Target)
		return ok && (t.AtHardStop() || t.Stopped || o.Cause != CauseOrphan && limitObserved(t))
	})
}

// cleanupActions are the legacy cleanup's releases and notices of done
// items' sessions this pass: the done plan's cleanup, else the reaping of
// its done tasks, in a pass Decide reaps. Moved windows' releases are the session class's.
func cleanupActions(v View) []Action {
	var acts []Action
	switch {
	case v.Root.State == "done":
		acts = cleanup(v)
	case len(v.Lint) > 0 && v.Root.State != "approved":
		return nil
	default:
		if _, planning := planStep(v); planning {
			return nil
		}
		acts = reaps(v)
	}
	return slices.DeleteFunc(acts, func(a Action) bool {
		return a.Moved || a.Kind != Release && a.Kind != Notice
	})
}

// stalled is the observation of legacy cleanup action a, when it ends a
// stall: a release with a background job running, a release of a live
// session idle past CleanupWait without a cleanup report, or the notice
// or release of a session busy at CleanupCap.
func (v View) stalled(a Action) (Observation, bool) {
	t, ok := v.recoveryItem(a.Item)
	if !ok || t.Session == nil {
		return Observation{}, false
	}
	s := *t.Session
	switch {
	case a.Kind == Release && s.Background:
		return cleanupObservation(t, CauseBackground, fmt.Sprintf("%s's session %s on %s is due for release with a background job still running", t.ID, s.Name, s.Host)), true
	case a.Kind == Release && strings.HasPrefix(a.Key, "uncleaned/") && s.Live:
		return cleanupObservation(t, CauseOverdue, fmt.Sprintf("%s's session %s on %s has been idle %s after %s %s at %s without reporting its cleanup",
			t.ID, s.Name, s.Host, CleanupWait, t.ID, t.landed(), stamp(t.MergedAt))), true
	case strings.HasPrefix(a.Key, "cleanup-busy/"), strings.HasPrefix(a.Key, "cleaned-busy/"):
		return cleanupObservation(t, CauseBusy, fmt.Sprintf("%s's session %s on %s is still in a turn %s after %s %s at %s",
			t.ID, s.Name, s.Host, CleanupCap, t.ID, t.landed(), stamp(t.MergedAt))), true
	}
	return Observation{}, false
}

// releaseFailed is the observation of t's release that keeps failing: its
// session's, or, its attempt ended, its kept worktree's after its plan's
// delivery. Its summary names the attempt and when the failures began,
// never the error, so only a new run of failures is new evidence.
func releaseFailed(t Item) (Observation, bool) {
	f := t.ReleaseFailed
	if t.open() || !f.Failing() {
		return Observation{}, false
	}
	if t.Current.State == "ended" {
		if t.Integrated == nil {
			return Observation{}, false
		}
		return cleanupObservation(t, CauseKeptRelease, fmt.Sprintf("releasing %s's kept worktree and branch on %s has failed since %s",
			t.ID, t.Current.Host, stamp(f.Since))), true
	}
	return cleanupObservation(t, CauseReleaseFailed, fmt.Sprintf("releasing %s's session %s on %s has failed since %s",
		t.ID, t.Name, t.Current.Host, stamp(f.Since))), true
}

// cleanupObservation is cause's observation on item t's current attempt.
func cleanupObservation(t Item, cause, summary string) Observation {
	return Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Cleanup), Cause: cause, Target: t.ID, Generation: t.Current.ID},
		Attempt: t.Current.ID, Run: t.Current.RunID,
		Evidence: control.RecoveryEvidence{Summary: summary, Refs: []string{"item:" + t.ID, "host:" + t.Current.Host}}}
}

// orphans are the observations of t's live windows on hosts that answered,
// run records included, that none of its attempts owns: not its current
// attempt's, running, dispatching or stopped, nor a moved attempt's that
// is still to be released.
func (v View) orphans(t Item) []Observation {
	var out []Observation
	for _, h := range v.Fleet.Hosts {
		if h.Unreachable != "" || h.Status.RunsError != "" || t.owns(h.Name) {
			continue
		}
		for _, w := range h.Status.Windows {
			if w.Name != t.Name || !w.Alive {
				continue
			}
			summary := fmt.Sprintf("host %s has a live window %s (%s) that no attempt of %s owns; its current attempt is %s on %s, %s",
				h.Name, w.Name, w.ID, t.ID, orNone(t.Current.ID), orNone(t.Current.Host), orNone(t.Current.State))
			out = append(out, Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Cleanup), Cause: CauseOrphan, Target: t.ID,
				Generation: h.Name + "/" + w.ID}, Attempt: t.Current.ID, Run: t.Current.RunID,
				Evidence: control.RecoveryEvidence{Summary: summary, Refs: []string{"item:" + t.ID, "host:" + h.Name}}})
		}
	}
	return out
}

// owns reports whether one of t's attempts owns a window of its name on
// host: its current attempt, unless ended other than by the operator's
// stop, or a moved one's whose release is pending.
func (t Item) owns(host string) bool {
	at := t.Current
	if at.Host == host && (at.State != "ended" || t.Stopped) {
		return true
	}
	return t.StrayUnknown || slices.ContainsFunc(t.Strays, func(s Stray) bool { return s.Attempt.Host == host })
}

// Replaces drops the legacy release or notice of a stalled session while
// recovery handles it, and the done plan's stop, which would abandon that
// session's window or an orphaned one before its incident escalates. An
// orphaned window has no other legacy handling to drop; a kept release's
// retry and notice wait where they are made (Coordinator.recoversKept),
// and a delivered plan stops only once its kept runs are released.
func (CleanupTrigger) Replaces(o Observation, a Action) bool {
	if a.Kind == Stop {
		return a.Key == StopCleanedUp && o.Cause != CauseKeptRelease
	}
	if o.Cause == CauseOrphan || o.Cause == CauseKeptRelease {
		return false
	}
	return a.Item == o.Target && !a.Moved &&
		(a.Kind == Release && a.Attempt == o.Attempt || a.Kind == Notice && (a.Key == "cleanup-busy/"+o.Attempt || a.Stuck == control.StuckQuiet && a.Attempt == o.Attempt))
}

// Verified reports whether incident inc's cleanup is done: its session's
// attempt ended, so its window is released, or closed by a preserve that
// handed its worktree and branch to the operator, or, for a kept release, the
// plan's delivery cleanup recorded it released. An orphaned window is
// never acted on, so nothing verifies it.
func (CleanupTrigger) Verified(v View, inc control.Incident, a control.RecoveryAction) (bool, string) {
	t, ok := v.recoveryItem(inc.Target)
	switch {
	case !ok:
		return false, inc.Target + " is no longer in its plan"
	case inc.Cause == CauseOrphan:
		return false, "recovery never acts on an orphaned window"
	case inc.Cause == CauseKeptRelease && v.Root.Delivered.TaskReleased(t.ID) && recovery.Action(a.Action) == recovery.Preserve:
		return true, fmt.Sprintf("%s's kept run is recorded released, its worktree and branch kept for the operator to remove", t.ID)
	case inc.Cause == CauseKeptRelease && v.Root.Delivered.TaskReleased(t.ID):
		return true, fmt.Sprintf("%s's kept worktree and branch are released", t.ID)
	case inc.Cause == CauseKeptRelease:
		return false, fmt.Sprintf("%s's kept worktree and branch are not yet released", t.ID)
	case (t.Current.ID != inc.Attempt || t.Current.State == "ended") && recovery.Action(a.Action) == recovery.Preserve:
		return true, fmt.Sprintf("%s's window is closed, its worktree and branch kept for the operator to remove", t.ID)
	case t.Current.ID != inc.Attempt || t.Current.State == "ended":
		return true, fmt.Sprintf("%s's session of %s is released", t.ID, inc.Attempt)
	}
	return false, fmt.Sprintf("%s's session of %s is not yet released", t.ID, inc.Attempt)
}

// Recheck refuses a decision on an item whose cleanup no longer stalls for
// the incident's cause; any intervention on an orphaned window, as
// recovery never closes or removes what no attempt owns; and preserving an
// integrated task's session, whose kept run only the delivery's cleanup
// can preserve: the plan's delivery would release it otherwise; and a
// retry or preserve of a session legacy would not release that pass,
// which would cut short a turn legacy waits out.
func (CleanupTrigger) Recheck(v View, d Decision) string {
	if d.Item == "" {
		return ""
	}
	if !slices.ContainsFunc(CleanupTrigger{}.Observe(v), func(o Observation) bool { return o.Target == d.Item && o.Cause == d.Cause }) {
		return fmt.Sprintf("%s's cleanup no longer stalls for %s", d.Item, d.Cause)
	}
	if d.Cause == CauseOrphan && (d.Action == recovery.RetryCleanup || d.Action == recovery.Preserve) {
		return "recovery never closes or removes a window no attempt owns"
	}
	if _, due := v.RetryRelease(d.Item); d.Action != recovery.Wait && d.Cause != CauseKeptRelease && !due {
		return fmt.Sprintf("legacy would not release %s's session now: recovery never cuts short a turn legacy waits out", d.Item)
	}
	if t, _ := v.recoveryItem(d.Item); d.Action == recovery.Preserve && d.Cause != CauseKeptRelease && t.Integrated != nil {
		return fmt.Sprintf("%s's release keeps its worktree and branch until its plan's delivery, whose cleanup preserves them", d.Item)
	}
	return ""
}

// RetryRelease is the release, and its notices, legacy cleanup makes of
// done item id's session in v this pass (cleanupActions), as recovery
// retries it. false when legacy would not release it now: it never cuts
// short a turn legacy waits out.
func (v View) RetryRelease(id string) ([]Action, bool) {
	acts := slices.DeleteFunc(cleanupActions(v), func(a Action) bool { return a.Item != id })
	return acts, slices.ContainsFunc(acts, func(a Action) bool { return a.Kind == Release })
}

// cleanupEv is item it's cleanup as this View shows it, or nil when it is
// not done and no window of its name is orphaned.
func (v View) cleanupEv(it Item) *recovery.CleanupEv {
	var orphans []string
	for _, o := range v.orphans(it) {
		orphans = append(orphans, o.Generation)
	}
	if !it.open() || len(orphans) > 0 || it.ReleaseFailed != nil {
		ev := &recovery.CleanupEv{LandedAt: it.MergedAt, Head: it.MergedHead, Cleaned: it.Cleaned != nil, Orphans: orphans}
		if !it.MergedAt.IsZero() {
			ev.Landed = it.landed()
		}
		if it.Integrated != nil {
			ev.Head = it.Integrated.Commit
		}
		if s := it.Session; s != nil {
			ev.Worktree, ev.Branch = s.Worktree, s.Branch
		}
		var text []string
		if it.Cleaned != nil && it.Cleaned.Left != "" {
			text = append(text, "its cleanup report says it left: "+it.Cleaned.Left)
		}
		if f := it.ReleaseFailed; f != nil {
			ev.ReleaseFailing = f.Since
			text = append(text, "latest release error: "+f.Err)
		}
		ev.Untrusted = strings.Join(text, "\n")
		return ev
	}
	return nil
}
