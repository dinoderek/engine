package controlrun

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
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

// parked is a task that waits, its old session on devbox and a repair it
// waits on, with mac free to take its resume.
type parked struct {
	c            *Coordinator
	devbox, mac  *host
	task, repair control.Item
	first        control.Attempt
}

// newParked has the task's session on devbox suspend it; before runs just
// ahead of the first pass that could release that session.
func newParked(t *testing.T, before func(p *parked)) *parked {
	t.Helper()
	c, devbox, _, _, task := setup(t)
	p := &parked{c: c, devbox: devbox, task: task}
	p.mac = twoHosts(c, devbox)
	p.mac.status.FreeSlots, p.mac.status.FreeHeavySlots = 0, 0
	p.repair = repairPlan(t, c, task)
	p.first = suspendOn(t, c, task, p.repair.ID)
	if p.first.Host != "devbox" {
		t.Fatalf("the task ran on %s", p.first.Host)
	}
	before(p)
	pass(t, c)
	return p
}

// delivered finishes the repair, with only mac's slots free, and passes.
func (p *parked) delivered(t *testing.T) {
	t.Helper()
	finishRepair(t, p.c, p.mac, p.repair.ID)
	p.mac.status.FreeHeavySlots = 1
	p.devbox.status.FreeSlots = 0
	for range 3 {
		pass(t, p.c)
	}
}

// wantResumed fails unless the task was dispatched once more, on h, named.
func (p *parked) wantResumed(t *testing.T, h *host, name string) {
	t.Helper()
	at := triesOf(t, p.c, p.task.ID)
	last := at[len(at)-1]
	if len(at) != 2 || last.Host != name || !h.launches[last.RunID].Spawn.Resume || h.launches[last.RunID].Branch != p.first.Branch {
		t.Fatalf("attempts %+v, want one resume on %s", at, name)
	}
}

// wantHeld fails if the task was dispatched again, or unless its operator
// was told once of a wait for its host, with a command that ends it.
func (p *parked) wantHeld(t *testing.T) {
	t.Helper()
	notes := operatorNotices(t, p.c, p.task.ID)
	if n := len(triesOf(t, p.c, p.task.ID)); n != 1 || len(notes) != 1 || !strings.Contains(notes[0].Body, "engine task move "+p.task.ID+" --yes") {
		t.Fatalf("%d attempts, notices %+v; want the task held and its operator told once", n, notes)
	}
}

func (p *parked) move(t *testing.T) {
	t.Helper()
	execute(t, p.c.Service, control.Request{Op: "task-move", ID: p.task.ID, Move: &control.MoveRequest{Confirm: true}})
	pass(t, p.c)
}

// A window already gone, as after a crash or a lost reply, is still
// released, so the branch is pushed before a resume elsewhere.
func TestAWaitWhoseWindowIsGoneIsPushedBeforeItResumesElsewhere(t *testing.T) {
	t.Parallel()
	p := newParked(t, func(p *parked) { p.devbox.status.Windows = nil })
	if !slices.Equal(p.devbox.outcomes, []hostops.Outcome{hostops.RunMoved}) {
		t.Fatalf("devbox released %v with %v", p.devbox.released, p.devbox.outcomes)
	}
	p.delivered(t)
	p.wantResumed(t, p.mac, "mac")
}

// No resume starts before the old session's release is recorded.
func TestAWaitWhoseReleaseFailsHoldsItsResume(t *testing.T) {
	t.Parallel()
	p := newParked(t, func(p *parked) {
		p.devbox.releaseErr = errors.New("ssh: exit 255")
		p.devbox.status.Windows[0].Alive = false
	})
	p.delivered(t)
	if n := len(triesOf(t, p.c, p.task.ID)); n != 1 {
		t.Fatalf("%d attempts before the release", n)
	}
	p.devbox.releaseErr = nil
	pass(t, p.c)
	pass(t, p.c)
	p.wantResumed(t, p.mac, "mac")
}

// leftBehind is a parked task whose repair is delivered, its release having
// left work origin lacks: commits, or uncommitted changes alone. It fails
// unless that started nothing and told the operator once.
func leftBehind(t *testing.T, unpushed string, commits bool) *parked {
	t.Helper()
	p := newParked(t, func(p *parked) { p.devbox.unpushed, p.devbox.onlyUncommitted = unpushed, !commits })
	p.delivered(t)
	notes := operatorNotices(t, p.c, p.task.ID)
	if n := len(triesOf(t, p.c, p.task.ID)); n != 1 || len(notes) != 1 || !strings.Contains(notes[0].Body, unpushed) {
		t.Fatalf("%d attempts, notices %+v; want no resume and one notice", n, notes)
	}
	return p
}

// Commits the release could not push, or work an older host does not tell
// apart from them, hold the resume, on any host, and each
// pass pushes again until origin has them.
func TestAWaitThatLeftCommitsIsPushedAgainBeforeItResumes(t *testing.T) {
	t.Parallel()
	p := leftBehind(t, "2 commits, as the push failed", true)
	p.devbox.status.FreeSlots = 1
	before := len(p.devbox.released)
	pass(t, p.c)
	if len(p.devbox.released) != before+1 || len(triesOf(t, p.c, p.task.ID)) != 1 {
		t.Fatalf("%d releases, want one more, and no resume: %+v", len(p.devbox.released), triesOf(t, p.c, p.task.ID))
	}
	wantStuck(t, p.c, "at the first failures")
	later(p.c, reconcile.ReleaseFailWait-time.Second)
	pass(t, p.c)
	wantStuck(t, p.c, "just below the limit")
	later(p.c, time.Second)
	pass(t, p.c)
	wantStuck(t, p.c, "at the limit", p.task.ID+"/blocked")
	since := stuckNow(t, p.c)[0].Since
	p.devbox.outage = true
	later(p.c, time.Minute)
	pass(t, p.c)
	wantStuck(t, p.c, "while its host is not read", p.task.ID+"/blocked")
	p.devbox.outage, p.devbox.releaseErr = false, errors.New("tmux: server exited")
	pass(t, p.c)
	p.devbox.releaseErr = nil
	pass(t, p.c)
	wantStuck(t, p.c, "once the host answers and the push still fails", p.task.ID+"/blocked")
	if got := stuckNow(t, p.c)[0].Since; !got.Equal(since) {
		t.Errorf("the outage moved its start from %s to %s", since, got)
	}
	p.devbox.status.FreeSlots, p.devbox.unpushed = 0, ""
	pass(t, p.c)
	wantStuck(t, p.c, "once it is pushed")
	pass(t, p.c)
	p.wantResumed(t, p.mac, "mac")
}

// A host that now and then misses a read does not start the wait again.
func TestAnUnpushedBranchIsStuckThoughItsHostMissesReads(t *testing.T) {
	t.Parallel()
	p := leftBehind(t, "2 commits, as the push failed", true)
	for i := range int(reconcile.ReleaseFailWait / time.Minute) {
		p.devbox.outage = i%4 == 0
		later(p.c, time.Minute)
		pass(t, p.c)
	}
	wantStuck(t, p.c, "after the limit", p.task.ID+"/blocked")
}

// Uncommitted changes alone are resumed on the host that has them, though
// another has room.
func TestAWaitThatLeftUncommittedChangesResumesOnItsHost(t *testing.T) {
	t.Parallel()
	p := leftBehind(t, "uncommitted changes in /wt", false)
	p.devbox.status.FreeSlots = 1
	pass(t, p.c)
	p.wantResumed(t, p.devbox, "devbox")
}

// The operator can still send either elsewhere, without that work.
func TestAWaitThatLeftWorkCanBeMovedOnWithoutIt(t *testing.T) {
	t.Parallel()
	for _, commits := range []bool{true, false} {
		t.Run(fmt.Sprintf("commits %v", commits), func(t *testing.T) {
			t.Parallel()
			p := leftBehind(t, "work left on devbox", commits)
			p.move(t)
			pass(t, p.c)
			p.wantResumed(t, p.mac, "mac")
		})
	}
}

// Once released, the task no longer needs its old host to answer.
func TestAReleasedWaitResumesThoughItsOldHostIsGone(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(*parked){
		"unread":  func(p *parked) { p.devbox.outage = true },
		"removed": func(p *parked) { delete(p.c.Config.Hosts, "devbox") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newParked(t, func(*parked) {})
			lose(p)
			p.delivered(t)
			p.wantResumed(t, p.mac, "mac")
		})
	}
}

// A host lost before it released the session holds the resume: the operator
// is told once the repair is delivered, not before, and can move the task on.
func TestAnUnreleasedWaitOnALostHostIsToldAndCanBeMoved(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(*parked){
		"unread":  func(p *parked) { p.devbox.outage = true },
		"removed": func(p *parked) { delete(p.c.Config.Hosts, "devbox") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newParked(t, lose)
			if n := operatorNotices(t, p.c, p.task.ID); len(n) != 0 {
				t.Fatalf("told while the repair is pending: %+v", n)
			}
			p.delivered(t)
			p.wantHeld(t)
			p.move(t)
			p.wantResumed(t, p.mac, "mac")
		})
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
