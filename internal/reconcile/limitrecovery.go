package reconcile

import (
	"fmt"
	"slices"

	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// LimitTrigger follows an exhaustion spell, including a death or a failed
// continue, under one incident per execution.
type LimitTrigger struct{}

func (LimitTrigger) Class() recovery.Class { return recovery.Limit }

// LimitObservation describes the current spell for an eligible item.
func LimitObservation(t Item) (Observation, bool) {
	at, s := t.Current, t.Session
	if at.ID == "" || t.Stopped || t.Held || t.Kind == "plan" && t.State != "approved" ||
		t.Kind == "task" && t.State == "failed" || !limitObserved(t) {
		return Observation{}, false
	}
	ref := "item:" + t.ID
	if s != nil {
		ref = "session:" + t.ID
	}
	return Observation{IncidentKey: LimitKey(t.ID, at.ID), Attempt: at.ID, Run: at.RunID,
		Evidence: control.RecoveryEvidence{Refs: []string{ref}}}, true
}

// LimitKey names an item's exhaustion spell on a particular attempt.
func LimitKey(item, attempt string) control.IncidentKey {
	return control.IncidentKey{Class: string(recovery.Limit), Cause: "usage-limit", Target: item, Generation: attempt}
}

func limitObserved(t Item) bool {
	s := t.Session
	if t.State == "done" {
		return s != nil && s.Live && !s.Unknown && (liveLimit(*s) || s.APIKeyRejected)
	}
	return endedAtLimit(t) || recoveringLimitMove(t.Current) || rejectedKeyDeath(t) || s != nil && !s.Unknown &&
		(s.DiedAtLimit || s.Live && (liveLimit(*s) || s.APIKeyRejected))
}

func endedAtLimit(t Item) bool {
	return t.Current.State == "ended" && t.Current.Limited && t.Current.Reason == control.EndVanished
}

func recoveringLimitMove(at control.Attempt) bool {
	return at.Moved() && at.Recovery != "" && at.MoveHost != "" && (at.MoveHost != at.Host || at.MoveHarness != at.Harness)
}

func rejectedKeyDeath(t Item) bool {
	return t.Current.State == "ended" && t.Current.APIKeyName != "" && t.Current.APIKeyRejected &&
		(t.Current.Reason == control.EndVanished || t.Current.Reason == control.EndEarlyDeath)
}

func liveLimit(s Session) bool { return s.Limited || s.Waiting && s.ResetsAt > 0 }

// ItemForLimit returns the item identified by a limit observation.
func (v View) ItemForLimit(id string) Item {
	t, _ := v.recoveryItem(id)
	return t
}

func (LimitTrigger) Observe(v View) []Observation {
	var out []Observation
	for _, t := range v.items() {
		if o, ok := LimitObservation(t); ok {
			o.Evidence.Summary = v.limitSummary(t)
			out = append(out, o)
		}
	}
	return out
}

func (v View) limitSummary(t Item) string {
	at, s := t.Current, t.Session
	billing := "subscription"
	if at.APIKeyName != "" {
		billing = "named API key, pinned to its harness"
	}
	state := "exhausted"
	switch {
	case limitRejected(t):
		state = "the named key was rejected; only escalation is safe"
	case recoveringLimitMove(at):
		state = "waiting for the replacement to claim"
		if wait := v.MoveWait(t); wait != "" {
			state += "; " + wait
		}
	case endedAtLimit(t) || s != nil && s.DiedAtLimit:
		state = "the execution died at the limit"
		if l, ok := v.Fleet.limitFor(at.Host, at.Harness); ok && l.Probes > 0 && at.APIKeyName == "" {
			state += fmt.Sprintf(" after %d failed probes of the host and harness", l.Probes)
		}
	case limitStuck(t, v.Now):
		state = "still limited after continue; only escalation is safe"
	}
	next := limitRetryAt(t)
	timing := "resume is due"
	switch {
	case next.IsZero():
		timing = "resume time is unknown"
	case next.After(v.Now):
		timing = "recheck at " + next.UTC().Format(time.RFC3339)
	}
	host, harness, ok := v.LimitDestination(t.ID)
	move := "no eligible move"
	if ok {
		move = "eligible move to " + host + " using " + harness
	}
	return fmt.Sprintf("%s: %s; %s; %s", billing, state, timing, move)
}

// Replaces keeps legacy typing and far/stuck notices out of an auto spell.
// Recording a confirmed death and releasing a failed probe still happen.
func (LimitTrigger) Replaces(o Observation, a Action) bool {
	return a.Item == o.Target && a.Attempt == o.Attempt &&
		(a.Kind == Resume || a.Kind == Notice && strings.HasPrefix(a.Key, "limit/"))
}

// LimitDestination selects a readable host with free, eligible capacity
// for the same billing source. A move always releases the old writer first.
func (v View) LimitDestination(id string) (host, harness string, ok bool) {
	t, found := v.recoveryItem(id)
	if !found || t.Kind != "task" || !t.open() || t.Current.Window == "" || t.Current.APIKeyName == "" && t.APIKeyName != "" || limitRejected(t) || limitStuck(t, v.Now) {
		return "", "", false
	}
	f := v.Fleet
	s := t.Session
	if !endedAtLimit(t) && (s == nil || s.Unknown || s.Dialog || !s.Live && !s.DiedAtLimit) {
		return "", "", false
	}
	return f.pickLimitRoom(t, t.Current.APIKeyName != "" || t.Harness != "", nil, func(h HostLoad, name string) bool {
		_, recorded := f.limitFor(h.Name, name)
		key := t.Current.APIKeyName
		return h.Unreachable != "" || h.Status.RunsError != "" ||
			key == "" && (recorded || f.nearFull(name)) || h.limitedUsing(name, key)
	})
}

// LimitResumeAction builds the live resume from the observed window only.
func (v View) LimitResumeAction(id string) (Action, bool) {
	t, ok := v.recoveryItem(id)
	if !ok || !canResumeLimit(t, v.Now) || t.Session == nil || !t.Session.Live || t.Session.Dialog ||
		t.Session.WindowID == "" || !t.Session.ResumeAt.IsZero() && t.Session.ResetsAt > 0 {
		return Action{}, false
	}
	s := *t.Session
	return Action{Kind: Resume, Item: t.ID, Attempt: t.Current.ID, ResetsAt: s.ResetsAt, Session: s}, true
}

func limitRejected(t Item) bool {
	if t.Session != nil {
		return t.Session.APIKeyRejected
	}
	return t.Current.APIKeyName != "" && t.Current.APIKeyRejected
}

// LimitNeedsOperator is a conclusive fault for which retrying cannot help.
func (v View) LimitNeedsOperator(id string) bool {
	t := v.ItemForLimit(id)
	return limitRejected(t) || limitStuck(t, v.Now)
}

// LimitReset returns the item's known reset, when it is still ahead.
func (v View) LimitReset(id string) time.Time {
	t := v.ItemForLimit(id)
	reset := t.Current.ResetsAt
	if t.Session != nil {
		reset = t.Session.ResetsAt
	}
	if !epoch(reset).After(v.Now) {
		return time.Time{}
	}
	return epoch(reset)
}

func limitStuck(t Item, now time.Time) bool {
	s := t.Session
	return s != nil && liveLimit(*s) && !s.ResumeAt.IsZero() && now.Sub(s.ResumeAt) >= resumeWait
}

func limitRetryAt(t Item) time.Time {
	at, s := t.Current, t.Session
	if endedAtLimit(t) {
		return LimitDeathRetryAt(at)
	}
	if s == nil {
		return time.Time{}
	}
	if s.ResetsAt > 0 {
		return epoch(s.ResetsAt)
	}
	if from := laterLimitObservation(s); !from.IsZero() {
		return from.Add(ProbeEvery)
	}
	return time.Time{}
}

// LimitDeathRetryAt is the earliest redispatch on the old host and harness.
func LimitDeathRetryAt(at control.Attempt) time.Time {
	if KnownReset(at.ResetsAt, at.Ended) {
		return epoch(at.ResetsAt).Add(ResumeDelay)
	}
	return at.Ended.Add(ProbeEvery)
}

func laterLimitObservation(s *Session) time.Time {
	if s.ResumeAt.After(s.LimitedSince) {
		return s.ResumeAt
	}
	return s.LimitedSince
}

func canResumeLimit(t Item, now time.Time) bool {
	next := limitRetryAt(t)
	return !next.IsZero() && !now.Before(next) && !limitRejected(t) && !limitStuck(t, now) &&
		(endedAtLimit(t) || t.Session != nil && liveLimit(*t.Session))
}

// Recheck guards every intervention with the latest limit state and capacity.
func (LimitTrigger) Recheck(v View, d Decision) string {
	t, ok := v.recoveryItem(d.Item)
	if !ok || !limitObserved(t) || d.Mode == recovery.Auto && t.Session != nil && t.Session.LimitAsked {
		return "the item is no longer at a usage limit"
	}
	if h, ok := v.Fleet.Host(t.Current.Host); !ok || h.Unreachable != "" || h.Status.RunsError != "" {
		return "the current host has no complete read"
	}
	if limitRejected(t) || limitStuck(t, v.Now) {
		return "the credential was rejected or the session is still limited after continue"
	}
	switch d.Action {
	case recovery.Move:
		if _, _, ok := v.LimitDestination(t.ID); !ok {
			return "no eligible host has room for the limited task"
		}
	case recovery.Resume:
		if _, live := v.LimitResumeAction(t.ID); !live && (!endedAtLimit(t) || !canResumeLimit(t, v.Now)) {
			return "the session cannot be resumed now"
		}
	}
	return ""
}

// Verified needs an observed return to work, or a claimed replacement. An additional failed probe does not reset budgets.
func (LimitTrigger) Verified(v View, inc control.Incident, a control.RecoveryAction) (bool, string) {
	t, ok := v.recoveryItem(inc.Target)
	if ok && t.Session != nil && t.Session.Live && !t.Session.Unknown && !liveLimit(*t.Session) && !t.Session.APIKeyRejected {
		same := t.Current.ID == a.Seen.Attempt
		if same && a.Action == string(recovery.Resume) || !same && t.Claimed {
			return true, "the session is live and no longer limited"
		}
	}
	return false, "no active session has recovered from the usage limit"
}

// IncidentSeats excludes a subscription pair that just died at a limit,
// even before its persisted limit is visible in the fleet read.
func (v View) IncidentSeats(inc control.Incident) []Seat {
	seats := v.Fleet.DiagnosisSeats()
	if inc.Class != string(recovery.Limit) {
		return seats
	}
	t := v.ItemForLimit(inc.Target)
	at := t.Current
	if at.APIKeyName == "" && (t.Session != nil && t.Session.DiedAtLimit || endedAtLimit(t) && v.Now.Before(limitRetryAt(t))) {
		return slices.DeleteFunc(seats, func(s Seat) bool { return s.Host == at.Host && s.Harness == at.Harness })
	}
	return seats
}
