package reconcile

import (
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// Observation is an incident a trigger sees in a View: its key, the
// execution it was seen on, and its bounded, redacted evidence. The
// summary and references change only when the evidence does: changed
// ones are new evidence, which recovery reassesses.
type Observation struct {
	control.IncidentKey
	Attempt  string
	Run      string
	Evidence control.RecoveryEvidence
	// Holds are the items whose legacy action the incident holds back
	// while recovery handles it, for a trigger's Replaces that needs them.
	Holds []string
	// Waits is set when recovery has decided and the incident only waits
	// for the legacy handling it released: no round starts on it but for
	// new evidence.
	Waits bool
	// Parent, when set, keys the fleet incident the observation is
	// correlated under; else an item's is correlated under its host's open
	// fleet incident, if any.
	Parent control.IncidentKey
}

// Trigger is one incident class's detection, which its class registers. It
// is pure: each method reads only the View and the records it is given.
type Trigger interface {
	// Class is the class whose incidents it detects.
	Class() recovery.Class
	// Observe is every incident of the class v shows now.
	Observe(v View) []Observation
	// Replaces reports whether legacy action a is the one o's incident
	// replaces while recovery handles it: one handler per incident.
	Replaces(o Observation, a Action) bool
	// Verified reports whether applied action a of incident inc has met
	// its success signal in v, and what it found either way.
	Verified(v View, inc control.Incident, a control.RecoveryAction) (bool, string)
	// Recheck says why decision d may no longer be applied in v, beyond
	// the checks every class shares (View.Recheck), such as a merge
	// request or a head SHA; empty when it may.
	Recheck(v View, d Decision) string
}

// Sighting is an observation and the trigger that made it.
type Sighting struct {
	Trigger     Trigger
	Observation Observation
}

// Sightings are what triggers observe in v, each observation's class set to
// its trigger's.
func (v View) Sightings(triggers []Trigger) []Sighting {
	var out []Sighting
	for _, t := range triggers {
		for _, o := range t.Observe(v) {
			o.Class = string(t.Class())
			out = append(out, Sighting{Trigger: t, Observation: o})
		}
	}
	return out
}

// Suppress drops from acts every legacy action that one of handled, the
// sightings recovery handles this pass, replaces: legacy and recovery never
// act on one incident in the same pass.
func Suppress(acts []Action, handled []Sighting) []Action {
	return slices.DeleteFunc(slices.Clone(acts), func(a Action) bool {
		return slices.ContainsFunc(handled, func(s Sighting) bool { return s.Trigger.Replaces(s.Observation, a) })
	})
}

// Recheck says why decision d may no longer be applied in v, by the checks
// every class shares, or is empty: the plan must still be coordinated; an
// item target must still be in it, on the attempt and run d saw, with no
// stop of that attempt and no question or hard stop waiting on the
// operator, and as recheckReplace says for a restart, move or hold; and
// d's host must be in hosts.toml and, for an item's, have answered this
// pass, so what d rests on is fresh. The control server checks the rest as
// it marks the intent applied.
func (v View) Recheck(d Decision) string {
	if !v.Root.Coordinating {
		return fmt.Sprintf("plan %s is no longer coordinated", v.Root.ID)
	}
	if d.Item != "" {
		if why := v.recheckItem(d); why != "" {
			return why
		}
		if why := v.recheckReplace(d); why != "" {
			return why
		}
	}
	if d.Host == "" {
		return ""
	}
	h, ok := v.Fleet.Host(d.Host)
	switch {
	case !ok:
		return fmt.Sprintf("host %s is no longer in hosts.toml", d.Host)
	case d.Item != "" && h.Unreachable != "":
		return fmt.Sprintf("host %s could not be read this pass", d.Host)
	}
	return ""
}

// recheckItem is Recheck's check of d's item target.
func (v View) recheckItem(d Decision) string {
	it, ok := v.recoveryItem(d.Item)
	switch {
	case !ok:
		return fmt.Sprintf("%s is no longer in plan %s", d.Item, v.Root.ID)
	case it.Current.ID != d.Attempt || it.Current.RunID != d.Run:
		return fmt.Sprintf("%s's execution changed since the decision", d.Item)
	case it.Stopped:
		if it.Current.Reason == control.EndWaiting {
			return d.Item + " waits on another task"
		}
		return fmt.Sprintf("the operator stopped %s", d.Item)
	case it.AtHardStop():
		return fmt.Sprintf("%s waits on the operator", d.Item)
	}
	return ""
}

// Seat is a host and harness a diagnosis may run on.
type Seat struct {
	Host    string
	Harness string
}

// DiagnosisSeats are where a diagnosis may run now, outside the worker
// slots: a host that answered and is neither paused nor held, with a harness signed in
// there, launchable, at no usage limit and not near full on quota. The
// default harness comes first, then each host's harnesses in its order.
func (f Fleet) DiagnosisSeats() []Seat {
	var first, rest []Seat
	for _, h := range f.Hosts {
		if h.Unreachable != "" || h.Paused || h.held() {
			continue
		}
		for _, name := range h.Harnesses {
			if !f.canDiagnose(h, name) {
				continue
			}
			if name == f.DefaultHarness {
				first = append(first, Seat{Host: h.Name, Harness: name})
			} else {
				rest = append(rest, Seat{Host: h.Name, Harness: name})
			}
		}
	}
	return append(first, rest...)
}

// canDiagnose reports whether harness may run a diagnosis on host h.
func (f Fleet) canDiagnose(h HostLoad, harness string) bool {
	open, probe, _ := f.gate(h.Name, harness)
	return !h.limited(harness) && !h.SignedOut(harness) && h.Unlaunchable(harness) == "" && open && !probe && !f.nearFull(harness)
}

// Unread reports whether inc's host, or else its target's attempt's, could
// not be read this pass: what a trigger did not see there is unknown, not
// gone.
func (v View) Unread(inc control.Incident) bool {
	host := inc.Host
	if it, ok := v.recoveryItem(inc.Target); ok && inc.Target != "" && host == "" {
		host = it.Current.Host
	}
	h, ok := v.Fleet.Host(host)
	return ok && h.Unreachable != ""
}

// OperatorHolds reports whether inc's target item waits on the operator, at
// a question or hard stop, or its session was stopped: recovery starts no
// round on it meanwhile.
func (v View) OperatorHolds(inc control.Incident) bool {
	it, ok := v.recoveryItem(inc.Target)
	return ok && inc.Target != "" && (it.AtHardStop() || it.Stopped)
}

// RecoveryView is the View among views that holds incident inc's target
// item, or for an incident with no target the first, unless another holds
// an item a host-wide loss left undispatched: that one, so a loss's
// verification sees what still waits in every plan. False when none does.
func RecoveryView(views []View, inc control.Incident) (View, bool) {
	if inc.Target == "" {
		for _, v := range views {
			if len(v.lostOn(inc)) > 0 {
				return v, true
			}
		}
		if len(views) > 0 {
			return views[0], true
		}
		return View{}, false
	}
	for _, v := range views {
		if _, ok := v.recoveryItem(inc.Target); ok {
			return v, true
		}
	}
	return View{}, false
}
