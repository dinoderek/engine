package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The dispatch class's incident causes: each way an item can be kept from
// starting. Outside legacy, recovery handles each in place of the notice or
// question it ends in otherwise, or of an indefinite wait.
const (
	// CauseRefused is a dispatch its host keeps refusing, retried each pass:
	// a transient refusal, or any refusal of a planner's.
	CauseRefused = "dispatch-refused"
	// CauseHeld is a ready task placement holds back with nowhere to start:
	// no host and harness could take it with every slot free, or a pair
	// that refused or cannot launch is all that keeps it.
	CauseHeld = "start-held"
	// CauseStale is a reserved dispatch that has not launched and is not
	// replayed: its host's run records cannot be read, or its key is not
	// ready.
	CauseStale = "reservation-stale"
	// CauseUncertain is a dispatch whose launch outcome is unknown: its
	// window may be open whatever its host shows next.
	CauseUncertain = "launch-uncertain"
)

// DispatchWait is how long a dispatch may stay refused, reserved or of
// unknown outcome before recovery looks at it: the refused-launch
// question's wait. A ready task held is a confirmed fault, looked at once
// seen.
const DispatchWait = control.RefusedAskAfter

// DispatchTrigger is the dispatch class's detection: a planner's or task's
// dispatch kept from launching, and a ready task kept from starting.
type DispatchTrigger struct{}

// Class is dispatch.
func (DispatchTrigger) Class() recovery.Class { return recovery.Dispatch }

// Observe is every dispatch v shows kept from launching, and every ready
// task kept from starting, past their wait. A held or stopped item, and a
// refused dispatch the operator stopped or moved, is the operator's.
func (DispatchTrigger) Observe(v View) []Observation {
	var out []Observation
	for _, t := range v.items() {
		if o, ok := v.reserved(t); ok {
			out = append(out, o)
		}
	}
	cands, placed := placements(v)
	for i, p := range placed {
		if o, ok := v.held(cands[i], p); ok {
			out = append(out, o)
		}
	}
	return out
}

// reserved is the observation of item t's dispatch kept from launching:
// its outcome unknown, refused, or reserved unlaunched, past DispatchWait.
func (v View) reserved(t Item) (Observation, bool) {
	at := t.Current
	if !t.open() || t.Held || t.Stopped || at.State != "dispatching" || at.Ending != "" {
		return Observation{}, false
	}
	since, cause, what := at.Started, CauseStale, "has stayed reserved without launching"
	switch {
	case at.Launching || at.Unresolved:
		cause, what = CauseUncertain, "has an unknown launch outcome"
	case control.RefusedDispatch(at):
		since, cause, what = at.RefusedSince, CauseRefused, fmt.Sprintf("has been refused (%s)", at.RefusalCause)
	}
	if v.Now.Sub(since) < DispatchWait {
		return Observation{}, false
	}
	summary := fmt.Sprintf("%s's dispatch %s to %s with %s %s since %s", t.ID, at.ID, at.Host, at.Harness, what, stamp(since))
	return dispatchObservation(t, cause, summary, "host:"+at.Host), true
}

// held is the observation of ready task t that placement p holds back
// with nowhere to start: nothing could take it with every slot free, or a
// pair that cannot launch it, or refused it for the host's own setup,
// would take it but for that. Each is a confirmed fault, observed at once:
// a refused pair's hold ends with RefusedHold, and each dispatch it
// refuses again is a new generation, whose budget carries over. A wait
// for slots, a readiness probe or a usage limit is no fault.
func (v View) held(t Item, p Placement) (Observation, bool) {
	switch {
	case p.Wait == "" || t.Kind != "task" || t.Stopped:
		return Observation{}, false
	case p.Notify:
		return dispatchObservation(t, CauseHeld, t.ID+" cannot start on any host and harness, even with every slot free", "item:"+t.ID), true
	case len(p.Refusing) == 0:
		return Observation{}, false
	}
	r, what := p.Refusing[0], "cannot launch"
	if !r.Since.IsZero() {
		what = "refused to launch"
	}
	return dispatchObservation(t, CauseHeld, fmt.Sprintf("%s cannot start: %s %s %s, which would take it", t.ID, r.Host, what, r.Harness), "host:"+r.Host), true
}

// DispatchCause says what kept a dispatch or task from starting, for
// cause.
func DispatchCause(cause string) string {
	switch cause {
	case CauseRefused:
		return "its host kept refusing to launch it"
	case CauseHeld:
		return "nowhere could start it"
	case CauseStale:
		return "it stayed reserved without launching"
	case CauseUncertain:
		return "its launch outcome stayed unknown"
	}
	return cause
}

// dispatchObservation is cause's observation on item t, of its current
// attempt, or none: a held task's last attempt has ended. Its summary
// names the attempt, pair and time, never a count or the host's text, so
// only a new dispatch, pair or cause is new evidence.
func dispatchObservation(t Item, cause, summary string, refs ...string) Observation {
	return Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Dispatch), Cause: cause, Target: t.ID, Generation: t.Current.ID},
		Attempt: t.Current.ID, Run: t.Current.RunID,
		Evidence: control.RecoveryEvidence{Summary: summary, Refs: append([]string{"item:" + t.ID}, slices.DeleteFunc(refs, func(r string) bool { return r == "item:"+t.ID })...)}}
}

// stamp is t as an incident's summary shows it.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Replaces drops the notice that a task cannot start on any host while
// recovery handles its hold. The rest of the class's legacy handling, the
// 30-minute refusal notice and the refused-launch question, is held back
// where it is made, on the same terms (Coordinator.recovers).
func (DispatchTrigger) Replaces(o Observation, a Action) bool {
	return o.Cause == CauseHeld && a.Kind == Notice && a.Item == o.Target && strings.HasPrefix(a.Key, "placement/")
}

// Verified reports whether incident inc's item has started since: its
// current attempt runs, or it is done. Recovery never launches an item
// itself, so that is always progress it did not make: an ended dispatch,
// a reconciled one or a new reservation is not.
func (DispatchTrigger) Verified(v View, inc control.Incident, _ control.RecoveryAction) (bool, string) {
	t, ok := v.recoveryItem(inc.Target)
	switch {
	case !ok:
		return false, inc.Target + " is no longer in its plan"
	case t.State == "done":
		return true, t.ID + " is done"
	case !t.open():
		return true, t.ID + " was dropped"
	case t.Current.State == "running":
		return true, fmt.Sprintf("%s started on %s with %s as %s", t.ID, t.Current.Host, t.Current.Harness, t.Current.ID)
	}
	return false, fmt.Sprintf("%s has not started: its current attempt %s is %s", t.ID, orNone(t.Current.ID), orNone(t.Current.State))
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// Recheck refuses a decision on an item no longer kept from starting for
// the incident's cause, and a reassign or reconcile its item does not
// allow now (Reassignable, Reconcilable).
func (DispatchTrigger) Recheck(v View, d Decision) string {
	t, ok := v.recoveryItem(d.Item)
	if d.Item == "" || !ok {
		return ""
	}
	if !slices.ContainsFunc(DispatchTrigger{}.Observe(v), func(o Observation) bool { return o.Target == t.ID && o.Cause == d.Cause }) {
		return fmt.Sprintf("%s is no longer kept from starting for %s", t.ID, d.Cause)
	}
	switch d.Action {
	case recovery.Reassign:
		return v.Reassignable(t)
	case recovery.Reconcile:
		return v.Reconcilable(t)
	}
	return ""
}

// Reassignable says why recovery may not reassign item t's dispatch now,
// or is empty when it may: t is a task whose dispatch is reserved, with no
// launch in flight or of unknown outcome and no stop or move of the
// operator's to end it, and placement, avoiding the dispatch's host and
// harness, could take it elsewhere with every slot free. Its pinned
// harness, key, capabilities and move hold as placement holds them. An
// unknown outcome never lets a second worker start.
func (v View) Reassignable(t Item) string {
	at := t.Current
	switch {
	case t.Kind != "task":
		return "a planner starts only on the coordinator's host, with its plan's harness"
	case at.State != "dispatching":
		return t.ID + " has no reserved dispatch to reassign"
	case at.Launching || at.Unresolved:
		return fmt.Sprintf("%s's launch outcome is unknown: its window may be open, so it is never reassigned", t.ID)
	case at.Ending != "":
		return fmt.Sprintf("the operator's %s ends %s's dispatch", at.Ending, t.ID)
	}
	// The move the dispatch follows (Item.Moved) pins it as it will once
	// the dispatch ends refused.
	if p := v.Fleet.without(at.Host, at.Harness).Place([]Want{want(t)})[0]; p.Notify {
		return fmt.Sprintf("no other host and harness can take %s: %s", t.ID, p.Wait)
	}
	return ""
}

// without is f with harness gone from host's harnesses: placement on it
// finds the host does not run the harness.
func (f Fleet) without(host, harness string) Fleet {
	f.Hosts = slices.Clone(f.Hosts)
	for i, h := range f.Hosts {
		if h.Name == host {
			f.Hosts[i].Harnesses = slices.DeleteFunc(slices.Clone(h.Harnesses), func(n string) bool { return n == harness })
		}
	}
	return f
}

// Reconcilable says why recovery may not end item t's dispatch as never
// launched, or is empty when it may: by the rule of the operator's attempt
// reconcile, t is a task whose dispatch is reserved, and this pass read
// its host, run records included, and found no window of its name and no
// record of its run (DispatchLeftNothing).
func (v View) Reconcilable(t Item) string {
	at := t.Current
	h, ok := v.Fleet.Host(at.Host)
	switch {
	case t.Kind != "task":
		return "a planner's dispatch is retried each pass, never reconciled"
	case at.State != "dispatching":
		return t.ID + " has no reserved dispatch to reconcile"
	case !ok:
		return fmt.Sprintf("host %s is not configured", at.Host)
	case h.Unreachable != "":
		return fmt.Sprintf("host %s could not be read, so the launch may be in place", at.Host)
	case h.Status.RunsError != "":
		return fmt.Sprintf("host %s's run records are unreadable", at.Host)
	}
	return DispatchLeftNothing(h.Status.Windows, h.Status.Runs, t.Name, at)
}
