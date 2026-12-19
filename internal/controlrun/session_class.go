package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// sessionClass is the session class's recovery. Its trigger
// (reconcile.SessionTrigger) sees planners' and executors' sessions
// unclaimed, stalled or quiet; it wakes an idle session once, or restarts
// or moves it through Replace. A session only the operator can move on is
// handed to them at once (operatorOnly).
type sessionClass struct{ reconcile.SessionTrigger }

// SessionRecovery is the session class, for Coordinator.Recovery.
func SessionRecovery() RecoveryClass { return sessionClass{} }

// Apply wakes d's session with a message on its item, which the inbox
// points the idle session at, or restarts or moves it. A wake is refused
// whatever d says unless this pass shows the session take one
// (reconcile.View.Wakes). The message's text comes from the records, and
// its request key is key, so applying again replays it.
func (sessionClass) Apply(c *Coordinator, d reconcile.Decision, key string) error {
	if d.Action != recovery.Wake {
		return c.Replace(d, key)
	}
	v, ok := reconcile.RecoveryView(c.state().views, control.Incident{IncidentKey: control.IncidentKey{Target: d.Item}})
	if !ok {
		return fmt.Errorf("%s is no longer coordinated", d.Item)
	}
	if why := v.Wakes(d.Item); why != "" {
		return fmt.Errorf("no wake: %s", why)
	}
	return c.tellTask(d.Item, key, fmt.Sprintf("Recovery: %s. If you wait on the operator, raise it with engine ask; "+
		"if you wait on something else, say what with engine tell; otherwise carry on with your work.", reconcile.SessionCause(d.Cause)))
}

// Probe reads what the View holds: a host's status or a run record
// (reconcile.View.DispatchProbe). The session class's policy takes no
// probe action, so no decision names one.
func (sessionClass) Probe(_ *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return v.DispatchProbe(d)
}

// operatorOnly is a class whose incidents some only the operator can
// resolve: such an incident escalates when due, with no diagnosis.
type operatorOnly interface {
	OperatorOnly(v reconcile.View, inc control.Incident) string
}

// handOff escalates s's incident without a diagnosis when its class says
// only the operator can resolve it, and reports whether it did.
func (c *Coordinator) handOff(s incidentStep) bool {
	oo, ok := s.rc.(operatorOnly)
	if !ok {
		return false
	}
	why := oo.OperatorOnly(s.v, s.inc)
	if why == "" {
		return false
	}
	c.escalate(s.inc, why)
	return true
}
