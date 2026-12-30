package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// kept are the causes of had, those the last pass recorded, that found, this
// pass's own, lacks only because a host gave no answer: silence neither ends
// a cause nor starts its time again. One that recovery handles now, unless
// followed, or whose item moved on, is not kept. Nor does a lint failure end
// one, though it keeps the pass from looking (overlooked).
func (v View) kept(found, had []control.Cause, handled []Sighting) []control.Cause {
	still, overlooked := v.unmarked().asRead(), v.overlooked()
	var out []control.Cause
	for _, c := range had {
		is := func(a Action) bool {
			return a.Item == c.Item && a.Stuck == c.Reason && a.Key == c.Key && a.Attempt == c.Attempt
		}
		t, ok := v.recoveryItem(c.Item)
		a := Action{Kind: Notice, Item: c.Item, Key: c.Key, Attempt: c.Attempt, Stuck: c.Reason}
		replaced := len(Suppress([]Action{a}, handled)) == 0
		if !ok || slices.ContainsFunc(found, func(o control.Cause) bool { return sameCause(o, c) }) || replaced && !followed(a) || c.Ended {
			continue
		}
		// Silence hides the cause from recovery too, which still works on it.
		if replaced != c.Handled && (replaced || slices.ContainsFunc(overlooked, is)) {
			c.Handled, c.Since = replaced, time.Time{} // as if found
		}
		if c.Attempt != "" && c.Attempt == t.Current.ID && t.observed().Unknown || v.unpushed(t, c) || slices.ContainsFunc(overlooked, is) ||
			v.unplaced(still, t, c) || v.plannerUnread(still, c) {
			out = append(out, c)
		}
	}
	return out
}

// overlooked is what a pass that v's lint stops would find if it did not.
func (v View) overlooked() []Action {
	if !v.unlinted() {
		return nil
	}
	v = v.unmarked()
	v.Lint = nil
	return Decide(v)
}

// asRead is v as if each host that gave no answer had answered that nothing
// of an ended attempt is left on it: what else keeps an item from starting.
func (v View) asRead() View {
	read := func(t Item) Item {
		t.StrayUnknown = false
		if t.Session != nil && t.Current.State == "ended" {
			s := *t.Session
			s.Unknown = false
			t.Session = &s
		}
		return t
	}
	v.Root, v.Tasks, v.Fleet.Hosts = read(v.Root), slices.Clone(v.Tasks), slices.Clone(v.Fleet.Hosts)
	for i, t := range v.Tasks {
		v.Tasks[i] = read(t)
	}
	for i := range v.Fleet.Hosts {
		v.Fleet.Hosts[i].Unreachable, v.Fleet.Hosts[i].Status.RunsError = "", ""
	}
	return v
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
// waits to start (still, asRead), and none that answered this pass could.
func (v View) unplaced(still View, t Item, c control.Cause) bool {
	if c.Key != placementKey(t) || !slices.ContainsFunc(ready(still), func(r Item) bool { return r.ID == t.ID }) {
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
// pass would start it (still, asRead) but that this host did not say whether
// it can.
func (v View) plannerUnread(still View, c control.Cause) bool {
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
	h := &still.Fleet.Hosts[i]
	h.Ready, h.FreeSlots, h.FreeHeavySlots = nil, 1, 1
	acts, _ := planStep(still)
	return slices.ContainsFunc(acts, func(a Action) bool { return a.Kind == Dispatch && a.Item == p.ID })
}
