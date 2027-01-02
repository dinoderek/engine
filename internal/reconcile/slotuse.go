package reconcile

import (
	"maps"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// Waiting is a ready task placement could not start, and why.
type Waiting struct {
	Version int
	Want    Want
	Reason  string
}

// Waits are v's ready tasks that placement does not start now, in start
// order, and v's fleet once it starts the others; none waits while the
// plan's own step comes first.
func Waits(v View) ([]Waiting, Fleet) {
	if _, planning := planStep(v); planning || len(v.Lint) > 0 {
		return nil, v.Fleet
	}
	tasks, placed := placements(v)
	var out []Waiting
	after := v.Fleet
	after.Hosts = slices.Clone(after.Hosts)
	for i, p := range placed {
		w := want(tasks[i])
		if p.Wait != "" {
			out = append(out, Waiting{Version: tasks[i].Version, Want: w, Reason: p.Wait})
			continue
		}
		at := slices.IndexFunc(after.Hosts, func(h HostLoad) bool { return h.Name == p.Host })
		h := &after.Hosts[at]
		if p.Lender != "" {
			h.Lending++ // its lender's slot and session are charged already
			continue
		}
		h.start(after.heavy(w))
		h.Sessions = maps.Clone(h.Sessions)
		if h.Sessions == nil {
			h.Sessions = map[string]int{}
		}
		h.Sessions[p.Harness]++
		if _, one, _ := after.gate(p.Host, p.Harness); one && w.APIKeyName == "" {
			if after.reservedProbes == nil {
				after.reservedProbes = map[pair]bool{}
			}
			after.reservedProbes[pair{p.Host, p.Harness}] = true
		}
	}
	return out, after
}

// HeldBack are the tasks of v that nothing on their own records holds up and
// that placement leaves out all the same, each with what it waits for.
func HeldBack(v View) []Waiting {
	var out []Waiting
	for _, t := range v.Tasks {
		if !t.open() || t.Held || len(t.Blocked) > 0 || t.PlanHold != 0 || t.taken() || v.branchHeld() {
			continue
		}
		if why := v.heldBack(t); why != "" {
			out = append(out, Waiting{Version: t.Version, Want: Want{ID: t.ID}, Reason: why})
		}
	}
	return out
}

func (v View) heldBack(t Item) string {
	s := t.observed()
	switch wait := v.MoveWait(t); {
	case len(v.Lint) > 0:
		return "its plan fails its lint"
	case wait != "":
		return wait
	case t.LimitHeld:
		return "it is held after a usage limit or a rejected API key"
	case t.Withheld:
		return "recovery holds its next start"
	case s.Unknown:
		return "its last session's host could not be read"
	case s.Live, v.Fleet.LiveAnywhere(t.Name):
		return "a window under its name is still open"
	}
	return ""
}

// start takes the slot of a session about to start.
func (h *HostLoad) start(heavy bool) {
	left := h.free().take(heavy)
	h.FreeSlots, h.FreeHeavySlots = left.all, left.heavy
	if heavy {
		h.Heavy++
	}
}

// SlotUses is how f's hosts use their slots, and why each one's free slot is
// not used while waits, every plan's in start order, do not start.
func SlotUses(f Fleet, waits []Waiting) []control.SlotUse {
	running := f.Running()
	out := make([]control.SlotUse, 0, len(f.Hosts))
	for _, h := range f.Hosts {
		u := control.SlotUse{Host: h.Name, Paused: h.launchPaused("")}
		if h.Unreachable != "" {
			u.Unreachable, u.Idle = true, &control.SlotIdle{Code: control.IdleUnreachable, Detail: h.Unreachable}
			out = append(out, u)
			continue
		}
		free := h.free()
		u.Slots, u.HeavySlots = h.Status.Slots, h.Status.HeavySlots
		u.Busy, u.HeavyBusy = max(0, u.Slots-free.all), min(u.HeavySlots, h.Heavy)
		for _, harness := range h.Harnesses {
			if f.limitWait(h.Name, harness) != "" {
				u.Limited = append(u.Limited, harness)
			}
		}
		slices.Sort(u.Limited)
		if free.all > 0 {
			idle := f.idle(h, waits, running)
			u.Idle = &idle
		}
		out = append(out, u)
	}
	return out
}

// held reports whether an upgrade or a quiet hold keeps every launch off the
// host. The View's record has a quiet hold only while it is in force.
func (h HostLoad) held() bool { return h.heldText() != "" }

// heldText says until when the host is held, empty when it is not.
func (h HostLoad) heldText() string {
	switch {
	case h.Record.Upgrade != nil:
		return "held until engine upgrade's setup of it passes"
	case h.Record.Quiet != nil:
		return h.Record.Quiet.WaitText()
	}
	return ""
}

// idleRank orders the reasons waiting tasks leave one slot free, the one a
// report shows first; between equals the task that starts first gives it.
var idleRank = []string{control.IdleNoHeavySlot, control.IdleUsageLimit, control.IdleOther}

// idle is why h's free slot is not used.
func (f Fleet) idle(h HostLoad, waits []Waiting, running map[string]int) control.SlotIdle {
	switch {
	case h.held():
		return control.SlotIdle{Code: control.IdlePaused, Detail: h.heldText()}
	case h.launchPaused(""):
		return control.SlotIdle{Code: control.IdlePaused}
	case len(waits) == 0:
		return control.SlotIdle{Code: control.IdleNothingReady}
	}
	var reasons []control.SlotIdle
	for _, w := range waits {
		reasons = append(reasons, f.leaves(h, w, running)...)
	}
	return slices.MinFunc(reasons, func(a, b control.SlotIdle) int {
		return slices.Index(idleRank, a.Code) - slices.Index(idleRank, b.Code)
	})
}

// leaves is why w leaves h's free slot unused: a reason for each harness it
// could start with.
func (f Fleet) leaves(h HostLoad, w Waiting, running map[string]int) []control.SlotIdle {
	because := func(code, detail string) control.SlotIdle {
		return control.SlotIdle{Code: code, Detail: w.Want.ID + ": " + detail}
	}
	names, _, err := f.harnesses(w.Want, running)
	if err != nil || len(names) == 0 {
		return []control.SlotIdle{because(control.IdleOther, w.Reason)}
	}
	var out []control.SlotIdle
	for _, name := range names {
		v := f.hostVerdict(w.Want, h, name, nil)
		switch {
		case v.limited:
			out = append(out, because(control.IdleUsageLimit, v.wait))
		case v.skip:
			out = append(out, because(control.IdleOther, "it can only start on "+w.Want.Host))
		case v.lack != "" || v.wait != "":
			out = append(out, because(control.IdleOther, v.lack+v.wait))
		case f.heavy(w.Want) && h.free().heavy < 1:
			out = append(out, because(control.IdleNoHeavySlot, "it needs a heavy slot"))
		default:
			// Its harness is at its cap, or its slot opened after its turn.
			out = append(out, because(control.IdleOther, w.Reason))
		}
	}
	return out
}

// UsableSlots counts each host's slots once even if multiple harnesses fit.
// A slot can open between the task's turn and the last read of the pass.
func (f Fleet) UsableSlots(w Want) int {
	running := f.Running()
	names, _, err := f.harnesses(w, running)
	if err != nil {
		return 0
	}
	seen := map[string]bool{}
	total := 0
	for _, name := range names {
		if running[name] >= f.Caps[name] {
			continue
		}
		fits, _, _, _ := f.fits(w, name, f.reservedProbes)
		for _, h := range fits {
			if !seen[h.Name] {
				total += h.free().left(f.heavy(w))
				seen[h.Name] = true
			}
		}
	}
	return total
}
