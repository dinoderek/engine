package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// refusedOn is t with an attempt that ended refused on host × harness, ago.
func refusedOn(t Item, host, harness string, ago time.Duration) Item {
	at := control.Attempt{ID: "a9", Item: t.ID, Host: host, Harness: harness, State: "ended", Reason: control.EndRefused,
		Ended: t0.Add(-ago), Refusal: "host " + host + " does not run " + harness}
	t.Current, t.Attempt, t.Vanished = at, at.ID, true
	t.Refused = append(t.Refused, at)
	return t
}

// atT0 is f at the pass time t0.
func atT0(f Fleet) Fleet { f.Now = t0; return f }

// Placement avoids the host and harness of a launch refused for the host's
// own setup: another host takes it, or, for an unpinned card, another
// harness; a pinned harness goes only to another host, and with none the
// task waits, quietly, since the refusal's update has told the operator.
func TestPlacementAvoidsARefusedPair(t *testing.T) {
	refused := refusedOn(task(2, "todo"), "devbox", "claude", time.Minute)
	pinned := harness(refused, "claude")
	for _, tc := range []struct {
		name string
		v    View
		want string
	}{
		{"another host takes it", withFleet(view(plan("planned"), refused), atT0(otherHost(fleet(2)))), "dispatch t2 laptop claude false"},
		{"an unpinned card takes another harness on the host", withFleet(view(plan("planned"), refused), atT0(bothHarnesses(2))), "dispatch t2 devbox codex false"},
		{"a pinned harness goes to another host", withFleet(view(plan("planned"), pinned), atT0(otherHost(bothHarnesses(2)))), "dispatch t2 laptop claude false"},
		{"a pinned harness with no other host waits", withFleet(view(plan("planned"), pinned), atT0(bothHarnesses(2))), ""},
		{"with no other pair the task waits", withFleet(view(plan("planned"), refused), atT0(fleet(2))), ""},
		{"another task is not held by it", withFleet(view(plan("planned"), refused, task(3, "todo")), atT0(fleet(2))), "dispatch t3 devbox claude false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shows(Decide(tc.v)); got != tc.want {
				t.Errorf("actions:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// The avoid lasts control.RefusedHold from the refusal; after it, the pair
// is placed again once status shows it launchable, and not while status
// says it cannot launch.
func TestARefusedPairComesBackOnceItsHoldPassedAndStatusShowsItLaunchable(t *testing.T) {
	f := atT0(fleet(2))
	w := want(refusedOn(task(2, "todo"), "devbox", "claude", control.RefusedHold-time.Second))
	got := f.Place([]Want{w})
	if len(got) != 1 || got[0].Host != "" || got[0].Notify ||
		!strings.Contains(got[0].Wait, "devbox refused to launch claude (host devbox does not run claude); it is tried again after 2026-11-07T09:00:01Z") {
		t.Fatalf("within the hold: %+v", got)
	}
	w = want(refusedOn(task(2, "todo"), "devbox", "claude", control.RefusedHold))
	if got := cannotLaunch(atT0(fleet(2)), "claude").Place([]Want{w}); len(got) != 1 || got[0].Host != "" {
		t.Errorf("status still says it cannot launch: %+v", got)
	}
	if got := f.Place([]Want{w}); len(got) != 1 || got[0].Host != "devbox" || got[0].Harness != "claude" {
		t.Errorf("after the hold, launchable: %+v", got)
	}
}

// Placement names the rule that picked the harness: the card's pin, the
// operator's move, the ratio, or the default when there is no ratio; and
// the dispatch action carries it.
func TestPlacementNamesTheRuleThatPickedTheHarness(t *testing.T) {
	moved := task(2, "todo")
	moved.Current = control.Attempt{ID: "a8", Host: "laptop", State: "ended", Reason: control.EndMoved, MoveHarness: "codex"}
	movedHost := moved
	movedHost.Current.MoveHarness = ""
	noRatio := bothHarnesses(2)
	noRatio.HarnessRatio = nil
	for _, tc := range []struct {
		name string
		f    Fleet
		w    Want
		want string
	}{
		{"card", bothHarnesses(2), want(harness(task(2, "todo"), "codex")), control.RuleCard},
		{"move", bothHarnesses(2), want(moved), control.RuleMove},
		{"a move without a harness follows the ratio", bothHarnesses(2), want(movedHost), control.RuleRatio},
		{"a move without a harness keeps the card's pin", bothHarnesses(2), want(harness(movedHost, "codex")), control.RuleCard},
		{"ratio", bothHarnesses(2), want(task(2, "todo")), control.RuleRatio},
		{"default", noRatio, want(task(2, "todo")), control.RuleDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.f.Place([]Want{tc.w}); len(got) != 1 || got[0].Host == "" || got[0].Rule != tc.want {
				t.Errorf("placement %+v, want rule %s", got, tc.want)
			}
		})
	}
	acts := Decide(view(plan("planned"), task(2, "todo")))
	if len(acts) != 1 || acts[0].Kind != Dispatch || acts[0].Rule != control.RuleRatio {
		t.Errorf("dispatch %+v", acts)
	}
	planner := Decide(view(plan("approved")))
	if len(planner) != 1 || planner[0].Kind != Dispatch || planner[0].Rule != control.RuleDefault {
		t.Errorf("planner dispatch %+v", planner)
	}
	pinnedPlanner := plan("approved")
	pinnedPlanner.Harness = "claude"
	if got := Decide(view(pinnedPlanner)); len(got) != 1 || got[0].Rule != control.RuleCard {
		t.Errorf("pinned planner dispatch %+v", got)
	}
}

// A move's destination outlives a refused dispatch there: the task still
// goes only where the move sends it, and still avoids the host it was moved
// off.
func TestAMoveOutlivesARefusalAtItsDestination(t *testing.T) {
	moved := control.Attempt{ID: "a8", Host: "devbox", State: "ended", Reason: control.EndMoved, MoveHarness: "codex"}
	r := refusedOn(task(2, "todo"), "laptop", "codex", time.Minute)
	r.Moved = moved
	if w := want(r); w.Avoid != "devbox" || w.Harness != "codex" || w.Pin != control.RuleMove || len(w.Refused) != 1 {
		t.Errorf("want %+v", w)
	}
	moved.MoveHost = "laptop"
	r.Moved = moved
	if w := want(r); w.Host != "laptop" || w.Avoid != "" {
		t.Errorf("want %+v", w)
	}
	if w := want(refusedOn(task(2, "todo"), "laptop", "codex", time.Minute)); w.Host != "" || w.Avoid != "" || w.Harness != "" {
		t.Errorf("without a move: %+v", w)
	}
}
