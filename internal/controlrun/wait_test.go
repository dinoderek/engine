package controlrun

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// suspendOn has task's own session suspend it until dep is delivered, and
// returns the attempt that ended.
func suspendOn(t *testing.T, c *Coordinator, task control.Item, dep string) control.Attempt {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	item := st.Items[task.ID]
	out, err := c.Service.Execute(control.Actor{Name: item.Attempt, Role: "worker", Attempt: item.Attempt},
		control.Request{Op: "task-wait", ID: task.ID, Version: item.Version, Item: control.Item{After: []string{dep}}, Key: control.Secret()})
	if err != nil {
		t.Fatal(err)
	}
	return *out.Attempt
}

// repairPlan has the seeded plan's task run, then adds the todo repair it
// comes to need.
func repairPlan(t *testing.T, c *Coordinator, task control.Item) (repair control.Item) {
	t.Helper()
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	return execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Repair", Repo: task.Repo, Plan: task.Plan, Body: task.Body}})
}

// moveTo sets item id's state, whatever moves it there.
func moveTo(t *testing.T, c *Coordinator, id, state string) {
	t.Helper()
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(id)
		item.State = state
		item.Version++
		tx.PutItem(item)
		return nil
	})
}

// finishRepair delivers the repair, whose host h then has a slot free.
func finishRepair(t *testing.T, c *Coordinator, h *host, repair string) {
	t.Helper()
	h.status.FreeSlots = 1
	moveTo(t, c, repair, "done")
}

// triesOf are task's attempts, oldest first.
func triesOf(t *testing.T, c *Coordinator, task string) (out []control.Attempt) {
	t.Helper()
	inTx(t, c.Service.Store, func(tx *control.Tx) { out = tx.AttemptsFor(task) })
	return out
}

// A task that waits has its session released, pushing its branch, and is
// dispatched once, resuming that branch, after the repair is delivered,
// though the server restarted while it waited.
func TestAWaitingTaskIsReleasedAndResumesOnceItsRepairIsDelivered(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "db")
	c, h, _, _, task := setupAt(t, path)
	repair := repairPlan(t, c, task)
	first := suspendOn(t, c, task, repair.ID)
	if first.Branch == "" {
		t.Fatalf("the attempt recorded no branch: %+v", first)
	}
	pass(t, c)
	if !slices.Equal(h.released, []string{"demo-" + task.ID[1:]}) || !slices.Equal(h.outcomes, []hostops.Outcome{hostops.RunMoved}) {
		t.Fatalf("released %v with %v, want its window once, pushing the branch", h.released, h.outcomes)
	}
	pass(t, c)
	if at := triesOf(t, c, repair.ID); len(at) != 1 || at[0].State != "running" {
		t.Fatalf("the repair did not start: %+v", at)
	}

	store := restartStore(t, c.Service.Store, path)
	status := h.status
	c, h = coordinatorOn(t, store)
	h.status = status
	pass(t, c)
	if n := len(triesOf(t, c, task.ID)); n != 1 {
		t.Fatalf("%d attempts while the repair runs, want 1", n)
	}
	finishRepair(t, c, h, repair.ID)
	for range 3 {
		pass(t, c)
	}
	at := triesOf(t, c, task.ID)
	if len(at) != 2 || at[1].State != "running" {
		t.Fatalf("attempts after the repair: %+v, want one more, running", at)
	}
	req := h.launches[at[1].RunID]
	if !req.Spawn.Resume || req.Branch != first.Branch || req.Contains != "" {
		t.Fatalf("the resume asks for branch %q containing %q, resume %v; want %s", req.Branch, req.Contains, req.Spawn.Resume, first.Branch)
	}
	if n := operatorNotices(t, c, task.ID); len(n) != 0 {
		t.Errorf("a wait raised notices: %+v", n)
	}
}

// Work the release could not push is told once, and the resume must start
// from it: a host that lacks it refuses.
func TestAWaitThatLeftCommitsUnpushedResumesOnlyFromThem(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	repair := repairPlan(t, c, task)
	h.unpushed, h.head = "2 commits, as the push failed", "head1"
	suspendOn(t, c, task, repair.ID)
	for range 3 {
		pass(t, c)
	}
	if n := operatorNotices(t, c, task.ID); len(n) != 1 || !strings.Contains(n[0].Body, h.unpushed) {
		t.Fatalf("notices %+v, want one naming what origin lacks", n)
	}
	finishRepair(t, c, h, repair.ID)
	pass(t, c)
	at := triesOf(t, c, task.ID)
	if req := h.launches[at[len(at)-1].RunID]; len(at) != 2 || req.Contains != "head1" {
		t.Fatalf("%d attempts, the last must contain %q, want head1", len(at), req.Contains)
	}
}

// A failed repair starts nothing: the task stays blocked, its operator told
// once, and the repair's later delivery still resumes it.
func TestAFailedRepairDispatchesNothingAndItsLateDeliveryDoes(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	repair := repairPlan(t, c, task)
	suspendOn(t, c, task, repair.ID)
	pass(t, c)
	moveTo(t, c, repair.ID, "failed")
	for range 3 {
		pass(t, c)
	}
	if n := operatorNotices(t, c, task.ID); len(n) != 1 || !strings.Contains(n[0].Body, repair.ID+" failed") || len(triesOf(t, c, task.ID)) != 1 {
		t.Fatalf("notices %+v, attempts %+v", n, triesOf(t, c, task.ID))
	}
	// Its operator retries it, and the retry is delivered.
	moveTo(t, c, repair.ID, "running")
	finishRepair(t, c, h, repair.ID)
	for range 3 {
		pass(t, c)
	}
	if at := triesOf(t, c, task.ID); len(at) != 2 || at[1].State != "running" {
		t.Fatalf("attempts after the late delivery: %+v", at)
	}
}

// One plan-delivery task waits on a sibling: the others keep running, and it
// resumes on the sibling's integration, before the plan is delivered.
func TestAWaitInsideAPlanResumesOnIntegrationWhileSiblingsRun(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	w := d.worker(d.two)
	sibling := d.item(d.three.ID).Attempt
	suspendOn(t, d.c, d.one, d.two.ID)
	pass(t, d.c)
	if d.item(d.three.ID).Attempt != sibling || d.item(d.three.ID).State != "running" || d.item(d.one.ID).State != "todo" {
		t.Fatalf("after the wait: %+v, sibling %+v", d.item(d.one.ID), d.item(d.three.ID))
	}
	d.request(w, d.two, "repair.txt", "fixed\n")
	pass(t, d.c)
	pass(t, d.c)
	if d.item(d.two.ID).Integrated == nil || d.item(d.plan.ID).State == "done" {
		t.Fatalf("the repair was not integrated: %+v", d.item(d.two.ID))
	}
	if at := triesOf(t, d.c, d.one.ID); len(at) != 2 || at[1].State != "running" {
		t.Fatalf("attempts after the integration: %+v", at)
	}
}
