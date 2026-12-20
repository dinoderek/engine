package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestCoordinatorRoutesNewTasksAndPlannersWithTheActiveBalance(t *testing.T) {
	for _, kind := range []string{"task", "plan", "pinned", "expired"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			c, _, _, plan, task := setup(t)
			c.Config.Harnesses["codex"] = c.Config.Harnesses["claude"]
			local := c.Config.Hosts["devbox"]
			local.Harnesses = []string{"claude", "codex"}
			c.Config.Hosts["devbox"], c.Host = local, local
			c.Service.BalanceDefaults = testBalanceDefaults
			now := c.Service.Now()
			c.Service.Now = func() time.Time { return now }
			execute(t, c.Service, control.Request{Op: "balance-change", Balance: &control.BalanceChange{
				Mode: "temporary", Weights: map[string]int{"codex": 1}, Hours: 12,
			}})
			item, want := task, "codex"
			switch kind {
			case "plan":
				mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
				item = plan
			case "pinned":
				mutate(t, c.Service.Store, func(tx *control.Tx) error {
					task.Harness = "claude"
					tx.PutItem(task)
					return nil
				})
				want = "claude"
			case "expired":
				now = now.Add(12 * time.Hour)
				want = "claude"
			}
			pass(t, c)
			pass(t, c)
			st, err := snapshotOf(c.Service.Store)
			if err != nil {
				t.Fatal(err)
			}
			at := st.Attempts[st.Items[item.ID].Attempt]
			if at.Harness != want {
				t.Fatalf("%s launched on %q, want %q", item.ID, at.Harness, want)
			}
		})
	}
}

func TestLimitMoveAdviceUsesActiveBackendWeights(t *testing.T) {
	t.Parallel()
	c, _, _ := limitedRunning(t, time.Hour, true)
	c.Service.BalanceDefaults = testBalanceDefaults
	execute(t, c.Service, control.Request{Op: "balance-change", Balance: &control.BalanceChange{
		Mode: "temporary", Weights: map[string]int{"claude": 1}, Hours: 12,
	}})
	pass(t, c)
	if questions := hostQuestions(c); len(questions) != 0 {
		t.Fatalf("limit advice offered a move to an excluded backend: %+v", questions)
	}
}

func testBalanceDefaults() (control.BalanceDefaults, error) {
	return control.BalanceDefaults{Backends: map[string]int{"claude": 2, "codex": 2}, Default: "claude"}, nil
}
