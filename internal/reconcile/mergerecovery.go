package reconcile

import (
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The merge class's incident causes: each bound a merge request or a
// finalisation turn can outstay. Outside legacy, recovery handles each in
// place of the refusal or release it ends in otherwise.
const (
	// CauseRefresh is a refresh not requested again within its turn,
	// extensions included.
	CauseRefresh = "refresh-overdue"
	// CauseChecks is a head whose checks stayed pending past ChecksWait.
	CauseChecks = "checks-pending"
	// CauseMergeable is a head whose mergeability stayed unknown past
	// MergeableWait.
	CauseMergeable = "mergeable-unknown"
	// CauseHost is a head whose task's host stayed unreachable past
	// HostWait.
	CauseHost = "host-unreachable"
	// CauseGh is a head whose merge calls failed GhFailures times in a row.
	CauseGh = "gh-failures"
	// CauseFinalTurn is a finalisation turn held past its deadline.
	CauseFinalTurn = "final-turn-overdue"
)

// QueueCauses are the causes a merge queue entry can be held for.
var QueueCauses = []string{CauseRefresh, CauseChecks, CauseMergeable, CauseHost, CauseGh}

// mergeCauses say, per cause, what bound was outstayed; what the
// executor does about it when the queue refuses the request; and what
// recovery advises it while the request is held.
var mergeCauses = map[string]struct{ what, fix, advice string }{
	CauseRefresh: {"it was not refreshed within its turn", "Merge the default branch in, rerun the gates and the fresh review and push",
		"Merge the default branch in, rerun the gates and the fresh review, push and request the merge again"},
	CauseChecks: {"its checks stayed pending past " + ChecksWait.String(), "Find out why the checks do not finish, fix it and push",
		"Find out why the checks do not finish, fix it, push and request the merge again"},
	CauseMergeable: {"GitHub did not work out whether it is mergeable within " + MergeableWait.String(), "Merge the default branch in, rerun the gates and the fresh review and push",
		"Merge the default branch in, rerun the gates and the fresh review, push and request the merge again"},
	CauseHost: {"its host stayed unreachable past " + HostWait.String(), "The operator is told; wait until the host is back",
		"Nothing is yours to push: wait for the host to answer, and tell the operator with engine ask if you know why it does not"},
	CauseGh: {fmt.Sprintf("its merge calls failed %d times in a row", GhFailures), "The operator is told to check gh auth status and engine setup there; wait until they have",
		"Nothing is yours to push: gh fails on its host; tell the operator with engine ask if you know why"},
	CauseFinalTurn: {"its finalisation turn passed its deadline", "",
		"Bring the plan's final PR current and green and request its delivery again, or release the turn with engine task final-release if you cannot"},
}

// mergeFix is what the executor does about cause when its request is
// refused.
func mergeFix(cause string) string {
	if c, ok := mergeCauses[cause]; ok && c.fix != "" {
		return c.fix
	}
	return "Fix it"
}

// MergeAdvice is what recovery advises the executor about cause while it
// holds the request or turn.
func MergeAdvice(cause string) string {
	if c, ok := mergeCauses[cause]; ok {
		return c.advice
	}
	return "Fix what holds it and request the merge again"
}

// MergeCause says what bound cause is.
func MergeCause(cause string) string {
	if c, ok := mergeCauses[cause]; ok {
		return c.what
	}
	return cause
}

// MergeTrigger is the merge class's detection: a task whose merge queue
// entry the queue holds overdue, or that holds its repository's
// finalisation turn past its deadline, in review. The queue and the turn's
// sweep hold each only while recovery handles it, on the same terms.
type MergeTrigger struct{}

// Class is merge.
func (MergeTrigger) Class() recovery.Class { return recovery.Merge }

// Observe is every overdue merge request and finalisation turn in v.
func (MergeTrigger) Observe(v View) []Observation {
	var out []Observation
	for _, t := range v.Tasks {
		if o, ok := overdueEntry(t); ok {
			out = append(out, o)
		}
		if o, ok := overdueTurn(v.Now, t); ok {
			out = append(out, o)
		}
	}
	return out
}

// overdueEntry is task t's held merge request's observation. Its summary
// names the request and the bound, never the queue's latest reading, so
// only a new request or bound is new evidence.
func overdueEntry(t Item) (Observation, bool) {
	e := t.Queue
	if e == nil || e.Plan != "" || e.Overdue == "" || t.State != "in-review" {
		return Observation{}, false
	}
	return mergeObservation(t, e.Overdue, requestRef(e.Request), fmt.Sprintf("merge request %d for %s at %s outstayed its bound: %s", e.Request, e.PR, e.Head, e.Overdue)), true
}

// overdueTurn is the observation of the finalisation turn task t holds
// past its deadline while in review.
func overdueTurn(now time.Time, t Item) (Observation, bool) {
	h := t.FinalTurn
	if h == nil || now.Before(h.Deadline) || t.State != "in-review" || h.Attempt != t.Current.ID {
		return Observation{}, false
	}
	return mergeObservation(t, CauseFinalTurn, turnRef(h.Asked), fmt.Sprintf("the finalisation turn of %s, granted %s, passed its deadline %s after %d extensions",
		h.Plan, h.Granted.UTC().Format(time.RFC3339), h.Deadline.UTC().Format(time.RFC3339), h.Extensions)), true
}

// mergeObservation is cause's observation on task t, of its current
// execution, held is the request or turn it holds (requestRef, turnRef).
func mergeObservation(t Item, cause, held, summary string) Observation {
	return Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Merge), Cause: cause, Target: t.ID, Generation: t.Current.ID},
		Attempt: t.Current.ID, Run: t.Current.RunID,
		Evidence: control.RecoveryEvidence{Summary: summary, Refs: []string{"item:" + t.ID, held}}}
}

// requestRef and turnRef are the evidence references of a held merge
// request and of a held finalisation turn, by the update that asked.
func requestRef(id int) string { return fmt.Sprintf("request:%d", id) }
func turnRef(id int) string    { return fmt.Sprintf("turn:%d", id) }

// Replaces is false: the merge class's legacy handling is the queue's and
// the turn's sweep's, which hold their give-ups themselves while recovery
// handles them, never a pass action.
func (MergeTrigger) Replaces(Observation, Action) bool { return false }

// Verified reports whether incident inc's task made progress past what it
// held in v: the task left review or runs a new attempt, or the request or
// turn the incident holds is gone or renewed, as a merge, a rework or a new
// request leaves it. A reading back within bounds, or another bound, on the
// same request is no progress: progress resets the subject's budget, so a
// flapping reading must never count. Recovery's own success is never
// assumed.
func (MergeTrigger) Verified(v View, inc control.Incident, _ control.RecoveryAction) (bool, string) {
	t, ok := v.recoveryItem(inc.Target)
	switch {
	case !ok:
		return true, inc.Target + " is no longer in its plan"
	case t.State != "in-review":
		return true, fmt.Sprintf("%s is %s", t.ID, t.State)
	case t.Current.ID != inc.Generation:
		return true, fmt.Sprintf("%s runs a new attempt %s", t.ID, t.Current.ID)
	}
	held, now := heldRef(inc), currentRef(t, inc.Cause)
	switch {
	case now == "":
		return true, fmt.Sprintf("%s no longer holds %s", t.ID, held)
	case now != held:
		return true, fmt.Sprintf("%s renewed %s as %s", t.ID, held, now)
	}
	return false, fmt.Sprintf("%s still holds %s", t.ID, held)
}

// heldRef is the request or turn incident inc holds: its newest such
// reference.
func heldRef(inc control.Incident) string {
	for i := len(inc.Evidence.Refs) - 1; i >= 0; i-- {
		if r := inc.Evidence.Refs[i]; strings.HasPrefix(r, "request:") || strings.HasPrefix(r, "turn:") {
			return r
		}
	}
	return ""
}

// currentRef is the merge request, or for CauseFinalTurn the turn, task t
// holds now on its current attempt, or "".
func currentRef(t Item, cause string) string {
	if cause == CauseFinalTurn {
		if h := t.FinalTurn; h != nil && h.Attempt == t.Current.ID {
			return turnRef(h.Asked)
		}
		return ""
	}
	if e := t.Queue; e != nil && e.Plan == "" {
		return requestRef(e.Request)
	}
	return ""
}

// Recheck refuses a wake or rework of a task no longer in review with an
// overdue merge request or turn: the executor answered meanwhile.
func (MergeTrigger) Recheck(v View, d Decision) string {
	t, ok := v.recoveryItem(d.Item)
	if d.Item == "" || !ok {
		return ""
	}
	_, entry := overdueEntry(t)
	_, turn := overdueTurn(v.Now, t)
	if !entry && !turn {
		return fmt.Sprintf("%s's merge request or finalisation turn is no longer overdue", t.ID)
	}
	return ""
}

// MergeProbe runs probe d.Probe on d's target from what v holds: the
// queue's latest reading of a task's PR, its checks and mergeability,
// which the queue renews every CheckEvery while it holds the request; or a
// host's status as this pass read it.
func (v View) MergeProbe(d Decision) recovery.ProbeResult {
	r := recovery.ProbeResult{Name: d.Probe, Target: d.Target.ID, At: v.Now}
	switch d.Probe {
	case recovery.PRChecks:
		t, ok := v.recoveryItem(d.Target.ID)
		switch {
		case !ok || t.Queue == nil:
			r.Untrusted = d.Target.ID + " has no merge request in the queue"
		case t.Queue.CheckedAt.IsZero():
			r.Untrusted = "the queue has not called the PR's host yet"
		default:
			e := t.Queue
			r.OK = true
			r.Untrusted = fmt.Sprintf("phase %s; last merge call %s; next call %s; reading: %s",
				e.Phase, e.CheckedAt.UTC().Format(time.RFC3339), e.CheckedAt.Add(CheckEvery).UTC().Format(time.RFC3339), e.Reason)
		}
	case recovery.HostStatus:
		h, ok := v.Fleet.Host(d.Target.ID)
		switch {
		case !ok:
			r.Untrusted = d.Target.ID + " is not in hosts.toml"
		case h.Unreachable != "":
			r.Untrusted = "unreachable this pass: " + h.Unreachable
		default:
			r.OK = true
			r.Untrusted = fmt.Sprintf("reachable; %d free slots; %d live windows; %s", h.FreeSlots, len(h.Live), h.Unready())
		}
	default:
		r.Untrusted = fmt.Sprintf("the merge class runs no %s probe", d.Probe)
	}
	return r
}
