package reconcile

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// DispatchLeftNothing says what a successful read of a dispatching
// attempt's host shows of it, from the host's windows and runs, or is
// empty when it shows nothing: no window named name, live or dead, and no
// run record of the attempt's run, so no launch of it is in place to
// adopt. It is the evidence rule of the operator's attempt reconcile and
// of recovery's alike. A spawn still in flight shows neither, and may open
// an orphan window later: that window blocks the next dispatch of the
// name until it is removed.
func DispatchLeftNothing(windows []hostops.Window, runs []hostops.Run, name string, at control.Attempt) string {
	for _, w := range windows {
		if w.Name == name {
			return fmt.Sprintf("dispatch has not completed: host %s has a window %s", at.Host, name)
		}
	}
	for _, r := range runs {
		if r.Record.RunID != at.RunID {
			continue
		}
		if _, window, _ := strings.Cut(r.Record.Tmux, ":"); window == "" {
			return fmt.Sprintf("host %s has an incomplete run record for %s, which a spawn that died before its window left; "+
				"once no window %s is open, remove %s on the host and reconcile again", at.Host, at.RunID, name, r.Dir)
		}
		return fmt.Sprintf("dispatch has not completed: host %s has a run record for %s", at.Host, at.RunID)
	}
	return ""
}

// DispatchProbe runs probe d.Probe on d's target from what v holds, as
// this pass read it: a host's status or its readiness, or an item's run
// record and window on its dispatch's host.
func (v View) DispatchProbe(d Decision) recovery.ProbeResult {
	r := recovery.ProbeResult{Name: d.Probe, Target: d.Target.ID, At: v.Now}
	switch d.Probe {
	case recovery.HostStatus:
		r.OK, r.Untrusted = v.hostProbe(d.Target.ID)
	case recovery.Readiness:
		r.OK, r.Untrusted = v.readinessProbe(d.Target.ID)
	case recovery.RunRecord:
		r.OK, r.Untrusted = v.runProbe(d.Target.ID)
	default:
		r.Untrusted = fmt.Sprintf("the dispatch class runs no %s probe", d.Probe)
	}
	return r
}

// hostProbe is host's status as this pass read it.
func (v View) hostProbe(host string) (bool, string) {
	h, ok := v.Fleet.Host(host)
	switch {
	case !ok:
		return false, host + " is not in hosts.toml"
	case h.Unreachable != "":
		return false, "unreachable this pass: " + h.Unreachable
	}
	return true, fmt.Sprintf("reachable; %d free slots; %d live windows; %s", h.FreeSlots, len(h.Live), h.Unready())
}

// readinessProbe is what this pass knows of host's readiness: whether it
// is paused or its tmux directory is gone, each harness's launchability
// and sign-in, and the newest readiness probe of each repo, which the
// coordinator reruns every ReadyEvery.
func (v View) readinessProbe(host string) (bool, string) {
	h, ok := v.Fleet.Host(host)
	switch {
	case !ok:
		return false, host + " is not in hosts.toml"
	case h.Unreachable != "":
		return false, "unreachable this pass: " + h.Unreachable
	}
	parts := []string{fmt.Sprintf("paused %t", h.Paused)}
	if why := h.Unready(); why != "" {
		parts = append(parts, "unready: "+why)
	}
	for _, name := range h.Harnesses {
		state := "launchable"
		if why := h.Unlaunchable(name); why != "" {
			state = "cannot launch: " + why
		} else if h.SignedOut(name) {
			state = "signed out"
		}
		parts = append(parts, name+" "+state)
	}
	ready := h.readiness(v.Root.Repo)
	parts = append(parts, fmt.Sprintf("repo %s: probed %t, %s", v.Root.Repo, ready.Known, cmp.Or(ready.Unready, "ready")))
	return true, strings.Join(parts, "; ")
}

// runProbe is what item's dispatch's host showed of it this pass: its
// window by name and its run record.
func (v View) runProbe(item string) (bool, string) {
	t, ok := v.recoveryItem(item)
	if !ok || t.Current.ID == "" {
		return false, item + " has no attempt"
	}
	at := t.Current
	h, ok := v.Fleet.Host(at.Host)
	switch {
	case !ok:
		return false, at.Host + " is not in hosts.toml"
	case h.Unreachable != "":
		return false, "unreachable this pass: " + h.Unreachable
	case h.Status.RunsError != "":
		return false, "run records unreadable: " + h.Status.RunsError
	}
	window := "no window " + t.Name
	for _, w := range h.Status.Windows {
		if w.Name == t.Name {
			window = fmt.Sprintf("window %s alive %t", t.Name, w.Alive)
		}
	}
	run := "no run record of " + at.RunID
	for _, r := range h.Status.Runs {
		if r.Record.RunID == at.RunID {
			run = fmt.Sprintf("run record of %s, tmux %q", at.RunID, r.Record.Tmux)
		}
	}
	return true, fmt.Sprintf("%s on %s is %s; %s; %s", at.ID, at.Host, at.State, window, run)
}

// dispatchEv is item t's dispatch as the coordinator holds it: its
// reserved attempt's launch and refusals, or, for a ready task with no
// such attempt, why placement holds it; nil when neither.
func (v View) dispatchEv(t Item) *recovery.DispatchEv {
	at := t.Current
	if at.State == "dispatching" {
		return &recovery.DispatchEv{Reserved: at.Started, Refusals: at.Refusals, RefusedSince: at.RefusedSince,
			RefusalCause: at.RefusalCause, Launching: at.Launching, Unresolved: at.Unresolved, Ending: at.Ending,
			Untrusted: strings.Join(nonEmpty(at.Refusal, at.ReplayWait), "; ")}
	}
	cands, placed := placements(v)
	for i, p := range placed {
		if cands[i].ID == t.ID && p.Wait != "" {
			ev := &recovery.DispatchEv{Untrusted: p.Wait}
			if len(p.Refusing) > 0 {
				ev.RefusedSince = p.Refusing[0].Since
			}
			return ev
		}
	}
	return nil
}

// nonEmpty are the texts that are not empty.
func nonEmpty(texts ...string) []string {
	var out []string
	for _, s := range texts {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
