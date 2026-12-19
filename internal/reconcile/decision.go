package reconcile

import (
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// Decision is a diagnostician's answer that passed validation, with every
// argument an action runs on taken from engine's records: the answer only
// picks among them.
type Decision struct {
	// Incident, Cause and Generation are the incident's ID and the cause
	// and generation it is keyed by.
	Incident   string
	Cause      string
	Generation string
	Class      recovery.Class
	// Mode is the narrower of the class's mode in the bundle and now: an
	// advise decision is only proposed.
	Mode   recovery.Mode
	Action recovery.Action
	Target recovery.Target
	// Item, Attempt and Run are the target item's and its current
	// attempt's, from the View; Host is that attempt's host, or the target
	// host.
	Item    string
	Attempt string
	Run     string
	Host    string
	// Version is the target item's version as an action's intent saw it,
	// which its apply check holds: zero before the intent is recorded.
	Version int
	Probe   recovery.ProbeName
	// Evidence are the bundle references the decision cites.
	Evidence  []string
	Reason    string
	Success   string
	NextCheck time.Time
}

// CheckDecision validates a diagnostician's answer to bundle b, built for
// incident inc, against b, the current policy p, this View and the
// incident record. It rejects (*recovery.Rejection) a closed incident, a
// bundle of another incident or class, any answer ParseAnswer or b.Check
// rejects, a target no longer one by the records, a host's resume but
// after a host-wide loss, an item action in one, and an item target whose
// version or attempt moved since b was built. The answer never supplies
// an argument: the decision's come from the View. Its reason and success
// signal are redacted and cut to MaxAnswerText, as they are recorded and
// shown.
func (v View) CheckDecision(inc control.Incident, p recovery.Policy, b recovery.Bundle, answer string) (Decision, error) {
	switch {
	case inc.State == control.IncidentClosed:
		return Decision{}, recovery.Reject(recovery.StaleEvidence, "incident %s is closed", inc.ID)
	case b.Incident.ID != inc.ID || b.Class != recovery.Class(inc.Class):
		return Decision{}, recovery.Reject(recovery.StaleEvidence, "the evidence is not of incident %s", inc.ID)
	}
	a, err := recovery.ParseAnswer(answer)
	if err != nil {
		return Decision{}, err
	}
	if err := b.Check(a, p); err != nil {
		return Decision{}, err
	}
	t, _ := b.Target(a.Target)
	if !slices.Contains(v.recoveryTargets(inc), t) {
		return Decision{}, recovery.Reject(recovery.UnknownTarget, "%s is no longer a target of incident %s", t.Ref, inc.ID)
	}
	// The mode is the narrower of the bundle's and the policy's now, as
	// the actions are what both allow; redaction may lengthen text, so it
	// is cut back to what an incident records.
	d := Decision{Incident: inc.ID, Cause: inc.Cause, Generation: inc.Generation, Class: b.Class, Mode: recovery.Narrower(b.Mode, p.Class(b.Class).Mode), Action: a.Action,
		Target: t, Probe: a.Probe, Evidence: a.Evidence,
		Reason: recovery.Clip(a.Reason, recovery.MaxAnswerText), Success: recovery.Clip(a.Success, recovery.MaxAnswerText),
		NextCheck: b.Now.Add(time.Duration(a.NextCheck) * time.Minute)}
	if d.Class == recovery.Limit && d.Action == recovery.Wait {
		if reset := v.LimitReset(inc.Target); !reset.IsZero() {
			d.NextCheck = reset
		}
	}
	if t.Kind == recovery.HostTarget {
		if a.Action == recovery.Resume && (b.Class != recovery.Death || inc.Cause != CauseHostLoss) {
			return Decision{}, recovery.Reject(recovery.WrongTarget, "only a host-wide loss resumes host %s", t.ID)
		}
		d.Host = t.ID
		return d, nil
	}
	if b.Class == recovery.Death && inc.Cause == CauseHostLoss && a.Action != recovery.Wait && a.Action != recovery.Probe && a.Action != recovery.Escalate {
		return Decision{}, recovery.Reject(recovery.WrongTarget, "a host-wide loss acts on its host, never on %s alone", t.Ref)
	}
	it, _ := v.recoveryItem(t.ID)
	if evidenceMoved(b, it) {
		return Decision{}, recovery.Reject(recovery.StaleEvidence, "%s changed since the evidence was gathered", it.ID)
	}
	d.Item, d.Attempt, d.Run, d.Host = it.ID, it.Current.ID, it.Current.RunID, it.Current.Host
	return d, nil
}

// evidenceMoved reports whether the item's version or current attempt differs
// from what bundle b recorded of it.
func evidenceMoved(b recovery.Bundle, it Item) bool {
	i := slices.IndexFunc(b.Items, func(x recovery.ItemEv) bool { return x.ID == it.ID })
	return i < 0 || b.Items[i].Version != it.Version || b.Items[i].Attempt != it.Current.ID || b.Items[i].Run != it.Current.RunID
}

// Recorded is the decision as the incident's action to record under key,
// for the round named round: a proposal in advise mode, else an intent.
// A wait, probe or escalate is a round's outcome instead, never an action:
// the probe it names is Probe.
func (d Decision) Recorded(key, round string) control.RecoveryAction {
	return control.RecoveryAction{Key: key, Round: round, Action: string(d.Action), Target: d.Target.ID,
		Reason: d.Reason, Evidence: slices.Clone(d.Evidence), Success: d.Success, NextCheck: d.NextCheck,
		Mode: string(d.Mode)}
}
