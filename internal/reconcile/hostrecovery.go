package reconcile

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The host class's causes: each a host event, observed as one fleet
// incident on the host with a child under it for each attempt the event
// holds or took.
const (
	// CauseUnreachable is a host that could not be read for
	// control.UnreachableAsk with tasks running there: the operator's
	// question about it waits while recovery handles it.
	CauseUnreachable = "unreachable"
	// CauseLost is a host-wide loss: the host's tmux server restarted, or
	// the host rebooted, and its sessions went with it.
	CauseLost = "sessions-lost"
	// CauseFailures is a burst of FailureBurst or more sessions on one host
	// dying, each crash or early death within FailureWindow of the one
	// before.
	CauseFailures = "failures"
)

// HostSettle is how long a host-wide loss, or a burst of deaths, is
// watched after its last event; FailureWindow and FailureBurst make deaths
// a burst.
const (
	HostSettle    = 30 * time.Minute
	FailureWindow = 10 * time.Minute
	FailureBurst  = 2
)

// HostTrigger is the host class's detection: a host event on one host.
type HostTrigger struct{}

// Class is host.
func (HostTrigger) Class() recovery.Class { return recovery.Host }

// hostEvent is one host event as v shows it: its fleet observation's
// cause, generation and summary, and its children.
type hostEvent struct {
	cause, generation, summary string
	children                   []Observation
}

// Observe is each host event v shows: a fleet incident per event, keyed by
// the host, its cause and its generation (the unreachable stretch's start,
// the loss's time, the burst's first death), and a child for each of v's
// items whose attempt the event holds or took. An event over, or a
// recovery pause set for it, keeps it observed while its host is not
// healthy (Unhealthy), so the incident outlives neither.
func (HostTrigger) Observe(v View) []Observation {
	var out []Observation
	for _, h := range v.Fleet.Hosts {
		for _, e := range v.hostEvents(h) {
			k := hostKey(h.Name, e.cause, e.generation)
			out = append(out, Observation{IncidentKey: k, Evidence: control.RecoveryEvidence{Summary: e.summary, Refs: []string{"host:" + h.Name}}})
			for _, c := range e.children {
				c.Parent = k
				out = append(out, c)
			}
		}
	}
	return out
}

// hostKey is the key of host's fleet incident of cause and generation.
func hostKey(host, cause, generation string) control.IncidentKey {
	return control.IncidentKey{Class: string(recovery.Host), Cause: cause, Host: host, Generation: generation}
}

// hostEvents are the events host h shows in v: each cause that holds, and
// the event recovery's pause was set for, while h is unhealthy.
func (v View) hostEvents(h HostLoad) []hostEvent {
	var out []hostEvent
	for _, e := range []func(HostLoad) (hostEvent, bool){v.unreachableEvent, v.lostEvent, v.failuresEvent} {
		if ev, ok := e(h); ok {
			out = append(out, ev)
		}
	}
	p := h.Record.Recovery
	if p == nil || !h.Record.Paused || slices.ContainsFunc(out, func(e hostEvent) bool { return e.cause == p.Cause && e.generation == p.Generation }) {
		return out
	}
	if why := v.Unhealthy(h.Name); why != "" {
		out = append(out, hostEvent{cause: p.Cause, generation: p.Generation,
			summary: fmt.Sprintf("host %s's %s event is over, but %s, so recovery's pause of it holds", h.Name, p.Cause, why)})
	}
	return out
}

// unreachableEvent is h's unreachable stretch, once it has lasted
// control.UnreachableAsk with any of v's tasks running or starting there:
// a child for each.
func (v View) unreachableEvent(h HostLoad) (hostEvent, bool) {
	since := h.Record.UnreachableSince
	if h.Unreachable == "" || since.IsZero() || v.Now.Sub(since) < control.UnreachableAsk {
		return hostEvent{}, false
	}
	e := hostEvent{cause: CauseUnreachable, generation: generation(since),
		summary: fmt.Sprintf("host %s has been unreachable since %s", h.Name, stamp(since))}
	for _, t := range v.Tasks {
		if at := t.Current; at.ID != "" && at.Host == h.Name && at.State != "ended" {
			e.children = append(e.children, child(t, CauseUnreachable, at.ID, at.RunID,
				fmt.Sprintf("%s's attempt %s is %s on host %s, which has been unreachable since %s", t.ID, at.ID, at.State, h.Name, stamp(since))))
		}
	}
	return e, len(e.children) > 0
}

// lostEvent is h's latest host-wide loss, for HostSettle after it: a child
// for each of v's items whose attempt it took.
func (v View) lostEvent(h HostLoad) (hostEvent, bool) {
	at := h.Record.LostAt
	if at.IsZero() || v.Now.Sub(at) >= HostSettle {
		return hostEvent{}, false
	}
	e := hostEvent{cause: CauseLost, generation: generation(at),
		summary: fmt.Sprintf("host %s lost %d sessions at %s: its tmux server restarted, or it rebooted; the loss settles at %s, and no pause verifies before", h.Name, len(h.Record.Lost), stamp(at), stamp(at.Add(HostSettle)))}
	e.children = v.eventChildren(h.Name, CauseLost, h.Record.Lost, "was lost with every session on host")
	return e, true
}

// failuresEvent is h's latest burst of deaths, for HostSettle after its
// last: a child for each of v's items whose attempt died in it.
func (v View) failuresEvent(h HostLoad) (hostEvent, bool) {
	burst := Burst(h.Record.Deaths)
	if len(burst) < FailureBurst || v.Now.Sub(burst[len(burst)-1].At) >= HostSettle {
		return hostEvent{}, false
	}
	e := hostEvent{cause: CauseFailures, generation: generation(burst[0].At),
		summary: fmt.Sprintf("%d sessions on host %s died between %s and %s; the burst settles at %s if no more die, and no pause verifies before", len(burst), h.Name,
			stamp(burst[0].At), stamp(burst[len(burst)-1].At), stamp(burst[len(burst)-1].At.Add(HostSettle)))}
	e.children = v.eventChildren(h.Name, CauseFailures, burst, "died in a burst of deaths on host")
	return e, true
}

// Burst is the latest burst of deaths, oldest first: the latest run of
// deaths, each within FailureWindow of the one before it, of at least
// FailureBurst items, or none. One item dying again is its own failure,
// not its host's; a lone death after a burst neither ends nor joins it.
func Burst(deaths []control.HostEvent) []control.HostEvent {
	sorted := slices.SortedFunc(slices.Values(deaths), func(a, b control.HostEvent) int { return a.At.Compare(b.At) })
	end := len(sorted)
	for i := len(sorted) - 1; i >= 0; i-- {
		if i > 0 && sorted[i].At.Sub(sorted[i-1].At) <= FailureWindow {
			continue
		}
		if items(sorted[i:end]) >= FailureBurst {
			return sorted[i:end]
		}
		end = i
	}
	return nil
}

// items counts the distinct items of events.
func items(events []control.HostEvent) int {
	seen := map[string]bool{}
	for _, e := range events {
		seen[e.Item] = true
	}
	return len(seen)
}

// eventChildren are the children of host's event of cause for the events'
// attempts whose items v holds.
func (v View) eventChildren(host, cause string, events []control.HostEvent, what string) []Observation {
	var out []Observation
	for _, ev := range events {
		if t, ok := v.recoveryItem(ev.Item); ok {
			out = append(out, child(t, cause, ev.Attempt, "", fmt.Sprintf("%s's attempt %s %s %s at %s", t.ID, ev.Attempt, what, host, stamp(ev.At))))
		}
	}
	return out
}

// child is the observation of item t's attempt in a host event of cause.
func child(t Item, cause, attempt, run, summary string) Observation {
	return Observation{IncidentKey: control.IncidentKey{Cause: cause, Target: t.ID, Generation: attempt}, Attempt: attempt, Run: run,
		Evidence: control.RecoveryEvidence{Summary: summary, Refs: []string{"item:" + t.ID}}}
}

// generation is a host event's generation: its time, in epoch seconds.
func generation(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

// Unhealthy says why host is not healthy in v, or is empty when it is: it
// answered this pass, it is ready, its run records were read, and each of
// v's sessions there is known, so every attempt there is revalidated.
func (v View) Unhealthy(host string) string {
	h, ok := v.Fleet.Host(host)
	switch {
	case !ok:
		return "it is not in hosts.toml"
	case h.Unreachable != "":
		return "it could not be read"
	case h.Unready() != "":
		return "it is unready: " + h.Unready()
	case h.Status.RunsError != "":
		return "its run records could not be read"
	}
	for _, t := range v.items() {
		if t.Current.Host == host && t.Session != nil && t.Session.Unknown {
			return t.ID + "'s session there is unknown"
		}
	}
	return ""
}

// Replaces nothing a pass decides: the question about an unreachable host
// waits where it is asked, on the same terms (Coordinator.recovers), and
// the notice of a host-wide loss is an immediate one, always sent.
func (HostTrigger) Replaces(Observation, Action) bool { return false }

// Verified reports whether action a of fleet incident inc has met its
// success signal in v. An unpause has once recovery's pause of the host is
// gone. A pause or an evacuation has once the event is over and the host
// healthy: recovery then lifts its pause as the incident closes.
func (HostTrigger) Verified(v View, inc control.Incident, a control.RecoveryAction) (bool, string) {
	h, _ := v.Fleet.Host(inc.Host)
	if recovery.Action(a.Action) == recovery.Unpause {
		if p := h.Record.Recovery; h.Record.Paused && p != nil && p.Incident == inc.ID {
			return false, fmt.Sprintf("recovery's pause of host %s holds", inc.Host)
		}
		return true, fmt.Sprintf("host %s holds no pause of incident %s", inc.Host, inc.ID)
	}
	if v.holds(h, inc.Cause, inc.Generation) {
		return false, fmt.Sprintf("host %s's %s event still holds", inc.Host, inc.Cause)
	}
	if why := v.Unhealthy(inc.Host); why != "" {
		return false, fmt.Sprintf("host %s's %s event is over, but %s", inc.Host, inc.Cause, why)
	}
	return true, fmt.Sprintf("host %s's %s event is over and the host is healthy", inc.Host, inc.Cause)
}

// holds reports whether h's event of cause and generation holds in v, a
// recovery pause's hold aside.
func (v View) holds(h HostLoad, cause, generation string) bool {
	h.Record.Recovery = nil
	return slices.ContainsFunc(v.hostEvents(h), func(e hostEvent) bool { return e.cause == cause && e.generation == generation })
}

// Recheck refuses a decision on a host whose incident's event v no longer
// shows; a pause of a host already paused, or once the operator took the
// incident's pause over; an evacuation off a host this pass did not read,
// its run records included, as recovery never moves work off a host
// blind; and an unpause of a host holding no pause of the incident's, or
// while its event still holds or the host is unhealthy.
func (HostTrigger) Recheck(v View, d Decision) string {
	h, ok := v.Fleet.Host(d.Host)
	if !ok || d.Item != "" {
		return ""
	}
	p, observed := h.Record.Recovery, slices.ContainsFunc(v.hostEvents(h), func(e hostEvent) bool { return e.cause == d.Cause && e.generation == d.Generation })
	switch {
	case d.Action == recovery.Unpause && (!h.Record.Paused || p == nil || p.Incident != d.Incident):
		return fmt.Sprintf("host %s holds no pause of incident %s: recovery never lifts the operator's", d.Host, d.Incident)
	case d.Action == recovery.Unpause && v.holds(h, d.Cause, d.Generation):
		return fmt.Sprintf("host %s's %s event still holds", d.Host, d.Cause)
	case d.Action == recovery.Unpause:
		if why := v.Unhealthy(d.Host); why != "" {
			return fmt.Sprintf("host %s is unhealthy, as %s: recovery lifts its pause only once the host is healthy", d.Host, why)
		}
		return ""
	case !observed:
		return fmt.Sprintf("host %s's %s event is over", d.Host, d.Cause)
	case h.Record.TakenOver == d.Incident:
		return fmt.Sprintf("the operator took over incident %s's pause of host %s: recovery does not pause it again", d.Incident, d.Host)
	case d.Action == recovery.Pause && h.Paused:
		return fmt.Sprintf("host %s is paused already", d.Host)
	case d.Action == recovery.Evacuate && (h.Unreachable != "" || h.Status.RunsError != ""):
		return fmt.Sprintf("host %s could not be read this pass, so nothing shows its sessions stopped: recovery never moves work off it blind", d.Host)
	}
	return ""
}

// HostProbe runs probe d.Probe on d's host from what v holds, as this pass
// read it: its status or its readiness.
func (v View) HostProbe(d Decision) recovery.ProbeResult {
	return v.DispatchProbe(d)
}

// Item is v's item with id, its root or one of its tasks.
func (v View) Item(id string) (Item, bool) { return v.recoveryItem(id) }
