package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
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
	t.Parallel()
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

func TestWaitingNeverChangesPriority(t *testing.T) {
	t.Parallel()
	c, h, repo, _, base := setup(t)
	h.status.FreeSlots = 0
	pass(t, c)
	pass(t, c)
	now := c.now()
	c.Service.Now = func() time.Time { return now.Add(24 * time.Hour) }
	other := priorityPlan(t, c, repo.ID, "P1")
	mid := priorityTask(t, c, other, "")
	execute(t, c.Service, control.Request{Op: "run", ID: other.ID})
	pass(t, c)
	h.status.FreeSlots = 1
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[mid.ID].Attempt == "" || st.Items[base.ID].Attempt != "" {
		t.Fatal("only the ready P1 task should start before the older P2 task")
	}
}

func TestWaitReasonsAcrossTurns(t *testing.T) {
	t.Parallel()
	board := &HostBoard{}
	board.waits = map[string]map[string]placementWait{"plan": {"first": {version: 1, reason: "busy"}}}
	v := reconcile.View{Root: reconcile.Item{Item: control.Item{ID: "plan"}}}
	first := control.Item{ID: "first", Plan: "plan", Version: 1}
	board.RecordWaits(v, nil, true)
	if board.PlacementWait(first) != "busy" {
		t.Fatal("lost earlier wait")
	}
	board.RecordWaits(v, nil, false)
	if board.PlacementWait(first) != "" {
		t.Fatal("kept stale wait")
	}
}

// Create the younger plan's task first. Ties use plan creation order even
// when task numbers, last edits and the order of run requests disagree.
func TestEqualPriorityStartsOldestPlan(t *testing.T) {
	t.Parallel()
	c, h, repo, _, _ := setup(t)
	older := priorityPlan(t, c, repo.ID, "P2")
	newer := priorityPlan(t, c, repo.ID, "P1")
	firstTask := priorityTask(t, c, newer, "")
	secondTask := priorityTask(t, c, older, "")
	execute(t, c.Service, control.Request{Op: "run", ID: newer.ID})
	older = execute(t, c.Service, control.Request{Op: "run", ID: older.ID})
	execute(t, c.Service, control.Request{Op: "priority", ID: older.ID, Version: older.Version, Item: control.Item{Priority: "P1"}})
	h.status.FreeSlots = 1
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[secondTask.ID].Attempt == "" || st.Items[firstTask.ID].Attempt != "" {
		t.Fatal("the older P1 plan should win the only slot")
	}
}

func TestBlockingWorkInheritsDispatchRankOnly(t *testing.T) {
	t.Parallel()
	c, _, repo, p, base := setup(t)
	middle := priorityTask(t, c, p, "", base.ID)
	top := priorityTask(t, c, p, "", middle.ID)
	waiting := priorityPlan(t, c, repo.ID, "P0")
	execute(t, c.Service, control.Request{Op: "run", ID: waiting.ID, Item: control.Item{After: []string{top.ID}}})
	pass(t, c)
	check := func(want int) {
		t.Helper()
		turns, _, err := c.coordinated()
		if err != nil || len(turns) != 1 || turns[0].rank != want || !turns[0].allowed[base.ID] {
			t.Fatalf("got %+v, %v", turns, err)
		}
	}
	check(0)
	execute(t, c.Service, control.Request{Op: "stop", ID: waiting.ID})
	check(2)
}

func readStatusReport(t *testing.T, c *Coordinator) *control.StatusReport {
	t.Helper()
	c.Service.StatusPass = c.Board.StatusPass
	out, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: control.OpStatus})
	if err != nil {
		t.Fatal(err)
	}
	return out.Status
}

func TestStatusOrderMatchesDispatchTurns(t *testing.T) {
	t.Parallel()
	c, h, repo, first, low := setup(t)
	c.Board = &HostBoard{}
	harness := c.Config.Harnesses[c.Config.DefaultHarness]
	harness.MaxSessions = 3
	c.Config.Harnesses[c.Config.DefaultHarness] = harness
	high := priorityTask(t, c, first, "P0")
	priorityTask(t, c, first, "", low.ID, high.ID)
	second := priorityPlan(t, c, repo.ID, "P1")
	mid := priorityTask(t, c, second, "")
	execute(t, c.Service, control.Request{Op: "run", ID: second.ID})
	h.status.FreeSlots = 0
	pass(t, c)
	pass(t, c)
	next := readStatusReport(t, c).Next
	if len(next) != 3 || next[0].ID != high.ID || next[1].ID != mid.ID || next[2].ID != low.ID {
		t.Fatalf("next %+v", next)
	}
	for i, n := range next {
		h.status.FreeSlots = 1
		pass(t, c)
		st, _ := snapshotOf(c.Service.Store)
		if len(h.launches) != i+1 || st.Items[n.ID].Attempt == "" {
			t.Fatalf("start %d: want %s, got %+v", i, n.ID, st.Items)
		}
	}
}
