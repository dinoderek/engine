package control

import (
	"cmp"
	"slices"
	"time"
)

// IncidentOps are the recovery incident operations. Only the coordinator
// runs them, each under a request key, so a retried delivery replays its
// receipt; a round's or an action's key is unique in its incident.
var IncidentOps = []string{"incident-open", "incident-round-start", "incident-round-end", "incident-action",
	"incident-apply", "incident-verify", "incident-escalate", "incident-close", "incident-progress"}

// IncidentRequest is a recovery incident operation's fields. Open takes the
// key, Attempt, Run, Parent and Evidence; a round's start and end take
// Round; an action, its apply and its verify take Action; escalate and
// close take Reason; progress takes the key's Class and Target or Host,
// and Reason.
type IncidentRequest struct {
	IncidentKey
	Attempt  string            `json:"attempt,omitempty"`
	Run      string            `json:"run,omitempty"`
	Parent   string            `json:"parent,omitempty"`
	Evidence *RecoveryEvidence `json:"evidence,omitempty"`
	Round    *RecoveryRound    `json:"round,omitempty"`
	Action   *RecoveryAction   `json:"action,omitempty"`
	// Limit, when set, refuses a round start or an intervention once the
	// budget has spent that many rounds or interventions: 0 refuses any.
	Limit  *int   `json:"limit,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ReasonSuperseded is an apply check's refusal: the target changed after
// the action's intent was recorded, so the action is superseded.
const ReasonSuperseded = "intervention-superseded"

// incidentField refuses an incident on any other operation, and an incident
// operation by anyone but the coordinator or without its fields; and so
// for a recovery transition (transitionField) and an outage report
// (outageField).
func incidentField(a Actor, r Request) error {
	if err := cmp.Or(transitionField(a, r), outageField(r)); err != nil {
		return err
	}
	ours := slices.Contains(IncidentOps, r.Op)
	switch {
	case ours && a.Role != "coordinator":
		return problem(403, "only the coordinator records recovery incidents")
	case ours && r.Incident == nil:
		return problem(400, "%s takes an incident", r.Op)
	case !ours && r.Incident != nil:
		return problem(400, "only the incident operations take an incident")
	}
	return nil
}

// incident runs one incident operation in its transaction.
func (s Service) incident(tx *Tx, r Request) (Response, error) {
	in, now := *r.Incident, s.now()
	switch r.Op {
	case "incident-open":
		return openIncident(tx, in, now)
	case "incident-progress":
		return progress(tx, in, now)
	}
	inc, err := liveIncident(tx, r)
	if err != nil {
		return Response{}, err
	}
	switch r.Op {
	case "incident-round-start":
		err = startRound(tx, &inc, in, now)
	case "incident-round-end":
		err = endRound(&inc, in, now)
	case "incident-action":
		err = recordAction(tx, &inc, in, now)
	case "incident-apply":
		err = applyCheck(tx, &inc, in, now)
	case "incident-verify":
		err = verifyAction(&inc, in, now)
	case "incident-escalate":
		err = escalate(&inc, in, now)
	default:
		if err = closeIncident(&inc, in, now); err == nil && inc.Target == "" {
			s.liftRecoveryPause(tx, inc.Host, inc.ID, "its incident closed: "+in.Reason)
		}
	}
	if err != nil {
		return Response{}, err
	}
	return saved(tx, inc), nil
}

// liveIncident is the incident r names, not closed, at r's version when it
// gives one.
func liveIncident(tx *Tx, r Request) (Incident, error) {
	inc, ok := tx.Incident(r.ID)
	switch {
	case !ok:
		return inc, problem(404, "unknown incident %s", r.ID)
	case r.Version != 0 && r.Version != inc.Version:
		return inc, problem(409, "version is %d", inc.Version)
	case inc.State == IncidentClosed:
		return inc, problem(409, "incident %s is closed: %s", inc.ID, inc.Reason)
	}
	return inc, nil
}

// saved stores inc's next version with its derived state, and returns it
// with its budget.
func saved(tx *Tx, inc Incident) Response {
	inc.Version++
	inc.State = inc.deriveState()
	tx.PutIncident(inc)
	b := tx.RecoveryBudget(inc.Class, inc.Subject())
	return Response{Incident: &inc, Budget: &b}
}

// openIncident opens an incident under its key, or joins the one open: a
// repeated observation counts, refreshes the evidence and keeps its refs.
func openIncident(tx *Tx, in IncidentRequest, now time.Time) (Response, error) {
	if err := checkOpen(tx, in); err != nil {
		return Response{}, err
	}
	inc, joined := tx.OpenIncident(in.IncidentKey)
	if !joined {
		inc = Incident{ID: tx.NextID("i"), IncidentKey: in.IncidentKey, Attempt: in.Attempt, Run: in.Run, Opened: now}
	}
	if joined && in.Parent != "" && in.Parent != inc.Parent {
		return Response{}, problem(409, "incident %s is not correlated under %s", inc.ID, in.Parent)
	}
	inc.Parent = cmp.Or(inc.Parent, in.Parent)
	inc.Observations++
	inc.Seen = now
	if in.Evidence != nil {
		inc.Evidence = joinEvidence(inc.Evidence, *in.Evidence)
	}
	return saved(tx, inc), nil
}

// checkOpen refuses an open without a class, a cause and one of a target
// and a host, with an identifier over maxID, an unknown target, unbounded evidence, or a parent unless the
// incident has a target and the parent is an open fleet incident: a host's,
// with no target or parent of its own. Correlation is one level deep.
func checkOpen(tx *Tx, in IncidentRequest) error {
	if in.Class == "" || in.Cause == "" || (in.Target == "") == (in.Host == "") {
		return problem(400, "an incident names its class, its cause, and its target or host")
	}
	if err := identifiers(in.Class, in.Cause, in.Target, in.Host, in.Generation, in.Attempt, in.Run, in.Parent); err != nil {
		return err
	}
	if _, ok := tx.Item(in.Target); in.Target != "" && !ok {
		return problem(404, "unknown item %s", in.Target)
	}
	if in.Evidence != nil {
		if err := checkEvidence(in.Evidence.Summary, in.Evidence.Refs); err != nil {
			return err
		}
	}
	if in.Parent == "" {
		return nil
	}
	if in.Target == "" {
		return problem(400, "only an incident with a target has a parent")
	}
	parent, ok := tx.Incident(in.Parent)
	if !ok || parent.State == IncidentClosed || parent.Parent != "" || parent.Target != "" {
		return problem(409, "parent %s is not an open fleet incident", in.Parent)
	}
	return nil
}

// startRound records a diagnosis round's start, before its diagnostician is
// dispatched, and counts it in the budget.
func startRound(tx *Tx, inc *Incident, in IncidentRequest, now time.Time) error {
	rd := in.Round
	switch {
	case rd == nil || rd.Key == "":
		return problem(400, "a round has a key")
	case slices.ContainsFunc(inc.Rounds, func(x RecoveryRound) bool { return x.Key == rd.Key }):
		return problem(409, "round %s is already recorded", rd.Key)
	case inc.diagnosing():
		return problem(409, "incident %s has a round running", inc.ID)
	case len(inc.Rounds) >= maxEntries:
		return problem(409, "incident %s has recorded %d rounds, its most", inc.ID, maxEntries)
	}
	if err := identifiers(rd.Key, rd.Harness, rd.Policy, rd.Prompt); err != nil {
		return err
	}
	b := tx.RecoveryBudget(inc.Class, inc.Subject())
	if spent(in.Limit, b.Rounds) {
		return problem(409, "the %s budget of %s has spent its %d rounds", inc.Class, inc.Subject(), *in.Limit)
	}
	b.Rounds++
	tx.PutRecoveryBudget(b)
	inc.Rounds = append(inc.Rounds, RecoveryRound{Key: rd.Key, Harness: rd.Harness, Policy: rd.Policy, Prompt: rd.Prompt, Started: now})
	return nil
}

// spent reports whether a budget count has reached its limit, when one is set.
func spent(limit *int, count int) bool { return limit != nil && count >= *limit }

// endRound records a running round's end: its duration, cost when known,
// outcome and next check.
func endRound(inc *Incident, in IncidentRequest, now time.Time) error {
	if in.Round == nil || in.Round.Outcome == "" {
		return problem(400, "a round's end has its key and outcome")
	}
	if err := bounded("outcome", in.Round.Outcome); err != nil {
		return err
	}
	i := slices.IndexFunc(inc.Rounds, func(x RecoveryRound) bool { return x.Key == in.Round.Key })
	if i < 0 {
		return problem(404, "unknown round %s", in.Round.Key)
	}
	rd := &inc.Rounds[i]
	if !rd.Ended.IsZero() {
		return problem(409, "round %s has ended", rd.Key)
	}
	rd.Ended, rd.Millis, rd.Cost, rd.Outcome = now, now.Sub(rd.Started).Milliseconds(), in.Round.Cost, in.Round.Outcome
	rd.NextCheck = in.Round.NextCheck
	return nil
}

// escalate records the incident's one escalation.
func escalate(inc *Incident, in IncidentRequest, now time.Time) error {
	if in.Reason == "" {
		return problem(400, "an escalation says what it sent")
	}
	if err := bounded("escalation", in.Reason); err != nil {
		return err
	}
	if !inc.Escalated.IsZero() {
		return problem(409, "incident %s was escalated", inc.ID)
	}
	inc.Escalated, inc.Escalation = now, in.Reason
	return nil
}

// closeIncident closes the incident for its reason, recovery or
// supersession: an action still in flight is superseded, and a running
// round ends.
func closeIncident(inc *Incident, in IncidentRequest, now time.Time) error {
	if in.Reason == "" {
		return problem(400, "an incident closes for a reason")
	}
	if err := bounded("reason", in.Reason); err != nil {
		return err
	}
	for i := range inc.Actions {
		if a := &inc.Actions[i]; a.inFlight() {
			a.Status, a.Settled, a.Result = ActionSuperseded, now, "incident closed: "+in.Reason
		}
	}
	if n := len(inc.Rounds); inc.diagnosing() {
		rd := &inc.Rounds[n-1]
		rd.Ended, rd.Millis, rd.Outcome = now, now.Sub(rd.Started).Milliseconds(), "incident closed"
	}
	inc.Closed, inc.Reason = now, in.Reason
	return nil
}

// progress resets the budget of a class and subject on verified progress.
func progress(tx *Tx, in IncidentRequest, now time.Time) (Response, error) {
	subject := cmp.Or(in.Target, in.Host)
	if in.Class == "" || (in.Target == "") == (in.Host == "") || in.Reason == "" {
		return Response{}, problem(400, "progress names its class, target or host, and reason")
	}
	if err := identifiers(in.Class, subject); err != nil {
		return Response{}, err
	}
	if err := bounded("reason", in.Reason); err != nil {
		return Response{}, err
	}
	if _, ok := tx.Item(in.Target); in.Target != "" && !ok {
		return Response{}, problem(404, "unknown item %s", in.Target)
	}
	b := RecoveryBudget{Class: in.Class, Subject: subject, Reset: now, ResetReason: in.Reason}
	tx.PutRecoveryBudget(b)
	return Response{Budget: &b}, nil
}

// The bounds of what an incident stores.
const (
	maxSummary = 2000
	maxRefs    = 20
	maxRef     = 300
	maxText    = 1000
	// maxID bounds a key, name or identity; maxEntries an incident's rounds
	// and its actions.
	maxID      = 200
	maxEntries = 50
)

// identifiers refuses an identifier over maxID.
func identifiers(ids ...string) error {
	for _, id := range ids {
		if len(id) > maxID {
			return problem(400, "a key, name or identity is at most %d bytes", maxID)
		}
	}
	return nil
}

// checkEvidence refuses evidence over its bounds.
func checkEvidence(summary string, refs []string) error {
	if len(summary) > maxSummary {
		return problem(400, "an evidence summary is at most %d bytes", maxSummary)
	}
	if len(refs) > maxRefs {
		return problem(400, "evidence has at most %d references", maxRefs)
	}
	for _, ref := range refs {
		if ref == "" || len(ref) > maxRef {
			return problem(400, "an evidence reference is 1 to %d bytes", maxRef)
		}
	}
	return nil
}

// bounded refuses a text field over maxText.
func bounded(field, text string) error {
	if len(text) > maxText {
		return problem(400, "%s is at most %d bytes", field, maxText)
	}
	return nil
}

// joinEvidence is the newest summary, when it has one, and the references of
// both, each once, keeping the newest maxRefs.
func joinEvidence(old, next RecoveryEvidence) RecoveryEvidence {
	out := RecoveryEvidence{Summary: cmp.Or(next.Summary, old.Summary)}
	for _, ref := range append(slices.Clone(old.Refs), next.Refs...) {
		if i := slices.Index(out.Refs, ref); i >= 0 {
			out.Refs = slices.Delete(out.Refs, i, i+1)
		}
		out.Refs = append(out.Refs, ref)
	}
	if len(out.Refs) > maxRefs {
		out.Refs = out.Refs[len(out.Refs)-maxRefs:]
	}
	return out
}
