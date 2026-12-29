package control

import (
	"strings"
	"testing"
	"time"
)

func TestTheFinalRequestBindsTheTipTheTurnAndTheFullGate(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	call(t, d.s, a, Request{Op: "state", ID: d.one.ID, Version: d.item(t, d.one.ID).Version, State: "running"})
	d.inReview(t, a, d.one.ID)
	reject(t, d.s, a, finalRequest(d.one.ID, 'b', fullGate('b')), 409)
	plain := Request{Op: "merge-request", ID: d.one.ID, Merge: &MergeRequest{PR: finalPR, Head: sha('b'), Method: "squash", Verdict: "APPROVED"}}
	reject(t, d.s, a, plain, 409)
}

func TestAnUnfinishedTaskRefusesTheFinalRequest(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	editItem(t, d.s.Store, d.two.ID, func(i *Item) { i.State = "in-review" })
	reject(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')), 409)
}

func TestAnIntegrationOfTheAcceptanceTaskVoidsItsRequest(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	sync := fullGate('d')
	sync.Base, sync.Form = sha('c'), FormSync
	req := call(t, d.s, a, integrate(d.acc.ID, sync)).Updates[0]
	if h := Final(d.item(t, d.repo.ID)).Holder; h == nil || h.Request != 0 || !strings.Contains(req.Body, "final request on the old tip is void") {
		t.Fatalf("the old tip's request still stands once integration is requested: %+v", h)
	}
	if err := d.s.RecordIntegrated(d.acc.ID, req.ID, sha('c'), "pushed"); err != nil {
		t.Fatal(err)
	}
	acc := d.item(t, d.acc.ID)
	if acc.State != "in-review" || acc.Integrated != nil || d.item(t, d.plan.ID).Integration.Tip != sha('d') {
		t.Fatalf("the acceptance task after its sync: %+v", acc)
	}
	if err := d.s.RecordIntegrated(d.acc.ID, req.ID, sha('c'), "pushed"); err != nil {
		t.Fatalf("a repeated record: %v", err)
	}
	call(t, d.s, a, finalRequest(d.acc.ID, 'd', fullGate('d')))
}

func TestDeliveryIsRecordedOnceAndDeliversThePlan(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	o := d.another(t)
	_, req := d.requested(t)
	b := o.accepting(t)
	call(t, d.s, b, finalTurn(o.acc.ID))
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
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
	if d.holder(t) != "" || d.passOn(t, true) != o.acc.ID || len(kinds(t, d.s, d.acc.ID, KindFinalReleased)) != 1 || len(kinds(t, d.s, d.plan.ID, KindDelivered)) != 1 {
		t.Fatalf("delivery did not pass the turn on: holder %q", d.holder(t))
	}
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatalf("a repeated record: %v", err)
	}
	if got := kinds(t, d.s, d.plan.ID, KindDelivered); len(got) != 1 {
		t.Fatalf("delivered twice: %+v", got)
	}
	wantStatus(t, d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('8'), nil), 409)
	wantStatus(t, d.s.RecordDelivered(d.acc.ID, req.ID-1, sha('c'), sha('7'), nil), 404)
	wantStatus(t, d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), "abc", nil), 400)
}

func mergedHeadOf(t *testing.T, s Service, id string) (head string) {
	t.Helper()
	inTx(t, s, func(tx *Tx) { head = MergedHead(tx, id) })
	return head
}

func TestAMergeAtAnotherHeadIsNeverDelivered(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	for range 2 {
		if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('e'), sha('7'), nil); err != nil {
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
	t.Parallel()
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
	if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "check ci/tier1 is not green", "", Parts{}); err != nil {
		t.Fatal(err)
	}
	if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "again", "", Parts{}); err != nil || len(kinds(t, d.s, d.acc.ID, MergeRefused)) != 1 {
		t.Fatalf("a repeated refusal: %v", err)
	}
	if acc := d.item(t, d.acc.ID); acc.State != "running" || d.holder(t) != "" {
		t.Fatalf("after a refused merge: %+v, holder %q", acc, d.holder(t))
	}
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	again := call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c'))).Updates[0]
	if err := d.s.RecordDelivered(d.acc.ID, again.ID, sha('c'), sha('7'), nil); err != nil {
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

func TestRollbackFollowsTheMergeMethod(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestAVoidedRequestIsNeverDelivered(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, req := d.requested(t)
	sync := fullGate('d')
	sync.Base, sync.Form = sha('c'), FormSync
	u := call(t, d.s, a, integrate(d.acc.ID, sync)).Updates[0]
	if err := d.s.RecordIntegrated(d.acc.ID, u.ID, sha('c'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	if plan := d.item(t, d.plan.ID); plan.State == "done" || plan.Delivered != nil {
		t.Fatalf("a voided request delivered %+v", plan)
	}
	refused := kinds(t, d.s, d.acc.ID, MergeRefused)
	if d.holder(t) != "" || len(refused) != 1 || !strings.Contains(refused[0].Body, "recorded tip is now "+sha('d')) {
		t.Fatalf("holder %q, refusals %+v", d.holder(t), refused)
	}
}

func TestARefusalAfterTheTurnLapsedIsStillRecorded(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	at := d.s.now().Add(FinalTurnWait)
	d.s.Now = func() time.Time { return at }
	sweep(t, d.s)
	if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "check ci/tier1 is not green", "", Parts{}); err != nil {
		t.Fatal(err)
	}
	if refused := kinds(t, d.s, d.acc.ID, MergeRefused); len(refused) != 1 || d.item(t, d.acc.ID).State != "in-review" {
		t.Fatalf("refusals %+v, task %+v", refused, d.item(t, d.acc.ID))
	}
	// A refused request later reported merged elsewhere still tells the operator.
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('e'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	notices := 0
	for _, u := range call(t, d.s, op, Request{Op: "updates", ID: d.acc.ID}).Updates {
		if u.Recipient == "operator" {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("%d operator notices, want 1", notices)
	}
}

func TestAnEarlierIntegrationOfTheAcceptanceTaskReplaysAsANoOp(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	d.inReview(t, a, d.acc.ID)
	var reqs []Update
	for i, head := range []byte{'d', 'e'} {
		ev := fullGate(head)
		ev.Base, ev.Form = sha(byte('c'+i)), FormSync
		reqs = append(reqs, call(t, d.s, a, integrate(d.acc.ID, ev)).Updates[0])
		if err := d.s.RecordIntegrated(d.acc.ID, reqs[i].ID, ev.Base, "pushed"); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.s.RecordIntegrated(d.acc.ID, reqs[0].ID, sha('c'), "pushed"); err != nil {
		t.Fatalf("replaying the first integration: %v", err)
	}
}

func TestADeliveryAfterItsTurnLapsedTellsTheOperator(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	at := d.s.now().Add(FinalTurnWait)
	d.s.Now = func() time.Time { return at }
	sweep(t, d.s)
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	var notices []Update
	for _, u := range call(t, d.s, op, Request{Op: "updates", ID: d.acc.ID}).Updates {
		if u.Recipient == "operator" {
			notices = append(notices, u)
		}
	}
	if d.item(t, d.plan.ID).State != "done" || len(notices) != 1 || !strings.Contains(notices[0].Body, "no longer stood") {
		t.Fatalf("a late delivery's notices: %+v", notices)
	}
}

func TestABrokenRecordedHistoryRefusesTheFinalRequest(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Integration.Base = sha('0') })
	reject(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')), 409)
}

func TestATaskMergeRequestTakesNoEvidence(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := running(t, s)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: itemOf(t, s, task.ID).Version, State: "in-review", Item: Item{PR: good().PR}})
	r := ready(task.ID, good())
	ev := fullGate('c')
	r.Evidence = &ev
	reject(t, s, worker, r, 400)
	call(t, s, worker, ready(task.ID, good()))
}
