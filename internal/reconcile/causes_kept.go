package reconcile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// kept are the causes of had, those the last pass recorded, that found, this
// pass's own, lacks only because a host gave no answer: silence neither ends
// a cause nor starts its time again. One that recovery handles now, or whose
// item moved on, is not kept.
func (v View) kept(found, had []control.Cause, handled []Sighting) []control.Cause {
	still := v.unmarked()
	var out []control.Cause
	for _, c := range had {
		t, ok := v.recoveryItem(c.Item)
		if !ok || slices.ContainsFunc(found, func(o control.Cause) bool { return sameCause(o, c) }) ||
			len(Suppress([]Action{{Kind: Notice, Item: c.Item, Key: c.Key, Attempt: c.Attempt, Stuck: c.Reason}}, handled)) == 0 {
			continue
		}
		if c.Attempt != "" && c.Attempt == t.Current.ID && t.observed().Unknown || v.unpushed(t, c) ||
			still.unplaced(t, c) || still.plannerUnread(c) {
			out = append(out, c)
		}
	}
	return out
}

func sameCause(a, b control.Cause) bool {
	return a.Item == b.Item && a.Reason == b.Reason && a.Key == b.Key
}

// unpushed reports whether c says that t's work set aside is not on origin
// (control.PushCause), and t's host was not read to push it again.
func (v View) unpushed(t Item, c control.Cause) bool {
	h, configured := v.Fleet.Host(t.Current.Host)
	return c.Key == control.PushCause(t.Current.ID) && t.Current.Shelved() && !t.Current.MoveReleased &&
		configured && (h.Unreachable != "" || h.Status.RunsError != "")
}

// placementKey is the key of the cause that no host could start t.
func placementKey(t Item) string { return fmt.Sprintf("placement/%d", t.Version) }

// unplaced reports whether c says that no host could start t, which still
// waits to start, and none that answered this pass could.
func (v View) unplaced(t Item, c control.Cause) bool {
	if c.Key != placementKey(t) || !slices.ContainsFunc(ready(v), func(r Item) bool { return r.ID == t.ID }) {
		return false
	}
	w := want(t)
	f := v.Fleet
	f.Hosts = slices.DeleteFunc(slices.Clone(f.Hosts), func(h HostLoad) bool { return h.silent(w) })
	return f.Place([]Want{w})[0].Notify
}

// silent reports whether the host did not say if it takes w: its status was
// not read, or its readiness for w's repo is not known yet. A paused or held
// host is no silent one: w waits for it.
func (h HostLoad) silent(w Want) bool {
	return !h.launchPaused(w.APIKeyName) && (h.Unreachable != "" || !h.readiness(w.Repo).Known)
}

// plannerKey opens the key of each cause that keeps plan p's planner from
// starting: kind is what holds it.
func plannerKey(p Item, kind string) string { return fmt.Sprintf("planner-%s/%d", kind, p.Version) }

// plannerUnread reports whether c keeps the planner from starting, and the
// pass would start it but that this host did not say whether it can.
func (v View) plannerUnread(c control.Cause) bool {
	p := v.Root
	i := slices.IndexFunc(v.Fleet.Hosts, func(h HostLoad) bool { return h.Name == v.Fleet.Local })
	if c.Item != p.ID || i < 0 {
		return false
	}
	local := v.Fleet.Hosts[i]
	balance := c.Key == plannerKey(p, "balance")
	silent := local.Unreachable != "" || balance && local.silent(Want{Repo: p.Repo})
	if !silent || !balance && !strings.HasPrefix(c.Key, plannerKey(p, "signin")+"/") {
		return false
	}
	local.Unreachable, local.Ready = "", nil
	local.FreeSlots, local.FreeHeavySlots = 1, 1
	v.Fleet.Hosts = slices.Clone(v.Fleet.Hosts)
	v.Fleet.Hosts[i] = local
	acts, _ := planStep(v)
	return slices.ContainsFunc(acts, func(a Action) bool { return a.Kind == Dispatch && a.Item == p.ID })
}
