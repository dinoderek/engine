package controlrun

import (
	"errors"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// requestedFinal is a delivery whose acceptance task holds the turn and has
// requested delivery; it returns the acceptance task's execution.
func requestedFinal(t *testing.T) (*delivery, control.Actor) {
	t.Helper()
	d := newDelivery(t, false)
	d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	return d, w
}

// A plan whose frozen gate contract names no check cannot be delivered:
// the request is refused without a host call, telling the operator.
func TestAFinalRequestWithoutRequiredChecksIsRefused(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	mutate(t, d.c.Service.Store, func(tx *control.Tx) error {
		p, _ := tx.Item(d.plan.ID)
		p.Gates.Checks = nil
		tx.PutItem(p)
		return nil
	})
	pass(t, d.c)
	d.wantUndelivered("no checks")
	if notices := operatorNotices(t, d.c, d.acc.ID); len(d.g.mergeRequests) != 0 || d.holder() != "" || len(notices) != 1 || !strings.Contains(notices[0].Body, "names no PR check") {
		t.Fatalf("calls %d, turn %q, notices %+v", len(d.g.mergeRequests), d.holder(), notices)
	}
}

// A host that reports the final PR merged without verifying its landed
// commit, as one whose engine predates it, delivers nothing: the outcome is
// unknown until a host reads it back.
func TestAMergeWithoutALandedCommitIsUnknown(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	d.g.mergeReply = &hostops.Merged{Outcome: hostops.MergeDone, Code: hostops.CodeMerged, Reason: "merged at the tip"}
	pass(t, d.c)
	d.wantUndelivered("no landed commit")
	if e, _ := entry(t, d.c, d.acc.ID); e.Failures != 1 || d.holder() != d.acc.ID {
		t.Fatalf("the entry %+v, turn %q", e, d.holder())
	}
	d.g.mergeReply = nil
	later(d.c, reconcile.CheckEvery)
	pass(t, d.c)
	if d.item(d.plan.ID).State != "done" {
		t.Fatal("not delivered once a host verified the merge")
	}
}

// A final merge that lands while its request changes, as when rework races
// it, is still recorded as the delivery it is, and the operator told.
func TestAFinalMergeRacingReworkIsStillDelivered(t *testing.T) {
	t.Parallel()
	d, w := requestedFinal(t)
	d.g.duringMerge = func() {
		d.g.duringMerge = nil
		d.execute(w, control.Request{Op: "state", ID: d.acc.ID, Version: d.item(d.acc.ID).Version, State: "running"})
	}
	pass(t, d.c)
	notices := operatorNotices(t, d.c, d.acc.ID)
	if plan := d.item(d.plan.ID); plan.State != "done" || len(notices) != 1 || !strings.Contains(notices[0].Body, "no longer stood") {
		t.Fatalf("plan %s, notices %+v", plan.State, notices)
	}
}

// A final merge that lands after the operator stopped its task, then dropped
// the plan or deleted the task, still delivers: neither stays dropped or
// deleted, and the delivery's cleanup runs.
func TestAFinalMergeRacingADropIsStillDelivered(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"drop", "delete"} {
		d, _ := requestedFinal(t)
		target := map[string]string{"drop": d.plan.ID, "delete": d.acc.ID}[operation]
		d.g.duringMerge = func() {
			d.g.duringMerge = nil
			execute(t, d.c.Service, control.Request{Op: "task-stop", ID: d.acc.ID})
			execute(t, d.c.Service, control.Request{Op: operation, ID: target})
			if got := itemNow(t, d.c, target); got.State != control.StateCancelled {
				t.Errorf("%s: %s is %s during the merge", operation, target, got.State)
			}
		}
		for range 4 {
			pass(t, d.c)
		}
		acc, plan := d.item(d.acc.ID), d.item(d.plan.ID)
		if acc.State != "done" || acc.Dropped != nil || acc.Deleted != nil || plan.State != "done" || plan.Dropped != nil {
			t.Errorf("%s: the final task %+v, the plan %+v", operation, acc, plan)
		}
		if plan.Delivered == nil || !plan.Delivered.BranchSettled() {
			t.Errorf("%s: the cleanup did not run: %+v", operation, plan.Delivered)
		}
	}
}

// What a release leaves is told to the operator; a task whose host left
// hosts.toml is told and not retried; a failed release is told once and
// retried, an unreachable host only retried.
func TestTheCleanupTellsWhatItLeaves(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	mutate(t, d.c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(d.three.ID)
		at, _ := tx.Attempt(item.Attempt)
		at.Host = "gone"
		tx.PutAttempt(at)
		return nil
	})
	d.h.releaseErr = errors.New("tmux: server exited")
	pass(t, d.c)
	pass(t, d.c)
	if dl := d.item(d.plan.ID).Delivered; dl == nil || len(dl.ReleasedTasks) != 1 || dl.ReleasedTasks[0] != d.three.ID {
		t.Fatalf("released %+v after failing releases", dl)
	}
	if n := operatorNotices(t, d.c, d.one.ID); len(n) != 1 || !strings.Contains(n[0].Body, "tried again each pass") {
		t.Fatalf("one's notices %+v", n)
	}
	if n := operatorNotices(t, d.c, d.three.ID); len(n) != 1 || !strings.Contains(n[0].Body, `"gone" is not in hosts.toml`) {
		t.Fatalf("three's notices %+v", n)
	}
	d.h.releaseErr = &remote.UnreachableError{Host: "devbox", Address: "devbox", Detail: "no route to host"}
	pass(t, d.c)
	d.h.releaseErr, d.h.note = nil, "kept branch engine/p1-t2: 1 unmerged commit"
	pass(t, d.c)
	if !d.item(d.plan.ID).Delivered.TaskReleased(d.one.ID) || len(operatorNotices(t, d.c, d.one.ID)) != 2 {
		t.Fatalf("one released %v, notices %+v", d.item(d.plan.ID).Delivered, operatorNotices(t, d.c, d.one.ID))
	}
	if n := operatorNotices(t, d.c, d.one.ID); !strings.Contains(n[1].Body, "unmerged commit") {
		t.Fatalf("the leftover notice %+v", n[1])
	}
}

// A branch moved past the delivered tip is kept and the operator told; a
// host that refuses the deletion is told once and asked again.
func TestTheIntegrationBranchIsDeletedOnlyFromItsDeliveredTip(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	in := d.integration()
	d.g.deleteErr = &remote.OutdatedError{Host: "devbox", Op: "plan-branch", Feature: "branch deletion"}
	pass(t, d.c)
	pass(t, d.c)
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, "engine setup --host devbox") || d.o.tip(in.Branch) != in.Tip {
		t.Fatalf("notices %+v, branch at %q", n, d.o.tip(in.Branch))
	}
	wantStuck(t, d.c, "while its deletion is refused", d.plan.ID+"/blocked")
	d.g.deleteErr = errors.New("connection reset")
	pass(t, d.c)
	wantStuck(t, d.c, "after a call with no answer", d.plan.ID+"/blocked")
	other := d.o.change(in.Tip, "late.txt", "late\n", "late")
	d.g.deleteErr, d.g.deleting = nil, func() { d.o.set(in.Branch, other) }
	pass(t, d.c)
	dl := d.item(d.plan.ID).Delivered
	if n := operatorNotices(t, d.c, d.plan.ID); dl.BranchKept != other || dl.BranchDeleted || d.o.tip(in.Branch) != other || len(n) != 2 || !strings.Contains(n[1].Body, "kept on origin") {
		t.Fatalf("delivery %+v, branch at %q, notices %+v", dl, d.o.tip(in.Branch), n)
	}
	sessionWindow(d.h, d.acc).State = session.StateWaiting
	reportCleaned(t, d.c, d.worker(d.acc), d.acc.ID, "")
	pass(t, d.c)
	pass(t, d.c)
	if d.item(d.plan.ID).Coordinating {
		t.Fatal("a cleaned-up plan is still coordinated")
	}
}

// A final request the coordinator cannot bind, its plan holding no
// integration record, is never merged as a task's PR would be.
func TestAnUnboundFinalRequestNeverMerges(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	mutate(t, d.c.Service.Store, func(tx *control.Tx) error {
		p, _ := tx.Item(d.plan.ID)
		p.Integration = nil
		tx.PutItem(p)
		return nil
	})
	pass(t, d.c)
	if len(d.g.mergeRequests) != 0 || d.item(d.acc.ID).State == "done" {
		t.Fatalf("merge calls %+v, acceptance %s", d.g.mergeRequests, d.item(d.acc.ID).State)
	}
}
