package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func priorityPlan(t *testing.T, c *Coordinator, repo, priority string) control.Item {
	t.Helper()
	p := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Other", Repo: repo, Priority: priority}})
	return execute(t, c.Service, control.Request{Op: "approve", ID: p.ID, Version: p.Version})
}

func priorityTask(t *testing.T, c *Coordinator, p control.Item, priority string, deps ...string) control.Item {
	t.Helper()
	return execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: p.Repo, Plan: p.ID, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nCheck", Priority: priority, Depends: deps}})
}

func TestDispatchPriorityAcrossPlans(t *testing.T) {
	c, h, repo, first, low := setup(t)
	high := priorityTask(t, c, first, "P0")
	priorityTask(t, c, first, "", low.ID, high.ID)
	second := priorityPlan(t, c, repo.ID, "P1")
	mid := priorityTask(t, c, second, "")
	execute(t, c.Service, control.Request{Op: "run", ID: second.ID})
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if len(h.launches) != 2 || st.Items[low.ID].Attempt != "" || st.Items[high.ID].Attempt == "" || st.Items[mid.ID].Attempt == "" {
		t.Fatalf("wrong starts: %+v", st.Items)
	}
}

func TestPriorityDependencyAndAge(t *testing.T) {
	c, _, repo, p, base := setup(t)
	middle := priorityTask(t, c, p, "", base.ID)
	top := priorityTask(t, c, p, "", middle.ID)
	waiting := priorityPlan(t, c, repo.ID, "P0")
	execute(t, c.Service, control.Request{Op: "run", ID: waiting.ID, Item: control.Item{After: []string{top.ID}}})
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		root, _ := tx.Item(p.ID)
		root.State = "planned"
		now := c.now()
		turns := schedule(tx, []control.Item{root}, nil, now)
		if len(turns) != 1 || turns[0].rank != 0 || !turns[0].allowed[base.ID] {
			t.Fatal(turns)
		}
		aged := schedule(tx, []control.Item{root}, map[string]time.Time{base.ID: now.Add(-3 * time.Hour)}, now)
		if len(aged) != 2 || aged[0].rank != -1 || !aged[0].allowed[base.ID] || !aged[1].later {
			t.Fatal(aged)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
