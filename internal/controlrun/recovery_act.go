package controlrun

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// decided carries out a decision to intervene. In advise mode it is
// proposed to the operator and nothing more, unless they hold its target
// meanwhile, which supersedes the round. In auto mode it is rechecked
// first, and a mismatch supersedes the round without acting; a spent
// intervention budget escalates; else the intent is recorded and applied.
func (c *Coordinator) decided(s incidentStep, key string, d diagnosis, dec reconcile.Decision) {
	r, inc, cost := s.r, s.inc, costOf(d.reply)
	what := string(dec.Action) + " on " + dec.Target.Ref
	if dec.Mode == recovery.Advise && s.v.OperatorHolds(inc) {
		c.endRound(inc.ID, key, "superseded: its target waits on the operator", cost, dec.NextCheck)
		return
	}
	if dec.Mode == recovery.Advise {
		if dec.Class == recovery.Limit || dec.Class == recovery.Cleanup {
			if why := s.rc.Recheck(s.v, dec); why != "" {
				c.endRound(inc.ID, key, "superseded: "+why, cost, dec.NextCheck)
				return
			}
		}
		c.endRound(inc.ID, key, "proposed "+what, cost, dec.NextCheck)
		c.propose(inc, key, dec)
		return
	}
	if why := c.recheck(s, dec); why != "" {
		// Nothing new: the decision's own next check reassesses it.
		c.endRound(inc.ID, key, clip("superseded: "+why), cost, dec.NextCheck)
		return
	}
	limit := r.policy.Limit(recovery.MaxInterventions)
	if d.budget.Interventions >= limit {
		c.endRound(inc.ID, key, "decided "+what+": its interventions are spent", cost, time.Time{})
		c.escalateSpent(inc, fmt.Sprintf("its diagnosis chose %s, but its %d interventions are spent", what, limit), d.budget)
		return
	}
	c.endRound(inc.ID, key, "decided "+what, cost, dec.NextCheck)
	act := dec.Recorded(key+"/a", key)
	out, err := c.incident("incident-action", inc.ID, "recovery/"+act.Key+"/intent", control.IncidentRequest{Action: &act, Limit: &limit})
	if err != nil {
		// Another intervention holds the target: the next check reassesses.
		c.log("recovery: intent %s: %v", act.Key, err)
		return
	}
	if a := inFlight(*out.Incident); a != nil {
		s.inc = *out.Incident
		c.settle(s, *a)
	}
}

// recheck says why decision d may no longer be applied: the class is no
// longer in auto mode or no longer allows the action, or the View's or the
// class's own checks fail. Empty when it may.
func (c *Coordinator) recheck(s incidentStep, d reconcile.Decision) string {
	p := s.r.policy
	if p.Class(d.Class).Mode != recovery.Auto || !p.Allows(d.Class, d.Action) {
		return fmt.Sprintf("policy revision %s does not let class %s take %s on its own", p.Revision, d.Class, d.Action)
	}
	return cmp.Or(s.v.Recheck(d), s.rc.Recheck(s.v, d))
}

// settle moves an action in flight on. An intent, recorded but not
// applied, is rechecked, marked applied by the control server's own check,
// and applied: a mismatch on either closes the incident, or the server's
// supersedes the action, without acting. An applied action whose effect
// this process did not carry out, as after a restart, is verified first: its
// success signal met, it is not applied again. Else it is rechecked and
// applied again under its key, which replays what already took effect; on
// a mismatch it is left as it is, never acted on again, for verification
// to settle. An action carried out here is verified.
func (c *Coordinator) settle(s incidentStep, a control.RecoveryAction) {
	inc := s.inc
	d := decisionOf(inc, a)
	if a.Status == control.ActionApplied && !c.carriedOut(a.Key) {
		if met, _ := s.rc.Verified(s.v, inc, a); met {
			c.noteCarriedOut(a.Key)
		}
	}
	if a.Status == control.ActionApplied && c.carriedOut(a.Key) {
		c.verify(s, a)
		return
	}
	why := c.recheck(s, d)
	switch {
	case why != "" && a.Status == control.ActionIntent:
		c.closeIncident(inc, "superseded: "+why)
		return
	case why != "":
		c.log("recovery: %s not applied again: %s", a.Key, why)
		c.noteCarriedOut(a.Key)
		return
	case a.Status == control.ActionIntent:
		if _, err := c.incident("incident-apply", inc.ID, "recovery/"+a.Key+"/apply", control.IncidentRequest{
			Action: &control.RecoveryAction{Key: a.Key}}); err != nil {
			c.log("recovery: apply %s: %v", a.Key, err)
			return
		}
	}
	c.carryOut(s, a, d)
}

// carryOut has the class apply d under the action's key. A failure settles
// the action as failed, for the next pass to reassess.
func (c *Coordinator) carryOut(s incidentStep, a control.RecoveryAction, d reconcile.Decision) {
	if err := s.rc.Apply(c, d, a.Key, s.v, s.r.cfg); err != nil {
		c.settled(s.inc, a, false, "applying it failed: "+err.Error())
		return
	}
	c.noteCarriedOut(a.Key)
}

// noteCarriedOut records that this process is done applying the action
// keyed key: from now on it is only verified.
func (c *Coordinator) noteCarriedOut(key string) {
	c.state().mu.Lock()
	defer c.state().mu.Unlock()
	if c.state().applied == nil {
		c.state().applied = map[string]bool{}
	}
	c.state().applied[key] = true
}

// carriedOut reports whether this process applied the action keyed key.
func (c *Coordinator) carriedOut(key string) bool {
	c.state().mu.Lock()
	defer c.state().mu.Unlock()
	return c.state().applied[key]
}

// verify checks an applied action's success signal. Met, the action is
// verified, the class and subject's budget resets on the progress, and the
// incident closes as recovered. A once-per-incident action, a wake, is a
// nudge: its success closes the incident but resets no budget, so a subject
// nudged again and again still spends it and escalates. Unmet by its next
// check, it failed, and the next pass reassesses.
func (c *Coordinator) verify(s incidentStep, a control.RecoveryAction) {
	inc := s.inc
	met, found := s.rc.Verified(s.v, inc, a)
	failed := ""
	if f, ok := s.rc.(earlyFailer); ok && !met {
		failed = f.Failed(c, s.v, inc, a)
	}
	switch {
	case met:
		if !c.settled(inc, a, true, found) {
			return
		}
		if recovery.OncePerIncident(recovery.Class(inc.Class), recovery.Action(a.Action)) {
			c.closeIncident(inc, clip("recovered: "+found))
			return
		}
		if _, err := c.incident("incident-progress", "", "recovery/"+a.Key+"/progress", control.IncidentRequest{
			IncidentKey: control.IncidentKey{Class: inc.Class, Target: inc.Target, Host: hostOf(inc)},
			Reason:      clip(fmt.Sprintf("%s on %s verified: %s", a.Action, a.Target, a.Success))}); err != nil {
			c.log("recovery: progress %s: %v", a.Key, err)
		}
		c.closeIncident(inc, clip("recovered: "+found))
	case failed != "":
		c.settled(inc, a, false, failed)
	case !s.r.now.Before(a.NextCheck):
		c.settled(inc, a, false, found)
	}
}

// earlyFailer is a class that can find an applied action failed before its
// next check, once what it waits for can no longer come: it says why.
type earlyFailer interface {
	Failed(c *Coordinator, v reconcile.View, inc control.Incident, a control.RecoveryAction) string
}

// hostOf is the host inc's budget counts against: none when it has a target.
func hostOf(inc control.Incident) string {
	if inc.Target != "" {
		return ""
	}
	return inc.Host
}

// settled records an applied action verified or failed, with what was
// found, and reports whether that was recorded.
func (c *Coordinator) settled(inc control.Incident, a control.RecoveryAction, ok bool, found string) bool {
	status := control.ActionFailed
	if ok {
		status = control.ActionVerified
	}
	_, err := c.incident("incident-verify", inc.ID, "recovery/"+a.Key+"/verify", control.IncidentRequest{
		Action: &control.RecoveryAction{Key: a.Key, Status: status, Result: clip(cmp.Or(found, status))}})
	if err != nil {
		c.log("recovery: verify %s: %v", a.Key, err)
	}
	return err == nil
}

// decisionOf is the decision an incident's recorded action carries out:
// its arguments are what the action's intent saw of its target.
func decisionOf(inc control.Incident, a control.RecoveryAction) reconcile.Decision {
	act := recovery.Action(a.Action)
	// A host incident's resume of its own host, after a host-wide loss, is
	// on that host; any other action is on an item when it may be.
	kind := recovery.ItemTarget
	if !recovery.ActsOn(act, kind) || act == recovery.Resume && inc.Target == "" && a.Target == inc.Host {
		kind = recovery.HostTarget
	}
	d := reconcile.Decision{Incident: inc.ID, Cause: inc.Cause, Generation: inc.Generation, Class: recovery.Class(inc.Class), Mode: recovery.Mode(a.Mode), Action: act,
		Target: recovery.NewTarget(kind, a.Target), Host: a.Seen.Host, Evidence: slices.Clone(a.Evidence),
		Reason: a.Reason, Success: a.Success, NextCheck: a.NextCheck}
	if kind == recovery.ItemTarget {
		d.Item, d.Attempt, d.Run, d.Version = a.Target, a.Seen.Attempt, a.Seen.Run, a.Seen.Version
	}
	return d
}

// propose recommends decision dec to the operator, then records it as the
// incident's proposal: advise mode changes nothing else.
func (c *Coordinator) propose(inc control.Incident, round string, dec reconcile.Decision) {
	act := dec.Recorded(round+"/a", round)
	lead := fmt.Sprintf("Recovery recommends %s on %s for its %s incident %s (%s).", dec.Action, dec.Target.ID, inc.Class, inc.ID, inc.Cause)
	detail := control.Paragraphs("Why: "+recovery.Clip(dec.Reason, 400), "It would work if: "+recovery.Clip(dec.Success, 300),
		fmt.Sprintf("Class %s is in advise mode, so nothing was done. Recovery looks again at %s.", inc.Class, dec.NextCheck.UTC().Format(time.RFC3339)))
	if err := c.incidentNotice(inc, "recovery/"+act.Key, lead, detail); err != nil && !keyUsed(err) {
		c.log("recovery: recommend %s: %v", act.Key, err)
		return
	}
	if _, err := c.incident("incident-action", inc.ID, "recovery/"+act.Key+"/proposal", control.IncidentRequest{Action: &act}); err != nil {
		c.log("recovery: proposal %s: %v", act.Key, err)
	}
}

// escalate hands inc to the operator, once: it tells them why recovery
// stopped and what it tried, then records the escalation. Recovery then
// only observes it, and the legacy handling it replaced acts again.
func (c *Coordinator) escalate(inc control.Incident, why string) {
	c.escalateAs(inc, why, "recovery/"+inc.ID)
}

// escalateSpent escalates inc for its class and subject's spent budget b:
// the operator is told once until progress resets b, however many
// incidents of the subject open meanwhile.
func (c *Coordinator) escalateSpent(inc control.Incident, why string, b control.RecoveryBudget) {
	c.escalateAs(inc, why, fmt.Sprintf("recovery/spent/%s/%s/%d", inc.Class, inc.Subject(), b.Reset.Unix()))
}

// escalateAs is escalate, telling the operator once per notice key.
func (c *Coordinator) escalateAs(inc control.Incident, why, key string) {
	subject := cmp.Or(inc.Target, "host "+inc.Host)
	if inc.Class == string(recovery.Limit) {
		why = control.Paragraphs(inc.Evidence.Summary, why)
	}
	lead := fmt.Sprintf("Recovery hands its %s incident %s on %s (%s) back to you.", inc.Class, inc.ID, subject, inc.Cause)
	detail := control.Paragraphs("Why: "+recovery.Clip(why, 600),
		fmt.Sprintf("It ran %d diagnoses and recorded %d actions. Engine's usual handling of it resumes, and recovery only watches until it clears.",
			len(inc.Rounds), len(inc.Actions)))
	if err := c.incidentNotice(inc, key, lead, detail); err != nil && !keyUsed(err) {
		c.log("recovery: escalate %s: %v", inc.ID, err)
		return
	}
	if _, err := c.incident("incident-escalate", inc.ID, "recovery/"+inc.ID+"/escalate", control.IncidentRequest{Reason: clip(why)}); err != nil {
		c.log("recovery: escalate %s: %v", inc.ID, err)
	}
}

// incidentNotice tells the operator of inc, which waits on them: its item is
// stuck for as long as the incident stands (control.StuckItems), and one
// with no item is its host's.
func (c *Coordinator) incidentNotice(inc control.Incident, key, lead, detail string) error {
	if inc.Target == "" {
		return c.hostNotice(inc.Host, "", key, control.NoticeOf(control.NoticeHost, lead, detail, "engine recovery status"))
	}
	return c.notice(inc.Target, key, control.NoticeOf(control.NoticeStuck, lead, detail, "engine recovery status"))
}
