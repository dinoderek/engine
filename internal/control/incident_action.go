package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// recordAction records an action before it is applied: a proposal in
// ModeAdvise, else the intent to apply it, which holds its target until it
// settles, counts as an intervention, and keeps what it saw of the target
// for the apply check.
func recordAction(tx *Tx, inc *Incident, in IncidentRequest, now time.Time) error {
	if err := checkAction(inc, in.Action); err != nil {
		return err
	}
	a := *in.Action
	a.Status, a.Recorded, a.Applied, a.Settled, a.Result, a.Seen = ActionProposed, now, time.Time{}, time.Time{}, "", ActionSeen{}
	if a.Mode != ModeAdvise {
		a.Status, a.Seen = ActionIntent, seen(tx, *inc, a.Target)
		if err := hold(tx, inc, a, in.Limit); err != nil {
			return err
		}
	}
	inc.Actions = append(inc.Actions, a)
	return nil
}

// checkAction refuses an action without its key, action, target and mode,
// with a key already recorded, a round the incident lacks, or fields over
// their bounds.
func checkAction(inc *Incident, a *RecoveryAction) error {
	switch {
	case a == nil || a.Key == "" || a.Action == "" || a.Target == "" || a.Mode == "":
		return problem(400, "an action has its key, action, target and mode")
	case slices.ContainsFunc(inc.Actions, func(x RecoveryAction) bool { return x.Key == a.Key }):
		return problem(409, "action %s is already recorded", a.Key)
	case a.Round != "" && !slices.ContainsFunc(inc.Rounds, func(x RecoveryRound) bool { return x.Key == a.Round }):
		return problem(404, "unknown round %s", a.Round)
	case len(inc.Actions) >= maxEntries:
		return problem(409, "incident %s has recorded %d actions, its most", inc.ID, maxEntries)
	}
	if err := identifiers(a.Key, a.Action, a.Target, a.Mode); err != nil {
		return err
	}
	for field, text := range map[string]string{"reason": a.Reason, "success signal": a.Success} {
		if err := bounded(field, text); err != nil {
			return err
		}
	}
	return checkEvidence("", a.Evidence)
}

// hold refuses an intervention while another is in flight in its incident,
// on its target, or across its host: on an item, one on the item's host
// holds it; on a host, one on the host or any item there. Else, unless the
// budget has spent limit interventions, it counts the intervention and its
// action.
func hold(tx *Tx, inc *Incident, a RecoveryAction, limit *int) error {
	if target, _ := inc.acting(); target != "" {
		return problem(409, "incident %s has an intervention in flight on %s", inc.ID, target)
	}
	if other, ok := tx.IncidentActingOn(a.Target); ok {
		return problem(409, "incident %s has an intervention in flight on %s", other.ID, a.Target)
	}
	if err := holdHost(tx, a); err != nil {
		return err
	}
	b := tx.RecoveryBudget(inc.Class, inc.subject())
	if spent(limit, b.Interventions) {
		return problem(409, "the %s budget of %s has spent its %d interventions", inc.Class, inc.subject(), *limit)
	}
	b.Interventions++
	if b.Actions == nil {
		b.Actions = map[string]int{}
	}
	b.Actions[a.Action]++
	tx.PutRecoveryBudget(b)
	return nil
}

// seen is what an intent finds of its target: the item's version, current
// attempt and run, newest update and when its plan last stopped, when the
// target is an item; and the host, the incident's or else the item's
// attempt's, or the target itself when it is no item, and when that host was
// paused.
func seen(tx *Tx, inc Incident, target string) ActionSeen {
	out := ActionSeen{Host: target}
	if item, ok := tx.Item(target); ok {
		at := tx.attempt(item.Attempt)
		out.Version, out.Attempt, out.Run, out.Update = item.Version, item.Attempt, at.RunID, tx.NewestUpdate()
		out.Host = cmp.Or(inc.Host, at.Host)
		out.PlanStopped = planStopped(tx, item)
	}
	if out.Host != "" {
		rec := tx.Host(out.Host)
		out.HostChanges, out.Questions = rec.Changes, hostQuestions(rec)
	}
	return out
}

// changed is why the target is no longer as the intent saw it, or empty: a
// new item version, attempt or run, an operator's update on it (typed in its
// pane, or answering its session's plan question, included), a stop of its
// plan, or a change of its host's pause. Every other operator write to a
// task moves its version.
func changed(tx *Tx, a RecoveryAction) string {
	was := a.Seen
	item, _ := tx.Item(a.Target)
	host := tx.Host(was.Host)
	switch {
	case item.Version != was.Version:
		return fmt.Sprintf("%s is at version %d, the intent saw %d", a.Target, item.Version, was.Version)
	case item.Attempt != was.Attempt || tx.attempt(item.Attempt).RunID != was.Run:
		return fmt.Sprintf("%s's execution changed since the intent", a.Target)
	case was.Version != 0 && tx.OperatorWroteAfter(a.Target, was.Update):
		return fmt.Sprintf("the operator wrote to %s since the intent", a.Target)
	case !planStopped(tx, item).Equal(was.PlanStopped):
		return fmt.Sprintf("%s's plan was stopped since the intent", a.Target)
	case was.Host != "" && host.Changes != was.HostChanges:
		return fmt.Sprintf("host %s was paused, resumed or moved off since the intent", was.Host)
	case len(was.Questions) > 0 && tx.OperatorAnsweredAfter(was.Questions, was.Update):
		return fmt.Sprintf("the operator answered a question about host %s since the intent", was.Host)
	}
	return ""
}

// holdHost refuses an intervention on an item while one is in flight on the
// item's host, and one on a host while one is in flight on it or on an item
// there.
func holdHost(tx *Tx, a RecoveryAction) error {
	host := a.Seen.Host
	switch {
	case host == "":
		return nil
	case host != a.Target:
		if other, ok := tx.IncidentActingOn(host); ok {
			return problem(409, "incident %s has an intervention in flight on %s's host %s", other.ID, a.Target, host)
		}
	default:
		if other, ok := tx.IncidentActingOnHost(host); ok {
			return problem(409, "incident %s has an intervention in flight on host %s", other.ID, host)
		}
	}
	return nil
}

// hostQuestions are the fleet questions a host record holds: its
// unreachable stretch's, and those about its usage limits and refusals.
func hostQuestions(rec HostRecord) []int {
	var out []int
	if rec.Question > 0 {
		out = append(out, rec.Question)
	}
	for _, l := range rec.Limits {
		if l.Question > 0 {
			out = append(out, l.Question)
		}
	}
	for _, r := range rec.Refusals {
		if r.Question > 0 {
			out = append(out, r.Question)
		}
	}
	slices.Sort(out)
	return out
}

// planStopped is when item's plan, or item when it is a plan, last stopped.
func planStopped(tx *Tx, item Item) time.Time {
	if item.Plan != "" {
		return tx.item(item.Plan).StoppedAt
	}
	return item.StoppedAt
}

// supersession is an apply check's refusal of a stale intent. Execute
// records it in a write of its own, since the refused write rolls back.
type supersession struct {
	incident, action, why string
}

func (s *supersession) Error() string { return s.why }

// applyCheck is the last check before an intent is applied: the target must
// be as the intent saw it. It marks the action applied; a changed target
// refuses it, superseded.
func applyCheck(tx *Tx, inc *Incident, in IncidentRequest, now time.Time) error {
	a, err := actionOf(inc, in.Action, ActionIntent)
	if err != nil {
		return err
	}
	if why := changed(tx, *a); why != "" {
		return &supersession{incident: inc.ID, action: a.Key, why: why}
	}
	a.Status, a.Applied = ActionApplied, now
	return nil
}

// verifyAction settles an applied action: verified when its success signal
// was met, else failed, with what the check found.
func verifyAction(inc *Incident, in IncidentRequest, now time.Time) error {
	a, err := actionOf(inc, in.Action, ActionApplied)
	if err != nil {
		return err
	}
	if s := in.Action.Status; s != ActionVerified && s != ActionFailed {
		return problem(400, "a verified action is %s or %s", ActionVerified, ActionFailed)
	}
	if err = bounded("result", in.Action.Result); err != nil {
		return err
	}
	a.Status, a.Settled, a.Result = in.Action.Status, now, in.Action.Result
	return nil
}

// actionOf is the incident's action the request names, which must be in
// status.
func actionOf(inc *Incident, req *RecoveryAction, status string) (*RecoveryAction, error) {
	if req == nil || req.Key == "" {
		return nil, problem(400, "name the action by its key")
	}
	i := slices.IndexFunc(inc.Actions, func(x RecoveryAction) bool { return x.Key == req.Key })
	if i < 0 {
		return nil, problem(404, "unknown action %s", req.Key)
	}
	a := &inc.Actions[i]
	if a.Status == ActionSuperseded {
		return nil, &Problem{Status: 409, Reason: ReasonSuperseded, Message: fmt.Sprintf("action %s was superseded: %s", a.Key, a.Result)}
	}
	if a.Status != status {
		return nil, problem(409, "action %s is %s, not %s", a.Key, a.Status, status)
	}
	return a, nil
}

// supersede records a refused apply's action as superseded, in its own
// write, and returns the refusal.
func (s Service) supersede(sup *supersession) error {
	err := s.write(func(tx *Tx) error {
		inc, ok := tx.Incident(sup.incident)
		i := slices.IndexFunc(inc.Actions, func(x RecoveryAction) bool { return x.Key == sup.action })
		if !ok || i < 0 || inc.Actions[i].Status != ActionIntent {
			return nil
		}
		a := &inc.Actions[i]
		a.Status, a.Settled, a.Result = ActionSuperseded, s.now(), sup.why
		saved(tx, inc)
		return nil
	})
	if err != nil {
		return err
	}
	return &Problem{Status: 409, Reason: ReasonSuperseded, Message: fmt.Sprintf("action %s is superseded: %s", sup.action, sup.why)}
}
