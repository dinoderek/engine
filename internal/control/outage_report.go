package control

import (
	"slices"
	"time"
)

// OutageReport is the watcher's account of one control-server outage and
// what recovery did during it, sent once the server answers again
// (outage-report). The server records it as a closed incident of class
// ServerClass.
type OutageReport struct {
	// Host is the server's host; Outage the outage's identity, which keys
	// the incident: a resend of the same outage replays it.
	Host   string `json:"host"`
	Outage string `json:"outage"`
	// Since is the outage's first failed call and Last its last;
	// Failures counts them. Ended is when the server answered again, the
	// incident's close.
	Since    time.Time        `json:"since"`
	Last     time.Time        `json:"last"`
	Ended    time.Time        `json:"ended"`
	Failures int              `json:"failures"`
	Evidence RecoveryEvidence `json:"evidence"`
	Rounds   []RecoveryRound  `json:"rounds,omitempty"`
	// Actions are settled: proposed, verified, failed or superseded.
	Actions    []RecoveryAction `json:"actions,omitempty"`
	Escalated  time.Time        `json:"escalated,omitzero"`
	Escalation string           `json:"escalation,omitempty"`
	// Outcome is how the outage ended, the incident's close reason.
	Outcome string `json:"outcome"`
}

// ServerClass and OutageCause key the incident an outage report records.
const (
	ServerClass = "server"
	OutageCause = "unanswered"
)

// settled are the statuses a reported action may have: none is in flight.
var settled = []string{ActionProposed, ActionVerified, ActionFailed, ActionSuperseded}

// outageField refuses an outage report on any other operation.
func outageField(r Request) error {
	if r.Outage != nil && r.Op != "outage-report" {
		return problem(400, "only outage-report takes an outage")
	}
	return nil
}

// outageReport is the outage-report op: the operator's watcher records an
// outage as a closed server incident, once per outage. A report of an outage
// already recorded replays the incident, unchanged.
func (s Service) outageReport(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	rep := r.Outage
	if rep == nil {
		return Response{}, problem(400, "outage-report takes an outage")
	}
	if err := rep.check(); err != nil {
		return Response{}, err
	}
	key := IncidentKey{Class: ServerClass, Cause: OutageCause, Host: rep.Host, Generation: rep.Outage}
	if inc, ok := tx.IncidentKeyed(key); ok {
		return Response{Incident: &inc}, nil
	}
	inc := Incident{ID: tx.NextID("i"), IncidentKey: key, Opened: rep.Since, Seen: rep.Last, Observations: rep.Failures,
		Evidence: rep.Evidence, Rounds: rep.Rounds, Actions: rep.Actions, Escalated: rep.Escalated,
		Escalation: rep.Escalation, Closed: rep.Ended, Reason: rep.Outcome}
	return saved(tx, inc), nil
}

// check refuses a report without its host, outage, start and outcome, or
// over an incident's bounds, or with an action still in flight.
func (rep OutageReport) check() error {
	switch {
	case rep.Host == "" || rep.Outage == "" || rep.Outcome == "" || rep.Since.IsZero():
		return problem(400, "an outage report names its host, outage, start and outcome")
	case rep.Last.Before(rep.Since) || rep.Failures < 1:
		return problem(400, "an outage report has a failure, its last no earlier than its first")
	case rep.Ended.Before(rep.Last):
		return problem(400, "an outage report ends no earlier than its last failure")
	case len(rep.Rounds) > maxEntries || len(rep.Actions) > maxEntries:
		return problem(400, "an outage report holds at most %d rounds and %d actions", maxEntries, maxEntries)
	}
	if err := identifiers(rep.Host, rep.Outage); err != nil {
		return err
	}
	if err := checkEvidence(rep.Evidence.Summary, rep.Evidence.Refs); err != nil {
		return err
	}
	for _, text := range [][2]string{{"outcome", rep.Outcome}, {"escalation", rep.Escalation}} {
		if err := bounded(text[0], text[1]); err != nil {
			return err
		}
	}
	for _, rd := range rep.Rounds {
		if err := checkRound(rd); err != nil {
			return err
		}
	}
	for _, act := range rep.Actions {
		if err := checkReported(act); err != nil {
			return err
		}
	}
	return nil
}

// checkRound refuses a reported round without its key, start and end, or
// over its bounds.
func checkRound(rd RecoveryRound) error {
	if rd.Key == "" || rd.Started.IsZero() || rd.Ended.IsZero() {
		return problem(400, "a reported round has its key, start and end")
	}
	if err := identifiers(rd.Key, rd.Harness, rd.Policy, rd.Prompt); err != nil {
		return err
	}
	return bounded("outcome", rd.Outcome)
}

// checkReported refuses a reported action without its key, action, target
// and mode, still in flight, or over its bounds.
func checkReported(act RecoveryAction) error {
	switch {
	case act.Key == "" || act.Action == "" || act.Target == "" || act.Mode == "":
		return problem(400, "a reported action has its key, action, target and mode")
	case !slices.Contains(settled, act.Status):
		return problem(400, "a reported action is settled, not %q", act.Status)
	}
	if err := identifiers(act.Key, act.Action, act.Target, act.Mode); err != nil {
		return err
	}
	for _, text := range [][2]string{{"reason", act.Reason}, {"success signal", act.Success}, {"result", act.Result}} {
		if err := bounded(text[0], text[1]); err != nil {
			return err
		}
	}
	return checkEvidence("", act.Evidence)
}

// IncidentKeyed is an incident recorded under key, open or closed: an
// outage report records one per key.
func (t *Tx) IncidentKeyed(k IncidentKey) (Incident, bool) {
	return fetch[Incident](t, "SELECT data FROM incidents WHERE generation=? AND class=? AND cause=? AND target=? AND host=?"+
		" LIMIT 1", k.Generation, k.Class, k.Cause, k.Target, k.Host)
}
