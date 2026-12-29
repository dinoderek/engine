package reconcile

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestCreditsReplaceOnlyCompatibleExecutorsAfterOrdinaryPlacement(t *testing.T) {
	t.Parallel()
	f := fleet(1)
	f.Hosts[0].Sessions = map[string]int{"claude": 1}
	f.Caps["claude"] = 2
	f.Credits = []Credit{{Attempt: "a1", Host: "devbox", Harness: "claude"}}
	w := Want{Executor: true}
	got := f.Place([]Want{w, {}, w, w})
	if got[0].Wait != "" || got[0].Lender != "" || got[1].Wait == "" || got[2].Lender != "a1" || got[3].Wait == "" {
		t.Fatalf("placement %+v", got)
	}
	f.Caps["claude"] = 1
	for _, set := range []func(*Fleet){
		func(f *Fleet) { f.Hosts[0].Paused = true },
		func(f *Fleet) { f.Credits[0].Host = "other" },
		func(f *Fleet) { f.Credits[0].Harness = "other" },
		func(f *Fleet) { f.Credits[0].Heavy = true },
		func(f *Fleet) { f.Hosts[0].Sessions["claude"] = 2 },
	} {
		g := fleet(1)
		g.Hosts[0].Sessions = map[string]int{"claude": 1}
		g.Credits = []Credit{f.Credits[0]}
		g.Caps = f.Caps
		set(&g)
		if p := g.Place([]Want{w})[0]; p.Wait == "" {
			t.Errorf("incompatible %+v", p)
		}
	}
}

func TestCreditUsesOnlyItsOwnEligibleHarness(t *testing.T) {
	t.Parallel()
	f := fleet(0)
	f.Hosts[0].Harnesses = []string{"claude", "codex"}
	f.Hosts[0].Sessions = map[string]int{"codex": 1}
	f.Caps["codex"] = 2
	f.HarnessRatio["codex"] = 1
	f.HarnessRatio["claude"] = 9
	f.Credits = []Credit{{Attempt: "a1", Host: "devbox", Harness: "codex"}}
	got := f.Place([]Want{{Executor: true, Harness: "claude"}, {Executor: true}})
	if got[0].Wait == "" || got[1].Harness != "codex" || got[1].Lender != "a1" || got[1].Rule != control.RuleRatio {
		t.Fatal(got)
	}
	delete(f.HarnessRatio, "codex")
	if f.Place([]Want{{Executor: true}})[0].Wait == "" {
		t.Fatal("ignored ratio exclusion")
	}
}
