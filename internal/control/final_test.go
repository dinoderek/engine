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

// addDelivering is a second planned, running plan in plan delivery on d's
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
	if d.holder(t) != o.acc.ID || len(kinds(t, d.s, o.acc.ID, KindFinalTurn)) != 1 || len(kinds(t, d.s, d.acc.ID, KindFinalReleased)) != 1 {
		t.Fatalf("the release did not pass the turn on: holder %q", d.holder(t))
	}
}

func TestOnlyAReadyAcceptanceTaskGetsTheTurn(t *testing.T) {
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
	for name, stop := range map[string]func(t *testing.T, d *delivering, a Actor){
		"stop": func(t *testing.T, d *delivering, _ Actor) { call(t, d.s, op, Request{Op: "task-stop", ID: d.acc.ID}) },
		"move": func(t *testing.T, d *delivering, _ Actor) {
			call(t, d.s, op, Request{Op: "task-move", ID: d.acc.ID, Move: &MoveRequest{Host: "spare"}})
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
			stop(t, d, a)
			if d.holder(t) != "" {
				t.Fatalf("%s kept the turn", name)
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
	if err := s.SweepFinalTurns(); err != nil {
		t.Fatal(err)
	}
}

func TestAStoppedWaiterIsSkipped(t *testing.T) {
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

func TestTheFinalRequestBindsTheTipTheTurnAndTheFullGate(t *testing.T) {
	d := newDelivering(t)
	a := d.accepting(t)
	d.inReview(t, a, d.acc.ID)
	ok := finalRequest(d.acc.ID, 'c', fullGate('c'))
	reject(t, d.s, a, ok, 409) // no turn
	call(t, d.s, a, finalTurn(d.acc.ID))
	focused := fullGate('c')
	focused.Scope = ScopeFocused
	outdated := fullGate('b')
	failed := fullGate('c')
	failed.Runs = append(failed.Runs, GateRun{Command: "make lint", Result: RunFailed})
	for name, c := range map[string]struct {
		r      Request
		status int
	}{
		"focused scope":   {finalRequest(d.acc.ID, 'c', focused), 409},
		"head not tip":    {finalRequest(d.acc.ID, 'b', fullGate('b')), 409},
		"outdated review": {finalRequest(d.acc.ID, 'c', outdated), 409},
		"failed gate":     {finalRequest(d.acc.ID, 'c', failed), 409},
		"no evidence":     {Request{Op: "merge-request", ID: d.acc.ID, Merge: ok.Merge}, 400},
	} {
		t.Run(name, func(t *testing.T) { reject(t, d.s, a, c.r, c.status) })
	}
	editItem(t, d.s.Store, d.one.ID, func(i *Item) { i.Integrated.Commit = sha('e') })
	reject(t, d.s, a, ok, 409) // missing ancestry
	editItem(t, d.s.Store, d.one.ID, func(i *Item) { i.Integrated.Commit = sha('b') })
	u := call(t, d.s, a, ok).Updates[0]
	if u.Evidence == nil || u.Evidence.Base != sha('9') || u.Evidence.Scope != ScopeFull || Final(d.item(t, d.repo.ID)).Holder.Request != u.ID {
		t.Fatalf("the final request %+v", u)
	}
	if again := call(t, d.s, a, ok).Updates[0]; again.ID != u.ID {
		t.Fatalf("a repeat recorded %d, not %d", again.ID, u.ID)
	}
	// Rework withdraws the request and keeps the turn.
	call(t, d.s, a, Request{Op: "state", ID: d.acc.ID, Version: d.item(t, d.acc.ID).Version, State: "running"})
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || h.Request != 0 {
		t.Fatalf("rework left the turn %+v", h)
	}
}

func TestOnlyTheAcceptanceTaskRequestsAPlansMerge(t *testing.T) {
	d := newDelivering(t)
	a := d.review(t, d.one)
	call(t, d.s, a, Request{Op: "state", ID: d.one.ID, Version: d.item(t, d.one.ID).Version, State: "running"})
	d.inReview(t, a, d.one.ID)
	reject(t, d.s, a, finalRequest(d.one.ID, 'b', fullGate('b')), 409)
	plain := Request{Op: "merge-request", ID: d.one.ID, Merge: &MergeRequest{PR: finalPR, Head: sha('b'), Method: "squash", Verdict: "APPROVED"}}
	reject(t, d.s, a, plain, 409)
}

func TestAnUnfinishedTaskRefusesTheFinalRequest(t *testing.T) {
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	editItem(t, d.s.Store, d.two.ID, func(i *Item) { i.State = "in-review" })
	reject(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')), 409)
}

func TestAnIntegrationOfTheAcceptanceTaskVoidsItsRequest(t *testing.T) {
	d := newDelivering(t)
	a, _ := d.requested(t)
	sync := fullGate('d')
	sync.Base, sync.Form = sha('c'), FormSync
	req := call(t, d.s, a, integrate(d.acc.ID, sync)).Updates[0]
	if err := d.s.RecordIntegrated(d.acc.ID, req.ID, sha('c'), "pushed"); err != nil {
		t.Fatal(err)
	}
	acc := d.item(t, d.acc.ID)
	if acc.State != "in-review" || acc.Integrated != nil || d.item(t, d.plan.ID).Integration.Tip != sha('d') {
		t.Fatalf("the acceptance task after its sync: %+v", acc)
	}
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || h.Request != 0 || !strings.Contains(lastUpdate(t, d.s, d.acc.ID).Body, "request delivery again") {
		t.Fatalf("the old tip's request still stands: %+v", h)
	}
	if err := d.s.RecordIntegrated(d.acc.ID, req.ID, sha('c'), "pushed"); err != nil {
		t.Fatalf("a repeated record: %v", err)
	}
	call(t, d.s, a, finalRequest(d.acc.ID, 'd', fullGate('d')))
}

func TestDeliveryIsRecordedOnceAndDeliversThePlan(t *testing.T) {
	d := newDelivering(t)
	o := d.another(t)
	_, req := d.requested(t)
	b := o.accepting(t)
	call(t, d.s, b, finalTurn(o.acc.ID))
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7')); err != nil {
		t.Fatal(err)
	}
	plan := d.item(t, d.plan.ID)
	dl := plan.Delivered
	if plan.State != "done" || dl == nil || dl.Commit != sha('7') || dl.Method != "squash" || dl.Base != sha('9') ||
		dl.Rollback != "git revert "+sha('7') || dl.PR != finalPR || dl.FullGates != 1 {
		t.Fatalf("the delivered plan %+v, %+v", plan, dl)
	}
	if acc := d.item(t, d.acc.ID); acc.State != "done" || acc.PR != finalPR || mergedHeadOf(t, d.s, d.acc.ID) != sha('c') {
		t.Fatalf("the acceptance task %+v", acc)
	}
	inTx(t, d.s, func(tx *Tx) {
		if !Satisfied(tx, o.plan.ID, d.item(t, d.one.ID)) {
			t.Fatal("an integrated task of the delivered plan still blocks another plan")
		}
	})
	if d.holder(t) != o.acc.ID || len(kinds(t, d.s, d.acc.ID, KindFinalReleased)) != 1 || len(kinds(t, d.s, d.plan.ID, KindDelivered)) != 1 {
		t.Fatalf("delivery did not pass the turn on: holder %q", d.holder(t))
	}
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7')); err != nil {
		t.Fatalf("a repeated record: %v", err)
	}
	if got := kinds(t, d.s, d.plan.ID, KindDelivered); len(got) != 1 {
		t.Fatalf("delivered twice: %+v", got)
	}
	wantStatus(t, d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('8')), 409)
	wantStatus(t, d.s.RecordDelivered(d.acc.ID, req.ID-1, sha('c'), sha('7')), 404)
	wantStatus(t, d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), "abc"), 400)
}

// inTx runs fn in a read transaction of s.
func inTx(t *testing.T, s Service, fn func(*Tx)) {
	t.Helper()
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func mergedHeadOf(t *testing.T, s Service, id string) (head string) {
	t.Helper()
	inTx(t, s, func(tx *Tx) { head = MergedHead(tx, id) })
	return head
}

func TestAMergeAtAnotherHeadIsNeverDelivered(t *testing.T) {
	d := newDelivering(t)
	_, req := d.requested(t)
	for range 2 {
		if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('e'), sha('7')); err != nil {
			t.Fatal(err)
		}
	}
	if plan := d.item(t, d.plan.ID); plan.State == "done" || plan.Delivered != nil || d.holder(t) != "" {
		t.Fatalf("a merge at another head delivered %+v", plan)
	}
	refused := kinds(t, d.s, d.acc.ID, MergeRefused)
	notices := 0
	for _, u := range call(t, d.s, op, Request{Op: "updates", ID: d.acc.ID}).Updates {
		if u.Recipient == "operator" {
			notices++
		}
	}
	if len(refused) != 1 || notices != 1 || !strings.Contains(refused[0].Body, "merged at "+sha('e')) {
		t.Fatalf("the operator was not told once: %+v, %d notices", refused, notices)
	}
}

func TestAFailedFinalGateKeepsItsEvidenceAndAllowsAFreshRequest(t *testing.T) {
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	red := fullGate('c')
	red.Runs[0].Result = RunFailed
	out := call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "make test failed", Evidence: &red})
	if u := out.Updates[0]; u.Kind != KindFinalReleased || u.Evidence == nil || u.Evidence.Runs[0].Result != RunFailed || out.Item.State != "running" {
		t.Fatalf("the failed gate's release %+v, task %+v", u, out.Item)
	}
	reject(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "again"}, 409)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	req := call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c'))).Updates[0]
	// A refused merge also keeps the request's evidence.
	if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "check ci/tier1 is not green"); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.s.RecordFinalRefused(d.acc.ID, req.ID, "again"), 409)
	if acc := d.item(t, d.acc.ID); acc.State != "running" || d.holder(t) != "" {
		t.Fatalf("after a refused merge: %+v, holder %q", acc, d.holder(t))
	}
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	again := call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c'))).Updates[0]
	if err := d.s.RecordDelivered(d.acc.ID, again.ID, sha('c'), sha('7')); err != nil {
		t.Fatal(err)
	}
	inTx(t, d.s, func(tx *Tx) {
		if got := FullGates(PlanEvidence(tx, d.plan.ID)); got != 2 {
			t.Fatalf("full gates %d, want the red one and the green one", got)
		}
	})
	if got := len(kinds(t, d.s, d.plan.ID, KindDelivered)); got != 1 {
		t.Fatalf("delivered %d times", got)
	}
}

func TestATurnBlocksNoOtherWorkerFields(t *testing.T) {
	d := newDelivering(t)
	a := d.accepting(t)
	reject(t, d.s, a, Request{Op: "edit", ID: d.acc.ID, Version: 1, Item: Item{Title: "x", Final: &Finalisation{}}}, 403)
	reject(t, d.s, op, Request{Op: "edit", ID: d.plan.ID, Version: d.plan.Version, Item: Item{Title: "x", Delivered: &PlanDelivery{}}}, 400)
	reject(t, d.s, a, Request{Op: "say", ID: d.acc.ID, Body: "x", Evidence: &Evidence{}}, 400)
}

func TestRollbackFollowsTheMergeMethod(t *testing.T) {
	for method, want := range map[string]string{
		"squash": "git revert " + sha('7'),
		"merge":  "git revert -m 1 " + sha('7'),
		"rebase": "git revert --no-edit " + sha('9') + ".." + sha('7'),
	} {
		if got := Rollback(method, sha('9'), sha('7')); got != want {
			t.Errorf("%s: %q, want %q", method, got, want)
		}
	}
}

func TestFullGatesCountsEachAttestedFullRunOnce(t *testing.T) {
	green, red := fullGate('c'), fullGate('c')
	green.Source, red.Source = EvidenceWorker, EvidenceWorker
	red.Runs = []GateRun{{Command: "make test", Result: RunFailed}}
	red.Ended = red.Ended.Add(time.Minute)
	focused := green
	focused.Scope = ScopeFocused
	machine := green
	machine.Source = EvidenceMachine
	empty := green
	empty.Runs = nil
	for name, c := range map[string]struct {
		evs  []Evidence
		want int
	}{
		"none":             {nil, 0},
		"one":              {[]Evidence{green}, 1},
		"attested again":   {[]Evidence{green, green}, 1},
		"red and green":    {[]Evidence{red, green}, 2},
		"focused, machine": {[]Evidence{focused, machine, empty}, 0},
	} {
		if got := FullGates(c.evs); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}
