package reconcile

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Placement marks a wait an unlaunchable or avoided pair causes, naming the
// pair and its reason: one the host would otherwise take, with a free slot
// and the harness under its cap. A wait for slots, a cap, a capability, a
// signed-out harness or a pair it would not take anyway is not marked.
func TestPlacementMarksAWaitCausedByARefusingPair(t *testing.T) {
	avoided := refusedOn(task(2, "todo"), "devbox", "claude", time.Minute)
	heavy := Want{ID: "t2", Requires: []string{"gpu"}}
	for _, tc := range []struct {
		name string
		f    Fleet
		w    Want
		want string
	}{
		{"an unlaunchable pair", cannotLaunch(fleet(2), "claude"), Want{ID: "t2"}, "[{devbox claude " + missingClaude + "}]"},
		{"an avoided pair", fleet(2), want(avoided), "[{devbox claude host devbox does not run claude}]"},
		{"a pinned card on an unlaunchable pair", cannotLaunch(bothHarnesses(2), "claude"), Want{ID: "t2", Harness: "claude"}, "[{devbox claude " + missingClaude + "}]"},
		{"another host waits for slots", otherHostFull(cannotLaunch(fleet(2), "claude")), Want{ID: "t2"}, "[{devbox claude " + missingClaude + "}]"},
		{"full slots", fleet(0), Want{ID: "t2"}, "[]"},
		{"full slots on the unlaunchable host too", cannotLaunch(fleet(0), "claude"), Want{ID: "t2"}, "[]"},
		{"the harness at its cap", atCap(cannotLaunch(fleet(2), "claude")), Want{ID: "t2"}, "[]"},
		{"a missing capability", fleet(2), heavy, "[]"},
		{"an unlaunchable host that lacks a capability", cannotLaunch(fleet(2), "claude"), heavy, "[]"},
		{"an unlaunchable host awaiting its readiness probe", unprobed(cannotLaunch(fleet(2), "claude")), Want{ID: "t2", Repo: "r1"}, "[]"},
		{"an unlaunchable host where the harness is signed out", claudeSignedOut(cannotLaunch(fleet(2), "claude")), Want{ID: "t2"}, "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := atT0(tc.f)
			got := f.Place([]Want{tc.w})
			if len(got) != 1 || got[0].Wait == "" {
				t.Fatalf("placement %+v", got)
			}
			if s := pairsOf(got[0].Refusing); s != tc.want {
				t.Errorf("refusing %s, want %s", s, tc.want)
			}
		})
	}
	// A placement that starts the item marks nothing.
	if got := atT0(otherHost(cannotLaunch(fleet(2), "claude"))).Place([]Want{{ID: "t2"}}); got[0].Wait != "" || got[0].Refusing != nil {
		t.Errorf("placement %+v", got)
	}
}

// pairsOf is each refusing pair's host, harness and reason.
func pairsOf(rs []Refusing) string {
	var out []string
	for _, r := range rs {
		out = append(out, fmt.Sprintf("{%s %s %s}", r.Host, r.Harness, r.Reason))
	}
	return "[" + strings.Join(out, " ") + "]"
}

// unprobed is f with no readiness probe answered on its first host.
func unprobed(f Fleet) Fleet {
	f.Hosts[0].Ready = map[string]Readiness{}
	return f
}

// otherHostFull is f with a second host, laptop, running claude with no
// free slot.
func otherHostFull(f Fleet) Fleet {
	f.Hosts = append(f.Hosts, HostLoad{Name: "laptop", Harnesses: []string{"claude"}})
	return f
}

// atCap is f with claude's cap already reached.
func atCap(f Fleet) Fleet {
	f.Caps["claude"] = 1
	f.Hosts[0].Sessions = map[string]int{"claude": 1}
	return f
}

// claudeSignedOut is f with claude signed out on its first host.
func claudeSignedOut(f Fleet) Fleet {
	f.Hosts[0].Status.SignedOut = []string{"claude"}
	return f
}

// RefusedWaits reads a refused dispatch, the planner's included, at its pair
// with its latest reason, and a ready task placement holds back for a
// refusing pair at the first; nothing else.
func TestRefusedWaitsReadsRefusedDispatchesAndRefusedPlacements(t *testing.T) {
	since := t0.Add(-time.Minute)
	refusing := func(t Item, host string) Item {
		t.Current = control.Attempt{ID: "a" + t.ID[1:], Item: t.ID, Host: host, Harness: "claude", State: "dispatching", Refusals: 2, Refusal: "window open", RefusedSince: since}
		t.Attempt = t.Current.ID
		return t
	}
	planner := refusing(plan("approved"), "devbox")
	held := refusing(task(5, "todo"), "devbox")
	held.Held = true
	fresh := task(6, "running")
	fresh.Current = control.Attempt{ID: "a6", State: "dispatching", Host: "devbox", Harness: "claude"}
	// A launch in flight or unresolved since its refusal, as on a host
	// that stopped answering, and one the operator moved, are not read.
	launching, unresolved, moved := refusing(task(8, "running"), "devbox"), refusing(task(9, "running"), "devbox"), refusing(task(10, "running"), "devbox")
	launching.Current.Launching, unresolved.Current.Unresolved, moved.Current.Ending = true, true, control.EndMoved
	avoided := refusedOn(task(4, "todo"), "devbox", "claude", time.Minute)
	avoided.Refused[0].RefusedSince = t0.Add(-2 * time.Minute)
	// A refusal that ended long ago, its hold over, dates nothing.
	old := refusedOn(task(7, "todo"), "devbox", "claude", time.Hour)
	old.Refused[0].RefusedSince = t0.Add(-time.Hour)
	v := withFleet(view(planner, refusing(task(2, "running"), "laptop"), task(3, "todo"), avoided, held, fresh, old, launching, unresolved, moved), atT0(cannotLaunch(fleet(4), "claude")))
	got := fmt.Sprint(RefusedWaits(v))
	want := fmt.Sprint([]control.RefusedRead{
		{Item: "p1", Host: "devbox", Harness: "claude", Reason: "window open", Since: since},
		{Item: "t2", Host: "laptop", Harness: "claude", Reason: "window open", Since: since},
		{Item: "t3", Host: "devbox", Harness: "claude", Reason: missingClaude},
		{Item: "t4", Host: "devbox", Harness: "claude", Reason: "host devbox does not run claude", Since: t0.Add(-2 * time.Minute)},
		{Item: "t7", Host: "devbox", Harness: "claude", Reason: missingClaude},
	})
	if got != want {
		t.Errorf("reads\n%s\nwant\n%s", got, want)
	}
	if got := RefusedWaits(withFleet(view(plan("planned"), task(3, "todo")), atT0(fleet(0)))); len(got) != 0 {
		t.Errorf("a wait for slots is read: %+v", got)
	}
}
