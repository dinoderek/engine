package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// heldAfter is the rig's clock moved on by d, with devbox unable to launch
// claude and mac full: the rig's task is held back by devbox alone.
func (r *dispatchRig) heldAfter(t *testing.T, d time.Duration) {
	t.Helper()
	r.devbox.status.Unlaunchable = map[string]string{"claude": noClaude}
	r.start = r.now
	r.passTo(t, d)
}

// asked counts the refused-launch questions about item.
func (r *dispatchRig) asked(t *testing.T, item string) int {
	t.Helper()
	return r.toOperator(t, "", item+" cannot start:")
}

// A task of a later priority group, which the dispatch trigger does not
// watch, is asked about as in legacy, while the first group's task held
// by the same pair is recovery's.
func TestALaterPriorityGroupsHeldTaskIsAskedAbout(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	first := priorityTask(t, r.c, control.Item{ID: r.task.Plan, Repo: r.task.Repo}, "P0")
	r.heldAfter(t, control.RefusedAskAfter+time.Minute)
	if r.asked(t, r.task.ID) != 1 || r.asked(t, first.ID) != 0 {
		t.Fatalf("asked about %s %d times, %s %d times", r.task.ID, r.asked(t, r.task.ID), first.ID, r.asked(t, first.ID))
	}
	if inc := r.only(t); inc.Target != first.ID {
		t.Errorf("incident %+v", inc)
	}
}

// A task resumed after a stop, whose stopped attempt the dispatch trigger
// leaves to the operator, is asked about as in legacy.
func TestAResumedTasksHoldIsAskedAbout(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.pass(t)
	if r.current(t).State != "running" {
		t.Fatalf("attempt %+v", r.current(t))
	}
	execute(t, r.c.Service, control.Request{Op: "task-stop", ID: r.task.ID})
	r.devbox.status.Windows = nil
	r.pass(t)
	r.pass(t)
	execute(t, r.c.Service, control.Request{Op: "task-resume", ID: r.task.ID})
	r.heldAfter(t, control.RefusedAskAfter+time.Minute)
	if r.asked(t, r.task.ID) != 1 || len(r.incidents(t)) != 0 {
		t.Errorf("asked %d times; incidents %+v; attempt %+v", r.asked(t, r.task.ID), r.incidents(t), r.current(t))
	}
}

// A dispatch following the operator's move is never reassigned off the
// move's host: ended, it would be placed there again.
func TestAMovedDispatchIsNotReassignedOffItsMove(t *testing.T) {
	t.Parallel()
	r := newDispatchRig(t, recovery.Auto)
	r.pass(t)
	claim(t, r.c, r.task)
	r.c.Service.Hosts = readHosts(r.c, "devbox", "mac")
	r.mac.status.FreeSlots, r.mac.status.FreeHeavySlots = 1, 1
	r.mac.refuse, r.mac.refuseCause = "mac is busy", hostops.CauseTransient
	execute(t, r.c.Service, control.Request{Op: "task-move", ID: r.task.ID, Move: &control.MoveRequest{Host: "mac"}})
	r.answer(recovery.Reassign, 15)
	r.start = r.now
	r.passTo(t, reconcile.DispatchWait+4*time.Minute)
	if at := r.current(t); at.Host != "mac" || at.State != "dispatching" {
		t.Fatalf("attempt %+v", at)
	}
	inc := r.only(t)
	if len(inc.Actions) != 0 || len(outcomes(inc)) == 0 || !strings.Contains(outcomes(inc)[0], "no other host and harness can take") {
		t.Errorf("incident %+v", inc)
	}
}
