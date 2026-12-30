package reconcile

import (
	"slices"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// What keeps an item from starting on a host stands while that host gives no
// answer, and ends once an answer, or anything else, ends it.
func TestASilentHostKeepsWhatHoldsAStart(t *testing.T) {
	t.Parallel()
	waiting := func(change func(*Item)) View {
		it := task(2, "todo")
		if change != nil {
			change(&it)
		}
		return view(plan("planned"), it)
	}
	out := func(v View) View { return withFleet(v, signedOut(fleet(2), "claude")) }
	silent := func(v View) View { return withFleet(v, unreachable(fleet(2))) }
	unprobed := func(f Fleet) Fleet { f.Hosts[0].Ready = map[string]Readiness{}; return f }
	paused := func(f Fleet) Fleet { f.Hosts[0].Paused = true; return f }
	second := func(f Fleet, free int) Fleet { f = otherHost(f); f.Hosts[1].FreeSlots = free; return f }
	// Sent back after its last session ended on the host.
	retried := func(unknown bool) View {
		s := gone()
		s.Unknown = unknown
		it := with(task(2, "todo"), s)
		it.Current.State, it.Current.Reason = "ended", control.EndFailed
		return view(plan("planned"), it)
	}
	elsewhere := view(plan("planned"), moved(2, "todo", "mac", ""))
	planner := view(plan("approved"))
	ratio := func(f Fleet) Fleet { f.PlannerRatio = true; return f }
	noPlanner := view(plan("approved"))
	noPlanner.Root.Question = 9
	held := []Sighting{{Trigger: DispatchTrigger{}, Observation: Observation{IncidentKey: control.IncidentKey{Target: "t2", Cause: CauseHeld}}}}
	for name, c := range map[string]struct {
		had, now View
		handled  []Sighting
		kept     bool
	}{
		"a task's host unread":                   {had: out(waiting(nil)), now: silent(waiting(nil)), kept: true},
		"a task's host not probed yet":           {had: out(waiting(nil)), now: withFleet(waiting(nil), unprobed(fleet(2))), kept: true},
		"the host of its last session unread":    {had: out(retried(false)), now: silent(retried(true)), kept: true},
		"the host it was moved off unread":       {had: elsewhere, now: silent(elsewhere), kept: true},
		"a host read, and with no slot":          {had: out(waiting(nil)), now: withFleet(waiting(nil), fleet(0))},
		"another host read that runs it":         {had: out(waiting(nil)), now: withFleet(waiting(nil), second(unreachable(fleet(2)), 0))},
		"the unread host paused":                 {had: out(waiting(nil)), now: withFleet(waiting(nil), paused(unreachable(fleet(2))))},
		"the task changed":                       {had: out(waiting(nil)), now: silent(waiting(func(it *Item) { it.Version++ }))},
		"the task held":                          {had: out(waiting(nil)), now: silent(waiting(func(it *Item) { it.Held = true }))},
		"the task running":                       {had: out(waiting(nil)), now: silent(view(plan("planned"), with(task(2, "running"), working())))},
		"recovery handles it":                    {had: out(waiting(nil)), now: silent(waiting(nil)), handled: held, kept: true},
		"a planner's host unread":                {had: out(planner), now: silent(planner), kept: true},
		"a planner's host read, and with none":   {had: out(planner), now: withFleet(planner, fleet(0))},
		"a planner on its question":              {had: out(planner), now: silent(noPlanner)},
		"a balanced planner's host unread":       {had: withFleet(planner, ratio(signedOut(fleet(2), "claude"))), now: withFleet(planner, ratio(unreachable(fleet(2)))), kept: true},
		"a balanced planner's host not probed":   {had: withFleet(planner, ratio(signedOut(fleet(2), "claude"))), now: withFleet(planner, ratio(unprobed(fleet(2)))), kept: true},
		"a planner's host gone from hosts.toml":  {had: out(planner), now: withFleet(planner, Fleet{Local: "devbox"})},
		"a planner's host paused while not read": {had: out(planner), now: withFleet(planner, paused(unreachable(fleet(2))))},
	} {
		had := Causes(c.had, nil, nil)
		if len(had) != 1 {
			t.Fatalf("%s: causes %+v, want one to keep", name, had)
		}
		if got := Causes(c.now, c.handled, had); c.kept != slices.Contains(causeIDs(got), causeIDs(had)[0]) || !c.kept && len(got) != 0 {
			t.Errorf("%s: causes %+v, want it kept %v", name, got, c.kept)
		} else if c.kept && got[0].Handled != (c.handled != nil) {
			t.Errorf("%s: handled %v", name, got[0].Handled)
		}
	}
}

// Recovery that works on a held start as its host goes unread still does: only
// a pass that reads the host tells the start.
func TestAnUnreadHostEndsNoHandling(t *testing.T) {
	t.Parallel()
	v := view(plan("planned"), task(2, "todo"))
	stuck := withFleet(v, signedOut(fleet(2), "claude"))
	had := Causes(stuck, nil, nil)
	had[0].Handled = true
	for name, c := range map[string]struct {
		now     View
		handled bool
	}{"unread": {withFleet(v, unreachable(fleet(2))), true}, "read": {stuck, false}} {
		if got := Causes(c.now, nil, had); len(got) != 1 || got[0].Handled != c.handled {
			t.Errorf("%s: %+v, want handled %v", name, got, c.handled)
		}
	}
}

// What stood before its host went unread still counts while it is, not only
// once that has lasted.
func TestAnUnreadHostDoesNotHideAStandingCause(t *testing.T) {
	t.Parallel()
	keyed := task(2, "todo")
	keyed.APIKeyName, keyed.Harness = "k", "claude"
	v := view(plan("planned"), keyed)
	v.Fleet.CheckKeyHost = func(string, string, string) error { return nil }
	had := Causes(v, nil, nil)
	v.Fleet = unreachable(v.Fleet)
	if got := Causes(v, nil, had); len(had) != 1 || len(got) != 1 || got[0].After != 0 || got[0].Key != had[0].Key {
		t.Errorf("causes %+v after %+v, want it to count at once", got, had)
	}
	fresh := Causes(v, nil, nil)
	if got := Causes(v, nil, fresh); len(got) != 1 || got[0].After != control.RefusedWaitLimit {
		t.Errorf("causes %+v, want its limit", got)
	}
}

// A planner that this host cannot run is told so with or without a free slot.
func TestAPlannersHostIsToldOfWithoutASlot(t *testing.T) {
	t.Parallel()
	for free := range 2 {
		if got := causeIDs(Causes(withFleet(view(plan("approved")), signedOut(fleet(free), "claude")), nil, nil)); !slices.Equal(got, []string{"p1 blocked planner-signin/2/claude"}) {
			t.Errorf("%d slots: causes %q", free, got)
		}
	}
}
