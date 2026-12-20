package reconcile

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestBalancedPlannerObservesLocalEligibilityAndFleetCaps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		claude     int
		capped     bool
		broken     bool
	}{
		{name: "preferred backend", want: "codex", claude: 1},
		{name: "fallback at cap", want: "claude", claude: 1, capped: true},
		{name: "fallback when binary is unlaunchable", want: "claude", claude: 1, broken: true},
		{name: "wait at cap", capped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := fleet(2)
			f.PlannerRatio = true
			f.HarnessRatio = map[string]int{"claude": tc.claude, "codex": 100}
			f.Caps["codex"] = 1
			f.Hosts[0].Harnesses = []string{"claude", "codex"}
			if tc.capped {
				f = otherHost(f)
				f.Hosts[1].Sessions = map[string]int{"codex": 1}
			}
			if tc.broken {
				f.Hosts[0].Status.Unlaunchable = map[string]string{"codex": "binary missing"}
			}
			actions := plannerStart(View{Fleet: f, Root: plan("todo")})
			if tc.want == "" {
				if len(actions) != 0 {
					t.Fatalf("planner should wait, got %+v", actions)
				}
				return
			}
			if len(actions) != 1 || actions[0].Kind != Dispatch || actions[0].Host != f.Local ||
				actions[0].Harness != tc.want || actions[0].Rule != control.RuleRatio {
				t.Fatalf("planner actions = %+v, want %s on %s", actions, tc.want, f.Local)
			}
		})
	}
}
