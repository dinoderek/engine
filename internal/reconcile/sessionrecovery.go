package reconcile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The session class's incident causes: each way a live planner's or
// executor's session can stop making progress. Outside legacy, recovery
// handles each in place of the notice it ends in otherwise.
const (
	// CauseUnclaimed is a task's session that has not claimed its task
	// ClaimWait after it started.
	CauseUnclaimed = "session-unclaimed"
	// CauseStalled is a session waiting for input StallWait with no hard
	// stop or question raised.
	CauseStalled = "session-stalled"
	// CauseQuiet is a session working in a turn with no activity for
	// QuietWait.
	CauseQuiet = "session-quiet"
)

// SessionTrigger is the session class's detection: on the legacy rules'
// own terms, an unclaimed, stalled or quiet session of a planner or a
// task.
type SessionTrigger struct{}

// Class is session.
func (SessionTrigger) Class() recovery.Class { return recovery.Session }

// Observe is every session v shows unclaimed, stalled or quiet, as the
// legacy notices find them, whether or not they were told.
func (SessionTrigger) Observe(v View) []Observation {
	var out []Observation
	if o, ok := v.plannerStuck(); ok {
		out = append(out, o)
	}
	for _, t := range v.Tasks {
		if o, ok := v.taskStuck(t); ok {
			out = append(out, o)
		}
	}
	return out
}

// plannerStuck is the observation of the approved plan's live planner
// stalled or quiet, as planStep finds it.
func (v View) plannerStuck() (Observation, bool) {
	p := v.Root
	s := p.Session
	if p.State != "approved" || p.Current.State == "ended" || s == nil || !s.Live || s.Unknown {
		return Observation{}, false
	}
	switch {
	case !p.AtHardStop() && s.Waited(v.Now, StallWait):
		return sessionObservation(p, CauseStalled, "the planner "+s.Name), true
	case s.Quiet(v.Now, QuietWait):
		return sessionObservation(p, CauseQuiet, "the planner "+s.Name), true
	}
	return Observation{}, false
}

// taskStuck is the observation of task t's live session unclaimed,
// stalled or quiet, as stalls and quiets find it.
func (v View) taskStuck(t Item) (Observation, bool) {
	s := t.Session
	if _, probing := probeHit(v, t); probing || s == nil || !t.open() || t.Stopped || !s.Live || s.Unknown {
		return Observation{}, false
	}
	who := "its session " + s.Name
	switch {
	case s.Limited || s.APIKeyRejected || s.Waiting && s.ResetsAt > 0:
	case !t.claimed() && v.Now.Sub(s.Spawned) >= ClaimWait:
		return sessionObservation(t, CauseUnclaimed, who), true
	case t.claimed() && t.Merge == nil && !t.AtHardStop() && s.Waited(v.Now, StallWait):
		return sessionObservation(t, CauseStalled, who), true
	}
	if t.claimed() && s.Quiet(v.Now, QuietWait) {
		return sessionObservation(t, CauseQuiet, who), true
	}
	return Observation{}, false
}

// sessionObservation is cause's observation of item t's session, keyed by
// its current attempt. Its summary names the session's start, wait or
// last activity and what holds it, never an age: only a new wait, stretch
// of quiet or hold is new evidence.
func sessionObservation(t Item, cause, who string) Observation {
	s := *t.Session
	var summary string
	switch cause {
	case CauseUnclaimed:
		summary = fmt.Sprintf("%s (%s) on %s has not claimed the task since it started at %s; it is %s", who, t.ID, s.Host, stamp(s.Spawned), sessionDoing(s))
	case CauseStalled:
		summary = fmt.Sprintf("%s (%s) on %s has waited for input since %s with no question raised", who, t.ID, s.Host, stamp(s.WaitingSince))
		if why := handsOff(s); why != "" {
			summary += ": " + why
		}
	default:
		summary = fmt.Sprintf("%s (%s) on %s is working in a turn with no activity since %s", who, t.ID, s.Host, stamp(s.LastActivity))
	}
	return Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Session), Cause: cause, Target: t.ID, Generation: t.Current.ID},
		Attempt: t.Current.ID, Run: t.Current.RunID,
		Evidence: control.RecoveryEvidence{Summary: recovery.Clip(summary, recovery.MaxAnswerText), Refs: []string{"item:" + t.ID, "session:" + t.ID, "host:" + s.Host}}}
}

// sessionDoing is what a live session is doing, as its harness says.
func sessionDoing(s Session) string {
	switch {
	case s.AtDialog():
		return "held at a dialog"
	case s.Background:
		return "only in a background job"
	case s.Working:
		return "working"
	case s.Waiting:
		return "waiting for input"
	}
	return "in an unknown state"
}

// handsOff says why only the operator can move session s on, or is empty:
// it is held at a dialog, its wait follows a permission denial, the
// Permission hard stop, or its harness is signed out on its host. Recovery
// types nothing into it and hands its incident to the operator.
func handsOff(s Session) string {
	switch {
	case s.AtDialog():
		return "it is held at a dialog in its window, which only the operator answers"
	case s.Denied():
		d := s.Denial
		why := d.Decision
		if d.Reason != "" {
			why += ": " + d.Reason
		}
		return fmt.Sprintf("it waits after a denied permission request, the Permission hard stop: %s %s was %s", d.Tool, deniedInput(d.Input), why)
	case s.SignedOut:
		return signedOutIs(s.Host, s.Harness) + ", which only the operator signs in"
	}
	return ""
}

// OperatorOnly says why incident inc goes to the operator without a
// diagnosis, or is empty: its session is held at a dialog, waits after a
// permission denial, or has its harness signed out (handsOff). No action
// of recovery's is safe on it.
func (SessionTrigger) OperatorOnly(v View, inc control.Incident) string {
	t, ok := v.recoveryItem(inc.Target)
	if !ok || t.Session == nil || t.Current.ID != inc.Generation {
		return ""
	}
	if why := handsOff(*t.Session); why != "" {
		return recovery.Redact(t.Session.Name + ": " + why)
	}
	return ""
}

// Replaces drops the legacy notice of the observed session's attempt that
// its cause names: the claim or wait stall notice, or the quiet notice.
// The notice that a session ended before it claimed shares the stall key,
// but its session is no longer live, so nothing observes it.
func (SessionTrigger) Replaces(o Observation, a Action) bool {
	prefix := "stall/"
	if o.Cause == CauseQuiet {
		prefix = "quiet/"
	}
	return a.Kind == Notice && a.Item == o.Target && a.Attempt == o.Attempt && strings.HasPrefix(a.Key, prefix+o.Attempt+"/")
}

// Verified reports whether applied action a of incident inc has met its
// success signal: a restart or move by View.Replaced; a wake by progress
// only the session can make, on the server's own records: it claimed its
// task, for an unclaimed one, or wrote an update after the wake's intent.
// Its transcript's activity is no signal: the pointer typed in to wake it
// moves that, and its host's clock is not the server's.
func (SessionTrigger) Verified(v View, inc control.Incident, a control.RecoveryAction) (bool, string) {
	if recovery.Action(a.Action) != recovery.Wake {
		return v.Replaced(inc.Target, a)
	}
	t, ok := v.recoveryItem(inc.Target)
	switch {
	case !ok:
		return false, inc.Target + " is no longer in its plan"
	case t.Current.ID != a.Seen.Attempt:
		return false, fmt.Sprintf("%s's execution changed since the wake", t.ID)
	case inc.Cause == CauseUnclaimed && t.claimed():
		return true, t.ID + "'s session claimed the task"
	case t.Wrote > a.Seen.Update:
		return true, fmt.Sprintf("%s's session wrote update %d after the wake", t.ID, t.Wrote)
	}
	return false, fmt.Sprintf("%s's session has written nothing to the server since the wake", t.ID)
}

// Recheck refuses a decision on an item whose session is no longer
// observed for the incident's cause, and a wake of a session that does
// not take one now (Wakes).
func (SessionTrigger) Recheck(v View, d Decision) string {
	t, ok := v.recoveryItem(d.Item)
	if d.Item == "" || !ok {
		return ""
	}
	if !slices.ContainsFunc(SessionTrigger{}.Observe(v), func(o Observation) bool { return o.Target == t.ID && o.Cause == d.Cause }) {
		return fmt.Sprintf("%s's session is no longer observed for %s", t.ID, d.Cause)
	}
	if d.Action == recovery.Wake {
		return v.Wakes(t.ID)
	}
	return ""
}

// Wakes says why recovery may not wake item id's session now, or is empty
// when it may: the session must be live and idle, taking typed input
// without cutting into a turn, at no dialog, permission denial or signed
// out harness, its item at no hard stop or question, not stopped, and not
// waiting on its merge or a cleanup. Whatever a decision says, nothing is
// typed into any other.
func (v View) Wakes(id string) string {
	t, ok := v.recoveryItem(id)
	s := t.Session
	switch {
	case !ok:
		return id + " is no longer in plan " + v.Root.ID
	case s == nil || !s.Live || s.Unknown:
		return t.ID + " has no live session to wake"
	case t.AtHardStop():
		return t.ID + " waits on the operator at a hard stop or question"
	case t.Stopped:
		return "the operator stopped " + t.ID
	case handsOff(*s) != "":
		return t.ID + "'s session is not woken: " + handsOff(*s)
	case !s.Idle():
		return t.ID + "'s session is not idle: typing would cut into a turn"
	case t.Merge != nil:
		return t.ID + " waits on its merge"
	case v.Fleet.Parked[t.Current.ID]:
		return t.ID + "'s session is parked for its cleanup"
	}
	return ""
}

// SessionCause says what holds a session for cause.
func SessionCause(cause string) string {
	switch cause {
	case CauseUnclaimed:
		return fmt.Sprintf("your session has not claimed its task within %d minutes of starting", int(ClaimWait.Minutes()))
	case CauseStalled:
		return "your session has waited for input with no question raised"
	case CauseQuiet:
		return fmt.Sprintf("your session has shown no activity for %d minutes", int(QuietWait.Minutes()))
	}
	return cause
}
