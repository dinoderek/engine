package controlrun

import (
	"cmp"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// RecoveryClass is one incident class's recovery, as its class registers it
// on the coordinator (Coordinator.Recovery). Its trigger detects, verifies
// and rechecks, purely, on a View; Apply and Probe act.
type RecoveryClass interface {
	reconcile.Trigger
	// Apply carries out decision d, in auto mode only. Every write it makes
	// takes key as its request key, or one derived from it alone, so
	// applying again after an uncertain end replays instead of acting twice.
	Apply(c *Coordinator, d reconcile.Decision, key string, v reconcile.View, cfg *hosts.Config) error
	// Probe runs d's probe on d's target, reading only, with v the View d
	// was decided on. It runs inside the pass, so it must return without
	// waiting on a host call.
	Probe(c *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult
}

// RecoveryClasses are every class the coordinator recovers, each acting
// outside legacy: by default, in auto. The server class is the watcher's.
func RecoveryClasses() []RecoveryClass {
	return []RecoveryClass{MergeRecovery(), DispatchRecovery(), HostRecovery(), LimitRecovery(),
		SessionRecovery(), CleanupRecovery(), DeathRecovery()}
}

// recoveryLoop is the recovery loop's state in this process. The durable
// state is the incident records: after a restart, the loop resumes from
// them (step).
type recoveryLoop struct {
	mu sync.Mutex
	// running are the diagnoses dispatched, by round key, until a pass
	// collects them or gives up on them; out counts their calls still
	// running, which max_concurrent bounds, and wg tracks those calls for a
	// caller that must wait for them, such as a test.
	running map[string]*diagnosis
	out     int
	wg      sync.WaitGroup
	// applied are the actions whose effect this process carried out.
	applied map[string]bool
	// probes are the probe results each incident's next round reads.
	probes map[string][]recovery.ProbeResult
	// failures are the releases failing since their last success, by
	// attempt: the cleanup trigger reads them in the View.
	failures map[string]reconcile.ReleaseFailure
	// sightings and views are this pass's, gathered root by root.
	sightings []sighting
	views     []reconcile.View
}

// sighting is what a trigger saw, and the view it saw it in.
type sighting struct {
	reconcile.Sighting
	view reconcile.View
}

// diagnosis is one round's diagnostician, dispatched on its own goroutine:
// the pass that finds it done takes its reply.
type diagnosis struct {
	incident string
	bundle   recovery.Bundle
	// due is when the coordinator gives up on a reply.
	due time.Time
	// budget is the incident's budget as the round's start left it.
	budget control.RecoveryBudget
	done   bool
	reply  hostops.Diagnosis
	err    error
}

// diagnosisGrace is how long past diagnosis_seconds the coordinator waits
// for a diagnosis's reply, for its host to report the timeout it enforces.
const diagnosisGrace = time.Minute

// DiagnosisLimit bounds a diagnose call to a host: past the longest
// diagnosis_seconds and its grace, so the host's own timeout and the
// coordinator's give-up come first.
const DiagnosisLimit = time.Duration(hostops.MaxDiagnosisSeconds)*time.Second + 2*diagnosisGrace

// coordinatorActor is the coordinator's identity in its own writes.
var coordinatorActor = control.Actor{Name: "coordinator", Role: "coordinator"}

// recoveryPass is what one pass's recovery step works from.
type recoveryPass struct {
	policy recovery.Policy
	cfg    *hosts.Config
	now    time.Time
	views  []reconcile.View
	// seen are the incident keys observed this pass, with their view;
	// fresh the incidents whose evidence changed; waits those that only
	// wait, in every view, for the legacy handling recovery released; open
	// every open incident by ID, once the pass's sightings are in.
	seen  map[control.IncidentKey]reconcile.View
	fresh map[string]bool
	waits map[control.IncidentKey]bool
	open  map[string]control.Incident
}

// state is the recovery loop's state, made on first use.
func (c *Coordinator) state() *recoveryLoop {
	if c.loop == nil {
		c.loop = &recoveryLoop{}
	}
	return c.loop
}

// incidentStep is one open incident a pass moves on: the pass, the
// incident's class, its record, and the View it is decided on.
type incidentStep struct {
	r   *recoveryPass
	rc  RecoveryClass
	inc control.Incident
	v   reconcile.View
}

// beginRecovery clears the last pass's sightings.
func (c *Coordinator) beginRecovery() {
	c.state().sightings, c.state().views = nil, nil
}

// observeRecovery runs the registered triggers on v, keeps what they saw for
// the pass's recovery step, and drops from acts the legacy actions that
// recovery's handling replaces: those of each incident whose class is not
// legacy and that has not escalated.
func (c *Coordinator) observeRecovery(tx *control.Tx, v reconcile.View, acts []reconcile.Action) []reconcile.Action {
	if len(c.Recovery) == 0 {
		return acts
	}
	c.state().views = append(c.state().views, v)
	sights := v.Sightings(c.triggers())
	for _, s := range sights {
		c.state().sightings = append(c.state().sightings, sighting{Sighting: s, view: v})
	}
	return c.suppress(tx, v, sights, acts)
}

// withhold marks the items of v whose dispatch an incident recovery
// handles now holds (Observation.Holds), so placement gives their slots to
// other items; Suppress drops whatever is still decided for them.
func (c *Coordinator) withhold(tx *control.Tx, v *reconcile.View) {
	if len(c.Recovery) == 0 {
		return
	}
	held := map[string]bool{}
	for _, s := range v.Sightings(c.triggers()) {
		if c.recovers(tx, s.Observation.IncidentKey) {
			for _, id := range s.Observation.Holds {
				held[id] = true
			}
		}
	}
	for i := range v.Tasks {
		v.Tasks[i].Withheld = held[v.Tasks[i].ID]
	}
}

// suppress drops from acts the legacy actions of the sightings in v
// recovery handles now (handlesSighting).
func (c *Coordinator) suppress(tx *control.Tx, v reconcile.View, sights []reconcile.Sighting, acts []reconcile.Action) []reconcile.Action {
	var handled []reconcile.Sighting
	for _, s := range sights {
		if c.handlesSighting(tx, v, s.Observation) {
			handled = append(handled, s)
		}
	}
	return reconcile.Suppress(acts, handled)
}

// handlesSighting keeps the limit question and normal handling in advise
// mode, where the diagnosis only adds a recommendation.
func (c *Coordinator) handlesSighting(tx *control.Tx, v reconcile.View, o reconcile.Observation) bool {
	if o.Class == string(recovery.Limit) {
		t := v.ItemForLimit(o.Target)
		return c.autoLimit(tx, t) || c.RecoveryPolicy().Class(recovery.Limit).Mode == recovery.Auto &&
			v.LimitNeedsOperator(t.ID) && (t.Session == nil || !t.Session.LimitAsked)
	}
	return c.recovers(tx, o.IncidentKey)
}

// recovers reports whether recovery handles the incident keyed k now, in
// place of its legacy handling: its class is registered and not legacy,
// and k's open incident has not escalated or, with none open, its
// subject's rounds are not spent. A new incident on a spent subject
// escalates at once, and the legacy handling keeps acting.
func (c *Coordinator) recovers(tx *control.Tx, k control.IncidentKey) bool {
	p := c.RecoveryPolicy()
	if mode := p.Class(recovery.Class(k.Class)).Mode; c.recoveryClass(k.Class) == nil || mode != recovery.Auto && mode != recovery.Advise {
		return false
	}
	if inc, ok := tx.OpenIncident(k); ok {
		return inc.Escalated.IsZero()
	}
	return tx.RecoveryBudget(k.Class, cmp.Or(k.Target, k.Host)).Rounds < p.Limit(recovery.MaxDiagnoses)
}

// recover is the pass's recovery step, after every plan's actions: it opens
// or joins the incidents the triggers saw, then moves each open incident of
// a registered class one step (step). cfg is nil when nothing was
// coordinated: nothing was then observed.
func (c *Coordinator) recover(cfg *hosts.Config) {
	if len(c.Recovery) == 0 {
		return
	}
	r := &recoveryPass{policy: c.RecoveryPolicy(), cfg: cfg, now: c.now(), views: c.state().views,
		seen: map[control.IncidentKey]reconcile.View{}, fresh: map[string]bool{}, waits: map[control.IncidentKey]bool{}}
	var open []control.Incident
	if err := read(c.Service.Store, func(tx *control.Tx) error { open = tx.OpenIncidents(); return nil }); err != nil {
		c.log("recovery: %v", err)
		return
	}
	// Fleet incidents first, so an item's can be correlated under one
	// opened this pass.
	sightings := slices.Clone(c.state().sightings)
	slices.SortStableFunc(sightings, func(a, b sighting) int {
		return cmp.Compare(min(len(a.Observation.Target), 1), min(len(b.Observation.Target), 1))
	})
	for _, s := range sightings {
		k := s.Observation.IncidentKey
		_, dup := r.seen[k]
		r.waits[k] = (r.waits[k] || !dup) && s.Observation.Waits
		if dup {
			continue
		}
		r.seen[s.Observation.IncidentKey] = s.view
		open = c.sighted(r, open, s)
	}
	r.open = map[string]control.Incident{}
	for _, inc := range open {
		r.open[inc.ID] = inc
	}
	for _, inc := range open {
		if rc := c.recoveryClass(inc.Class); rc != nil {
			c.step(r, rc, inc)
		}
	}
}

// triggers are the registered classes' triggers whose class is not legacy.
func (c *Coordinator) triggers() []reconcile.Trigger {
	p := c.RecoveryPolicy()
	var out []reconcile.Trigger
	for _, rc := range c.Recovery {
		if p.Class(rc.Class()).Mode != recovery.Legacy {
			out = append(out, rc)
		}
	}
	return out
}

// recoveryClass is the registered class named class, or nil.
func (c *Coordinator) recoveryClass(class string) RecoveryClass {
	for _, rc := range c.Recovery {
		if string(rc.Class()) == class {
			return rc
		}
	}
	return nil
}

// sighted opens the incident s observes, or joins the open one when s
// brings new evidence, and returns open with it. A new incident on an item
// is correlated under the open fleet incident its observation names, or
// else under its host's (parentOf).
func (c *Coordinator) sighted(r *recoveryPass, open []control.Incident, s sighting) []control.Incident {
	o := s.Observation
	i := slices.IndexFunc(open, func(inc control.Incident) bool { return inc.IncidentKey == o.IncidentKey })
	if i >= 0 && !newEvidence(open[i].Evidence, o.Evidence) {
		return open
	}
	ev, parent := o.Evidence, ""
	if i < 0 {
		parent = parentOf(open, o, s.view)
	}
	key := fmt.Sprintf("recovery/open/%s/%d", digest(fmt.Sprint(o)), r.now.UnixNano())
	out, err := c.incident("incident-open", "", key, control.IncidentRequest{IncidentKey: o.IncidentKey,
		Attempt: o.Attempt, Run: o.Run, Parent: parent, Evidence: &ev})
	if err != nil {
		c.log("recovery: open %s %s: %v", o.Class, o.Cause, err)
		return open
	}
	r.fresh[out.Incident.ID] = true
	if i >= 0 {
		open[i] = *out.Incident
		return open
	}
	return append(open, *out.Incident)
}

// parentOf is the open fleet incident an item's new incident o, seen in v,
// is correlated under: the one o names, else a host incident on the host
// of the item's attempt, else none.
func parentOf(open []control.Incident, o reconcile.Observation, v reconcile.View) string {
	if o.Target == "" {
		return ""
	}
	match := func(inc control.Incident) bool { return inc.IncidentKey == o.Parent }
	if o.Parent == (control.IncidentKey{}) {
		host := ""
		if t, ok := v.Item(o.Target); ok {
			host = t.Current.Host
		}
		match = func(inc control.Incident) bool {
			return inc.Class == string(recovery.Host) && inc.Target == "" && host != "" && inc.Host == host
		}
	}
	if i := slices.IndexFunc(open, match); i >= 0 {
		return open[i].ID
	}
	return ""
}

// newEvidence reports whether next says anything old did not.
func newEvidence(old, next control.RecoveryEvidence) bool {
	if next.Summary != "" && next.Summary != old.Summary {
		return true
	}
	return slices.ContainsFunc(next.Refs, func(ref string) bool { return !slices.Contains(old.Refs, ref) })
}

// step moves one open incident on, from its record: a class now legacy
// closes it; an action in flight is applied or verified; an incident no
// longer observed closes; an escalated one is only observed; a running
// round is collected; else, when due, an incident only the operator can
// resolve escalates (handOff), even under a fleet incident, and any other
// not correlated under one starts a new round, unless it only waits for
// what recovery released.
func (c *Coordinator) step(r *recoveryPass, rc RecoveryClass, inc control.Incident) {
	if r.policy.Class(rc.Class()).Mode == recovery.Legacy {
		c.closeIncident(inc, fmt.Sprintf("superseded: class %s is legacy", inc.Class))
		return
	}
	v, seen := r.seen[inc.IncidentKey]
	s := incidentStep{r: r, rc: rc, inc: inc}
	if a := inFlight(inc); a != nil {
		// An action in flight is followed while its target is coordinated,
		// observed or not: its verification decides.
		if !seen {
			v, seen = reconcile.RecoveryView(r.views, inc)
		}
		if !seen {
			c.closeIncident(inc, "superseded: its target is no longer coordinated")
			return
		}
		s.v = v
		c.settle(s, *a)
		return
	}
	s.v = v
	if !seen {
		// What an unread host hides is unknown, not gone.
		if hv, ok := reconcile.RecoveryView(r.views, inc); !ok || !hv.Unread(inc) {
			c.closeIncident(inc, "no longer observed")
		}
		return
	}
	switch {
	case !inc.Escalated.IsZero():
		// Escalated: the legacy handler acts; recovery only observes.
	case diagnosingRound(inc) != nil:
		c.collect(s)
	case v.OperatorHolds(inc):
		// The operator's hold wins: no round starts until it ends.
	case due(r, inc) && c.handOff(s):
		// Only the operator can resolve it: handed off, correlated or not.
	case r.correlated(inc):
		// Its fleet incident decides for it: no round of its own.
	case due(r, inc) && !r.waits[inc.IncidentKey]:
		c.diagnose(s)
	}
}

// correlated reports whether inc waits on a fleet incident: a host's
// child, which records an attempt its host's event holds or took, never
// diagnoses; any other incident does not while the fleet incident it is
// correlated under is open and has not escalated.
func (r *recoveryPass) correlated(inc control.Incident) bool {
	if inc.Class == string(recovery.Host) && inc.Target != "" {
		return true
	}
	parent, open := r.open[inc.Parent]
	return inc.Parent != "" && open && parent.Escalated.IsZero()
}

// inFlight is the incident's intent or applied action, or nil.
func inFlight(inc control.Incident) *control.RecoveryAction {
	for i := range inc.Actions {
		if s := inc.Actions[i].Status; s == control.ActionIntent || s == control.ActionApplied {
			return &inc.Actions[i]
		}
	}
	return nil
}

// diagnosingRound is the incident's running round, or nil.
func diagnosingRound(inc control.Incident) *control.RecoveryRound {
	if n := len(inc.Rounds); n > 0 && inc.Rounds[n-1].Ended.IsZero() {
		return &inc.Rounds[n-1]
	}
	return nil
}

// due reports whether the incident is reassessed now: it has had no round,
// it brought new evidence this pass, its last action failed or was
// superseded after its last round, or its last round's next check came.
func due(r *recoveryPass, inc control.Incident) bool {
	if len(inc.Rounds) == 0 || r.fresh[inc.ID] {
		return true
	}
	last := inc.Rounds[len(inc.Rounds)-1]
	for _, a := range inc.Actions {
		if (a.Status == control.ActionFailed || a.Status == control.ActionSuperseded) && !a.Settled.Before(last.Ended) {
			return true
		}
	}
	return !r.now.Before(last.NextCheck)
}

// incident runs one incident operation as the coordinator, under key.
func (c *Coordinator) incident(op, id, key string, in control.IncidentRequest) (control.Response, error) {
	return c.Service.Execute(coordinatorActor, control.Request{Op: op, ID: id, Key: key, Incident: &in})
}

// closeIncident closes inc for why, superseding an action in flight and
// ending a running round (and, for a fleet incident, lifting recovery's
// pause of its host), and forgets what this process held for it.
func (c *Coordinator) closeIncident(inc control.Incident, why string) {
	if _, err := c.incident("incident-close", inc.ID, "recovery/"+inc.ID+"/close", control.IncidentRequest{Reason: clip(why)}); err != nil {
		c.log("recovery: close %s: %v", inc.ID, err)
		return
	}
	c.state().mu.Lock()
	defer c.state().mu.Unlock()
	for key, d := range c.state().running {
		if d.incident == inc.ID {
			delete(c.state().running, key)
		}
	}
	delete(c.state().probes, inc.ID)
	for _, a := range inc.Actions {
		delete(c.state().applied, a.Key)
	}
}

// clip cuts text to what an incident records of it.
func clip(text string) string { return recovery.Clip(text, recovery.MaxAnswerText) }
