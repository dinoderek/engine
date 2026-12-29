package control

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// finalPR is the plan's final PR in the delivering fixture's repository.
var finalPR = fmt.Sprintf("https://github.com/owner/demo/pull/%d", 9)

// another is a second planned, running plan in plan delivery on d's
// repository, its branch at sha('a'), with its own tasks one, two and acc.
func (d *delivering) another(t *testing.T) *delivering {
	t.Helper()
	o := &delivering{s: d.s, repo: d.repo}
	o.plan = newPlan(t, o.s, o.repo.ID, "")
	o.one = taskAfter(t, o.s, o.repo.ID, o.plan.ID)
	o.two = taskAfter(t, o.s, o.repo.ID, o.plan.ID)
	o.acc = taskAfter(t, o.s, o.repo.ID, o.plan.ID, o.one.ID, o.two.ID)
	o.plan = approve(t, o.s, o.plan)
	o.plan = *call(t, o.s, op, Request{Op: "state", ID: o.plan.ID, Version: o.plan.Version, State: "planned"}).Item
	o.plan = *call(t, o.s, op, Request{Op: "run", ID: o.plan.ID}).Item
	if err := o.s.RecordBranch(o.plan.ID, sha('a'), sha('a')); err != nil {
		t.Fatal(err)
	}
	return o
}

// accepting integrates tasks one (a to b) and two (b to c), then starts
// the acceptance task, whose plan's tip is then sha('c'). It returns the
// acceptance task's execution.
func (d *delivering) accepting(t *testing.T) Actor {
	t.Helper()
	for i, task := range []Item{d.one, d.two} {
		a := d.review(t, task)
		ev := evidence(byte('a'+i), byte('b'+i))
		req := call(t, d.s, a, integrate(task.ID, ev)).Updates[0]
		if err := d.s.RecordIntegrated(task.ID, req.ID, ev.Base, "pushed"); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := dispatch(t, d.s, d.acc)
	return a
}

func finalTurn(id string) Request { return Request{Op: "final-turn", ID: id} }

// holder is the task holding d's repository's turn, or empty.
func (d *delivering) holder(t *testing.T) string {
	t.Helper()
	if h := Final(d.item(t, d.repo.ID)).Holder; h != nil {
		return h.Task
	}
	return ""
}

// fullGate is a passing full gate and APPROVED review of head on the
// expected base sha('9').
func fullGate(head byte) Evidence {
	ev := evidence('9', head)
	ev.Scope, ev.Text = ScopeFull, "full gate green"
	ev.Runs = []GateRun{{Command: "make test", Result: RunPassed}}
	return ev
}

func finalRequest(id string, head byte, ev Evidence) Request {
	return Request{Op: "merge-request", ID: id, Evidence: &ev,
		Merge: &MergeRequest{PR: finalPR, Head: sha(head), Method: "squash", Verdict: "APPROVED"}}
}

// inReview moves task, run by a, to in-review with the final PR.
func (d *delivering) inReview(t *testing.T, a Actor, id string) {
	t.Helper()
	task := d.item(t, id)
	call(t, d.s, a, Request{Op: "state", ID: id, Version: task.Version, State: "in-review", Item: Item{PR: finalPR}})
}

// requested has d's acceptance task hold the turn and request delivery at
// the tip sha('c'). It returns its execution and the request.
func (d *delivering) requested(t *testing.T) (Actor, Update) {
	t.Helper()
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	return a, call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c'))).Updates[0]
}

func kinds(t *testing.T, s Service, id, kind string) []Update {
	t.Helper()
	var out []Update
	for _, u := range call(t, s, op, Request{Op: "updates", ID: id}).Updates {
		if u.Kind == kind {
			out = append(out, u)
		}
	}
	return out
}

func TestTheTurnGoesToOneAcceptanceTaskAtATime(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	a, b := d.accepting(t), o.accepting(t)
	reject(t, d.s, b, finalTurn(d.acc.ID), 403)
	reject(t, d.s, op, finalTurn(d.acc.ID), 403)
	out := call(t, d.s, a, finalTurn(d.acc.ID))
	if d.holder(t) != d.acc.ID || len(out.Updates) != 2 || out.Updates[1].Kind != KindFinalTurn || !strings.Contains(out.Updates[1].Body, "2026-11-07T11:00:00Z") {
		t.Fatalf("the first request: holder %q, updates %+v", d.holder(t), out.Updates)
	}
	if again := call(t, d.s, a, finalTurn(d.acc.ID)); len(again.Updates) != 0 {
		t.Fatalf("a repeat wrote %+v", again.Updates)
	}
	wait := call(t, d.s, b, finalTurn(o.acc.ID))
	if f := Final(d.item(t, d.repo.ID)); d.holder(t) != d.acc.ID || len(f.Waiting) != 1 || f.Waiting[0].Task != o.acc.ID ||
		!strings.Contains(wait.Updates[0].Body, d.acc.ID+" holds it") {
		t.Fatalf("the second plan's request: %+v, %+v", f, wait.Updates)
	}
	call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "done looking"})
	if d.holder(t) != "" || d.passOn(t, true) != o.acc.ID || len(kinds(t, d.s, o.acc.ID, KindFinalTurn)) != 1 || len(kinds(t, d.s, d.acc.ID, KindFinalReleased)) != 1 {
		t.Fatalf("the release did not pass the turn on: holder %q", d.holder(t))
	}
}

func TestOnlyAReadyAcceptanceTaskGetsTheTurn(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	one := d.review(t, d.one)
	reject(t, d.s, one, finalTurn(d.one.ID), 409) // not the acceptance task
	ev := evidence('a', 'b')
	req := call(t, d.s, one, integrate(d.one.ID, ev)).Updates[0]
	if err := d.s.RecordIntegrated(d.one.ID, req.ID, ev.Base, "pushed"); err != nil {
		t.Fatal(err)
	}
	// The acceptance task cannot start before two is integrated: put it
	// to work by hand.
	two := d.review(t, d.two)
	editItem(t, d.s.Store, d.acc.ID, func(i *Item) { i.Depends = nil })
	a, _ := dispatch(t, d.s, d.acc)
	editItem(t, d.s.Store, d.acc.ID, func(i *Item) { i.Depends = []string{d.one.ID, d.two.ID} })
	reject(t, d.s, a, finalTurn(d.acc.ID), 409) // two is unfinished
	req = call(t, d.s, two, integrate(d.two.ID, evidence('b', 'c'))).Updates[0]
	if err := d.s.RecordIntegrated(d.two.ID, req.ID, sha('b'), "pushed"); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, a, Request{Op: "ask", ID: d.acc.ID, Body: "which way?"})
	reject(t, d.s, a, finalTurn(d.acc.ID), 409) // a hard stop
}

func TestTheTurnIsReleasedOnEveryWayItsHolderStops(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(t *testing.T, d *delivering, a Actor){
		"stop": func(t *testing.T, d *delivering, _ Actor) { call(t, d.s, op, Request{Op: "task-stop", ID: d.acc.ID}) },
		"move": func(t *testing.T, d *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "task-move", ID: d.acc.ID, Move: &MoveRequest{Host: "spare"}})
		},
		"its session's own move": func(t *testing.T, d *delivering, a Actor) {
			at := mustSnapshot(t, d.s).Attempts[a.Attempt]
			d.s.Hosts = func() HostStatus {
				return HostStatus{At: d.s.now(), Hosts: []HostRow{{Name: at.Host}, {Name: "spare", Harnesses: []string{at.Harness}}}}
			}
			editAttempt(t, d.s.Store, at.ID, func(at *Attempt) { at.State, at.Branch = "running", "engine/x" })
			call(t, d.s, a, moveSelf(d.acc.ID, "spare"))
		},
		"recovery move": func(t *testing.T, d *delivering, a Actor) {
			at := mustSnapshot(t, d.s).Attempts[a.Attempt]
			call(t, d.s, coordinator, Request{Op: "recovery-move", ID: d.acc.ID, Key: "m", Transition: &Transition{Attempt: at.ID, Run: at.RunID}})
		},
		"hard stop": func(t *testing.T, d *delivering, a Actor) {
			call(t, d.s, a, Request{Op: "ask", ID: d.acc.ID, Body: "help"})
		},
		"failure": func(t *testing.T, d *delivering, a Actor) {
			call(t, d.s, a, Request{Op: "state", ID: d.acc.ID, Version: d.item(t, d.acc.ID).Version, State: "failed"})
		},
		"attempt end": func(t *testing.T, d *delivering, a Actor) {
			if err := d.s.SetAttempt(a.Attempt, "ended", ""); err != nil {
				t.Fatal(err)
			}
			sweep(t, d.s)
		},
		"plan stop": func(t *testing.T, d *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "stop", ID: d.plan.ID})
			sweep(t, d.s)
		},
		"deadline": func(t *testing.T, d *delivering, _ Actor) {
			sweep(t, d.s)
			if d.holder(t) == "" {
				t.Fatal("released before its deadline")
			}
			at := d.s.now().Add(FinalTurnWait)
			d.s.Now = func() time.Time { return at }
			sweep(t, d.s)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDelivering(t)
			d.s.Hosts = readFleet
			a := d.accepting(t)
			if err := d.s.SetAttempt(a.Attempt, "running", "w"); err != nil {
				t.Fatal(err)
			}
			call(t, d.s, a, finalTurn(d.acc.ID))
			remote := d.another(t)
			b := acceptingOn(t, remote, "spare")
			call(t, d.s, b, finalTurn(remote.acc.ID))
			call(t, d.s, b, Request{Op: "final-extend", ID: remote.acc.ID, Body: "slow gate"})
			stop(t, d, a)
			if f := Final(d.item(t, d.repo.ID)); f.Holder == nil || f.Holder.Task != remote.acc.ID || len(f.Others) != 0 {
				t.Fatalf("%s affected the wrong turn: %+v", name, f)
			}
			if got := kinds(t, d.s, d.acc.ID, KindFinalReleased); len(got) != 1 {
				t.Fatalf("%s's releases: %+v", name, got)
			}
			sweep(t, d.s)
			if got := kinds(t, d.s, d.acc.ID, KindFinalReleased); len(got) != 1 {
				t.Fatalf("a sweep after %s released again: %+v", name, got)
			}
		})
	}
}

func sweep(t *testing.T, s Service) {
	t.Helper()
	if err := s.SweepFinalTurns(nil); err != nil {
		t.Fatal(err)
	}
}

func TestAStoppedWaiterIsSkipped(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	a, b := d.accepting(t), o.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	call(t, d.s, b, finalTurn(o.acc.ID))
	if err := d.s.SetAttempt(b.Attempt, "ended", ""); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "red gate"})
	if f := d.item(t, d.repo.ID).Final; f != nil {
		t.Fatalf("an ended waiter was granted: %+v", f)
	}
	if got := kinds(t, d.s, o.acc.ID, KindFinalReleased); len(got) != 1 || !strings.Contains(got[0].Body, "Not granted") {
		t.Fatalf("the ended waiter was not told: %+v", got)
	}
}

func TestTheTurnExtendsTwice(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	extend := Request{Op: "final-extend", ID: d.acc.ID, Body: "the full gate is slow"}
	reject(t, d.s, a, extend, 409) // no turn yet
	call(t, d.s, a, finalTurn(d.acc.ID))
	reject(t, d.s, a, Request{Op: "final-extend", ID: d.acc.ID}, 400)
	for i := 1; i <= MaxTurnExtensions; i++ {
		call(t, d.s, a, extend)
	}
	h := Final(d.item(t, d.repo.ID)).Holder
	if want := d.s.now().Add(FinalTurnWait + MaxTurnExtensions*TurnWait); !h.Deadline.Equal(want) || h.Extensions != MaxTurnExtensions {
		t.Fatalf("extended turn %+v, want deadline %s", h, want)
	}
	reject(t, d.s, a, extend, 409)
	at := h.Deadline
	d.s.Now = func() time.Time { return at }
	editItem(t, d.s.Store, d.repo.ID, func(r *Item) { r.Final.Holder.Extensions = 0 })
	reject(t, d.s, a, extend, 409) // expired
}

// inTx runs fn in a read transaction of s.
func inTx(t *testing.T, s Service, fn func(*Tx)) {
	t.Helper()
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestATurnBlocksNoOtherWorkerFields(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	reject(t, d.s, a, Request{Op: "edit", ID: d.acc.ID, Version: 1, Item: Item{Title: "x", Final: &Finalisation{}}}, 403)
	reject(t, d.s, op, Request{Op: "edit", ID: d.plan.ID, Version: d.plan.Version, Item: Item{Title: "x", Delivered: &PlanDelivery{}}}, 400)
	reject(t, d.s, a, Request{Op: "say", ID: d.acc.ID, Body: "x", Evidence: &Evidence{}}, 400)
}

func TestANewExecutionTakesOverItsTasksTurn(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	if err := d.s.SetAttempt(a.Attempt, "ended", ""); err != nil {
		t.Fatal(err)
	}
	b, _ := dispatch(t, d.s, d.acc)
	call(t, d.s, b, finalTurn(d.acc.ID))
	h := Final(d.item(t, d.repo.ID)).Holder
	released := kinds(t, d.s, d.acc.ID, KindFinalReleased)
	if h == nil || h.Attempt != b.Attempt || len(released) != 1 || !strings.Contains(released[0].Body, a.Attempt+" ended") {
		t.Fatalf("holder %+v, releases %+v", h, released)
	}
}

func TestAWaiterThatLeavesIsToldAndNeverGranted(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(t *testing.T, o *delivering, b Actor){
		"hard stop": func(t *testing.T, o *delivering, b Actor) {
			call(t, o.s, b, Request{Op: "ask", ID: o.acc.ID, Body: "help"})
		},
		"stop": func(t *testing.T, o *delivering, _ Actor) { call(t, o.s, op, Request{Op: "task-stop", ID: o.acc.ID}) },
		"own release": func(t *testing.T, o *delivering, b Actor) {
			call(t, o.s, b, Request{Op: "final-release", ID: o.acc.ID, Body: "not ready after all"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDelivering(t)
			o := d.another(t)
			a, b := d.accepting(t), o.accepting(t)
			if err := d.s.SetAttempt(b.Attempt, "running", "w"); err != nil {
				t.Fatal(err)
			}
			call(t, d.s, a, finalTurn(d.acc.ID))
			call(t, d.s, b, finalTurn(o.acc.ID))
			leave(t, o, b)
			if f := Final(d.item(t, d.repo.ID)); len(f.Waiting) != 0 {
				t.Fatalf("%s left the waiter queued: %+v", name, f.Waiting)
			}
			call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "red gate"})
			released := kinds(t, d.s, o.acc.ID, KindFinalReleased)
			if d.holder(t) != "" || len(released) != 1 || !strings.Contains(released[0].Body, "Left the wait") {
				t.Fatalf("holder %q, the waiter's releases %+v", d.holder(t), released)
			}
		})
	}
}

func TestAPlanQuestionStoppedPlanOrMissingBranchRefusesTheTurn(t *testing.T) {
	t.Parallel()
	for name, block := range map[string]func(t *testing.T, d *delivering){
		"plan question": func(t *testing.T, d *delivering) {
			call(t, d.s, op, Request{Op: "ask", ID: d.plan.ID, Body: "which way?"})
		},
		"plan stopped": func(t *testing.T, d *delivering) { call(t, d.s, op, Request{Op: "stop", ID: d.plan.ID}) },
		"missing branch": func(t *testing.T, d *delivering) {
			if err := d.s.RecordBranchMissing(d.plan.ID, "gone"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDelivering(t)
			a := d.accepting(t)
			block(t, d)
			reject(t, d.s, a, finalTurn(d.acc.ID), 409)
		})
	}
}

// A sweep keeps a turn past its deadline while keep says recovery handles
// it, and releases it once keep stops saying so; keep never holds a turn
// whose execution ended.
func TestASweepKeepsAnOverdueTurnOnlyAsLongAsKeepSays(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.s.Hosts = readFleet
	a := d.accepting(t)
	if err := d.s.SetAttempt(a.Attempt, "running", "w"); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, a, finalTurn(d.acc.ID))
	at := d.s.now().Add(FinalTurnWait)
	d.s.Now = func() time.Time { return at }
	kept := 0
	keep := func(tx *Tx, h FinalTurn) bool {
		kept++
		return h.Task == d.acc.ID && tx != nil
	}
	if err := d.s.SweepFinalTurns(keep); err != nil {
		t.Fatal(err)
	}
	if d.holder(t) == "" || kept != 1 {
		t.Fatalf("the overdue turn was released while kept (%d asks)", kept)
	}
	if err := d.s.SetAttempt(a.Attempt, "ended", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.s.SweepFinalTurns(keep); err != nil {
		t.Fatal(err)
	}
	if d.holder(t) != "" || kept != 1 {
		t.Fatalf("an ended execution's turn was kept (%d asks)", kept)
	}
}
