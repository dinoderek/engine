package controlrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// maxEvidenceUpdates is how many of the target's newest updates a
// diagnosis's evidence holds.
const maxEvidenceUpdates = 20

// diagnose starts a round on inc. A spent budget escalates; so does a
// round with no capacity, which counts as unavailable: max_concurrent
// diagnoses still running, or no host to run on.
// The diagnostician runs on its own goroutine, outside the worker slots,
// and a later pass collects it.
func (c *Coordinator) diagnose(s incidentStep) {
	r, inc := s.r, s.inc
	budget, updates, err := c.recoveryRecords(inc)
	if err != nil {
		c.log("recovery: %s: %v", inc.ID, err)
		return
	}
	limit := r.policy.Limit(recovery.MaxDiagnoses)
	if budget.Rounds >= limit {
		c.escalateSpent(inc, fmt.Sprintf("its %d diagnoses are spent", limit), budget)
		return
	}
	var seat reconcile.Seat
	if seats := s.v.IncidentSeats(inc); len(seats) > 0 && r.cfg != nil {
		seat = seats[0]
	}
	why := "no host can run a diagnosis now: none that answered and is not paused has a harness signed in, launchable and with quota"
	if n := r.policy.Limit(recovery.MaxConcurrent); c.runningDiagnoses() >= n {
		seat, why = reconcile.Seat{}, fmt.Sprintf("max_concurrent (%d) diagnoses are running already", n)
	}
	key := fmt.Sprintf("%s/r%d", inc.ID, len(inc.Rounds)+1)
	out, err := c.incident("incident-round-start", inc.ID, "recovery/"+key+"/start", control.IncidentRequest{Limit: &limit,
		Round: &control.RecoveryRound{Key: key, Harness: seat.Harness, Policy: r.policy.Revision, Prompt: recovery.PromptVersion}})
	if err != nil {
		c.log("recovery: start %s: %v", key, err)
		return
	}
	if seat.Host == "" {
		c.endRound(inc.ID, key, "unavailable: "+why, nil, time.Time{})
		c.escalate(*out.Incident, "no diagnosis could run: "+why)
		return
	}
	b := s.v.Evidence(*out.Incident, r.policy, reconcile.EvidenceInput{Updates: updates, Probes: c.probesOf(inc.ID), Budget: out.Budget})
	c.dispatchDiagnosis(r, key, seat, b, *out.Budget)
}

// recoveryRecords are inc's budget and its target's newest updates.
func (c *Coordinator) recoveryRecords(inc control.Incident) (control.RecoveryBudget, []control.Update, error) {
	var budget control.RecoveryBudget
	var updates []control.Update
	err := read(c.Service.Store, func(tx *control.Tx) error {
		budget = tx.RecoveryBudget(inc.Class, inc.Subject())
		if inc.Target == "" {
			return nil
		}
		for u := range tx.UpdatesAboutNewestFirst(inc.Target) {
			if updates = append(updates, u); len(updates) == maxEvidenceUpdates {
				break
			}
		}
		return nil
	})
	return budget, updates, err
}

// dispatchDiagnosis runs round key's diagnostician on seat, on its own
// goroutine, bounded by diagnosis_seconds on the host and that plus
// diagnosisGrace here.
func (c *Coordinator) dispatchDiagnosis(r *recoveryPass, key string, seat reconcile.Seat, b recovery.Bundle, budget control.RecoveryBudget) {
	// A bundle is plain data, which always encodes.
	evidence, _ := json.Marshal(b)
	secs := r.policy.Limit(recovery.DiagnosisSeconds)
	req := hostops.DiagnoseRequest{Harness: seat.Harness, Prompt: recovery.Prompt(b), Schema: json.RawMessage(recovery.Schema(b)),
		Evidence: evidence, TimeoutSeconds: secs}
	clients := c.DiagnosisClient
	if clients == nil {
		clients = c.Client
	}
	client := clients(r.cfg.Hosts[seat.Host])
	d := &diagnosis{incident: b.Incident.ID, bundle: b, due: r.now.Add(time.Duration(secs)*time.Second + diagnosisGrace), budget: budget}
	c.state().mu.Lock()
	if c.state().running == nil {
		c.state().running = map[string]*diagnosis{}
	}
	c.state().running[key] = d
	c.state().out++
	c.state().mu.Unlock()
	st := c.state()
	st.wg.Go(func() {
		reply, err := client.Diagnose(req)
		st.mu.Lock()
		defer st.mu.Unlock()
		d.done, d.reply, d.err = true, reply, err
		st.out--
	})
}

// runningDiagnoses counts the diagnosis calls still running, collected,
// given up on or not.
func (c *Coordinator) runningDiagnoses() int {
	c.state().mu.Lock()
	defer c.state().mu.Unlock()
	return c.state().out
}

// probesOf are the probe results gathered for incident id.
func (c *Coordinator) probesOf(id string) []recovery.ProbeResult {
	c.state().mu.Lock()
	defer c.state().mu.Unlock()
	return slices.Clone(c.state().probes[id])
}

// The states of a round's diagnosis, as a pass finds it.
const (
	diagnosisMissing = "missing"
	diagnosisPending = "pending"
	diagnosisOverdue = "overdue"
	diagnosisDone    = "done"
)

// takeDiagnosis is round key's diagnosis and its state: missing when this
// process never dispatched it, pending while it may still reply, overdue
// once it is past its due time, and done with its reply. It forgets an
// overdue or done one.
func (c *Coordinator) takeDiagnosis(key string, now time.Time) (diagnosis, string) {
	c.state().mu.Lock()
	defer c.state().mu.Unlock()
	d, ok := c.state().running[key]
	switch {
	case !ok:
		return diagnosis{}, diagnosisMissing
	case !d.done && now.Before(d.due):
		return diagnosis{}, diagnosisPending
	}
	delete(c.state().running, key)
	if !d.done {
		return diagnosis{}, diagnosisOverdue
	}
	return diagnosis{incident: d.incident, bundle: d.bundle, budget: d.budget, reply: d.reply, err: d.err}, diagnosisDone
}

// collect ends inc's running round once its diagnosis replied, or once it
// cannot: a round this process did not dispatch, its own having restarted,
// and one past its due time count as unavailable and escalate.
func (c *Coordinator) collect(s incidentStep) {
	r, inc := s.r, s.inc
	rd := diagnosingRound(inc)
	d, state := c.takeDiagnosis(rd.Key, r.now)
	switch state {
	case diagnosisPending:
		return
	case diagnosisMissing:
		c.endRound(inc.ID, rd.Key, "unavailable: engine serve restarted while it ran", nil, time.Time{})
		c.escalate(inc, "its diagnosis was lost when engine serve restarted")
		return
	case diagnosisOverdue:
		secs := r.policy.Limit(recovery.DiagnosisSeconds)
		c.endRound(inc.ID, rd.Key, fmt.Sprintf("timeout: no reply within %d seconds", secs), nil, time.Time{})
		c.escalate(inc, fmt.Sprintf("its diagnosis gave no reply within %d seconds", secs))
		return
	}
	c.diagnosed(s, rd.Key, d)
}

// diagnosed acts on round key's diagnosis: a failed run escalates as
// unavailable, an answer that is no valid decision as invalid; a valid
// decision escalates, waits, probes, or is decided.
func (c *Coordinator) diagnosed(s incidentStep, key string, d diagnosis) {
	inc := s.inc
	cost := costOf(d.reply)
	switch {
	case d.err != nil:
		c.endRound(inc.ID, key, clip("unavailable: "+d.err.Error()), cost, time.Time{})
		c.escalate(inc, "its diagnosis could not run: "+d.err.Error())
		return
	case d.reply.Failed != "":
		outcome := "unavailable: "
		if d.reply.TimedOut {
			outcome = "timeout: "
		}
		c.endRound(inc.ID, key, clip(outcome+d.reply.Failed), cost, time.Time{})
		c.escalate(inc, "its diagnosis failed: "+d.reply.Failed)
		return
	}
	dec, err := s.v.CheckDecision(inc, s.r.policy, d.bundle, d.reply.Answer)
	if err != nil {
		c.rejected(s, key, d, err)
		return
	}
	switch dec.Action {
	case recovery.Escalate:
		c.endRound(inc.ID, key, "escalate", cost, time.Time{})
		c.escalate(inc, "its diagnosis chose to escalate: "+dec.Reason)
	case recovery.Wait:
		c.endRound(inc.ID, key, "wait", cost, dec.NextCheck)
		if dec.Class == recovery.Limit && dec.Mode == recovery.Advise {
			c.propose(inc, key, dec)
		}
	case recovery.Probe:
		c.endRound(inc.ID, key, "probe "+string(dec.Probe)+" on "+dec.Target.Ref, cost, dec.NextCheck)
		result := s.rc.Probe(c, s.v, dec)
		c.state().mu.Lock()
		if c.state().probes == nil {
			c.state().probes = map[string][]recovery.ProbeResult{}
		}
		c.state().probes[inc.ID] = append(c.state().probes[inc.ID], result)
		c.state().mu.Unlock()
	default:
		c.decided(s, key, d, dec)
	}
}

// rejected ends a round whose answer is no valid decision. One the records
// or the policy outdated since its evidence, an item that moved or an
// action the bundle allowed and the policy now does not, supersedes the
// round, reassessed on the next pass; any other escalates as invalid.
func (c *Coordinator) rejected(s incidentStep, key string, d diagnosis, err error) {
	inc, cost := s.inc, costOf(d.reply)
	var rej *recovery.Rejection
	if errors.As(err, &rej) && (rej.Reason == recovery.StaleEvidence || narrowed(rej, d)) {
		c.endRound(inc.ID, key, clip("superseded: "+rej.Detail), cost, s.r.now)
		return
	}
	c.endRound(inc.ID, key, clip("invalid: "+err.Error()), cost, time.Time{})
	c.escalate(inc, "its diagnosis gave no valid decision: "+err.Error())
}

// narrowed reports whether rej refused an action that d's bundle allowed:
// the policy narrowed since.
func narrowed(rej *recovery.Rejection, d diagnosis) bool {
	if rej.Reason != recovery.NotPermitted {
		return false
	}
	a, err := recovery.ParseAnswer(d.reply.Answer)
	return err == nil && slices.Contains(d.bundle.Allowed, a.Action)
}

// costOf is the diagnosis's cost in dollars, nil when unknown.
func costOf(reply hostops.Diagnosis) *float64 {
	if reply.Usage == nil {
		return nil
	}
	return reply.Usage.CostUSD
}

// endRound records round key's end: its outcome, cost and next check.
func (c *Coordinator) endRound(id, key, outcome string, cost *float64, next time.Time) {
	_, err := c.incident("incident-round-end", id, "recovery/"+key+"/end", control.IncidentRequest{
		Round: &control.RecoveryRound{Key: key, Outcome: outcome, Cost: cost, NextCheck: next}})
	if err != nil {
		c.log("recovery: end %s: %v", key, err)
	}
}
