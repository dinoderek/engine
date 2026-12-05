package reconcile

import (
	"strings"
	"testing"
)

const missingClaude = "/h/bin/claude is not an executable claude binary (hosts.toml, host devbox, bin): it does not exist"

// cannotLaunch is f with its first host reporting harness unlaunchable.
func cannotLaunch(f Fleet, harness string) Fleet {
	f.Hosts[0].Status.Unlaunchable = map[string]string{harness: missingClaude}
	return f
}

// Placement skips a host and harness whose pinned binary cannot be launched:
// for another host, or, for an unpinned card, another harness. With no other
// pair the item waits, and the wait names the pair and its reason.
func TestPlacementSkipsAnUnlaunchablePair(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    View
		want []string
	}{
		{"another host takes it", withFleet(view(plan("planned"), task(2, "todo")), otherHost(cannotLaunch(fleet(2), "claude"))),
			[]string{"dispatch t2 laptop claude false"}},
		{"an unpinned card takes another harness on the host", withFleet(view(plan("planned"), task(2, "todo")), cannotLaunch(bothHarnesses(2), "claude")),
			[]string{"dispatch t2 devbox codex false"}},
		{"a pinned card keeps its harness and waits", withFleet(view(plan("planned"), harness(task(2, "todo"), "claude")), cannotLaunch(bothHarnesses(2), "claude")),
			[]string{"notice t2 placement/3"}},
		{"with no other pair the item waits", withFleet(view(plan("planned"), task(2, "todo")), cannotLaunch(fleet(2), "claude")),
			[]string{"notice t2 placement/3"}},
		{"another harness unlaunchable changes nothing", withFleet(view(plan("planned"), task(2, "todo")), cannotLaunch(fleet(2), "codex")),
			[]string{"dispatch t2 devbox claude false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, want := shows(Decide(tc.v)), strings.Join(tc.want, "\n"); got != want {
				t.Errorf("actions:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// The wait names the host, the harness, the reason and the setup command;
// an unreachable host's old status says nothing; the pair is placed again on
// the first status that finds the binary.
func TestAnUnlaunchablePairComesBackOnceTheBinaryIsThere(t *testing.T) {
	f := cannotLaunch(fleet(2), "claude")
	got := f.Place([]Want{{ID: "t2"}})
	if len(got) != 1 || got[0].Host != "" || !got[0].Notify ||
		!strings.Contains(got[0].Wait, "devbox cannot launch claude: "+missingClaude+" (fix it, then `engine setup --host devbox` checks it)") {
		t.Errorf("placement %+v", got)
	}
	if h := unreachable(cannotLaunch(fleet(2), "claude")).Hosts[0]; h.Unlaunchable("claude") != "" {
		t.Errorf("an unreachable host's old status is read: %q", h.Unlaunchable("claude"))
	}
	f.Hosts[0].Status.Unlaunchable = nil
	if got := f.Place([]Want{{ID: "t2"}}); len(got) != 1 || got[0].Host != "devbox" || got[0].Harness != "claude" {
		t.Errorf("once launchable: %+v", got)
	}
}
