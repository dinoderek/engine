package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// A resume the host refuses opened no window, so it is no short one: the
// conversation waits for the host to be put right.
func TestRefusedResumesDoNotLoseTheConversation(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	attempt := k.open()
	refuse := func(times int) {
		k.dev.set(func() { k.dev.refuse = &hostops.RefusedError{Reason: "no model"} })
		for range times {
			k.now = k.now.Add(30 * time.Second)
			k.pass()
		}
		k.dev.set(func() { k.dev.refuse = nil })
	}
	k.kill(k.dev, time.Minute)
	refuse(4)
	k.pass()
	if v := k.shown(); v.Attempt != attempt || len(k.dev.opened) != 2 || !k.dev.opened[1].Resume || v.Short != 0 {
		t.Fatalf("after refusals: %+v", v)
	}
	// One short resume, and more refusals, is still one.
	k.kill(k.dev, time.Minute)
	refuse(4)
	k.pass()
	if v := k.shown(); v.Attempt != attempt || len(k.dev.opened) != 3 || v.Short != 1 {
		t.Fatalf("after one short resume and refusals: %+v", v)
	}
	k.kill(k.dev, time.Minute)
	k.pass()
	if k.shown().Attempt == attempt {
		t.Error("a second short resume kept the conversation")
	}
	k.wantTold("refused, then lost", "refused to open", "refused to open", "lost its conversation")
}

// What the operator asks for between a pass's read and its write wins.
func TestAReservationFollowsAnAttachMadeMeanwhile(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.do(control.Request{Op: control.OpSessionOpen})
	work, err := k.work()
	if err != nil {
		t.Fatal(err)
	}
	k.do(control.Request{Op: control.OpSessionAttach, Session: &control.SessionSource{Conversation: "theirs", Dir: "/work", Host: "mac", Harness: "claude"}})
	k.reserve(k.c.Config, k.c.Host, work[0])
	if v := k.shown(); v.Attempt != "" {
		t.Errorf("a stale reservation was made: %+v", v)
	}
	k.pass()
	if v := k.shown(); v.Host != "mac" || len(k.dev.opened) != 0 || len(k.mac.opened) != 1 {
		t.Errorf("the copy: %+v, opened %+v", v, k.dev.opened)
	}
}

func TestACloseWhileAnotherWindowClosesIsNotForgotten(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.open()
	k.do(control.Request{Op: control.OpSessionClose})
	k.do(control.Request{Op: control.OpSessionOpen})
	work, err := k.work()
	if err != nil {
		t.Fatal(err)
	}
	k.reserve(k.c.Config, k.c.Host, work[0])
	if work, err = k.work(); err != nil {
		t.Fatal(err)
	}
	k.do(control.Request{Op: control.OpSessionClose}) // while the host closes the window before
	if err := k.closeLeft(k.dev, "devbox", work[0]); err != nil {
		t.Fatal(err)
	}
	if v := k.shown(); len(v.Left) != 1 {
		t.Errorf("left: %+v", v.Left)
	}
	k.pass()
	if last := k.dev.closed[len(k.dev.closed)-1]; !last.RemoveWorktree || len(k.shown().Left) != 0 {
		t.Errorf("closed %+v, %+v", k.dev.closed, k.shown())
	}
}

func TestACopyWhoseDirectoryWentBeforeItOpenedStartsFromTheBrief(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.mac.refuse = &hostops.RefusedError{Reason: "the conversation's directory /work is gone", Cause: hostops.CauseDirGone}
	k.do(control.Request{Op: control.OpSessionAttach, Session: &control.SessionSource{Conversation: "theirs", Dir: "/work", Host: "mac", Harness: "claude"}})
	k.pass()
	if v := k.shown(); v.Host != "devbox" || v.Source != nil || len(k.dev.opened) != 1 || !strings.Contains(k.dev.opened[0].Kickoff, "lost") {
		t.Errorf("from the brief: %+v, opened %+v", v, k.dev.opened)
	}
	k.wantTold("once", "lost its conversation")

	// Only a copy has a directory to lose: from any other it is a refusal.
	k = newKeptLoop(t)
	k.dev.refuse = &hostops.RefusedError{Reason: "the conversation's directory /work is gone", Cause: hostops.CauseDirGone}
	k.do(control.Request{Op: control.OpSessionOpen})
	k.pass()
	attempt := k.shown().Attempt
	k.pass()
	if v := k.shown(); v.Attempt != attempt || v.Waiting == "" {
		t.Errorf("no copy: %+v", v)
	}
	k.wantTold("a refusal", "refused to open")
}

// A session has no run for a reconcile to check: ending it so would leave its
// window open.
func TestAReconcileCannotEndASession(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.dev.lose = true
	k.do(control.Request{Op: control.OpSessionOpen})
	k.pass()
	attempt := k.shown().Attempt
	k.c.Service.Reconcile = k.c.ConfirmEnded
	_, err := k.c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "attempt-reconcile", ID: attempt, Body: "looked", Key: control.Secret()})
	if err == nil || !strings.Contains(err.Error(), "engine initiative session close") || k.shown().Attempt != attempt {
		t.Errorf("reconciled: %v, %+v", err, k.shown())
	}
}

// Whatever closes an initiative, the next pass closes its session.
func TestAPassClosesTheSessionOfAClosedInitiative(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.open()
	if err := k.c.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		item, _ := tx.Item(k.in.ID)
		item.State = "closed"
		tx.PutItem(item)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	k.pass()
	k.pass()
	if v := k.shown(); v.Open || len(k.dev.closed) != 1 || !k.dev.closed[0].RemoveWorktree || len(v.Left) != 0 {
		t.Errorf("closed: %+v, %+v", v, k.dev.closed)
	}
}
