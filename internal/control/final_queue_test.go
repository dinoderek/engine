package control

import (
	"strings"
	"testing"
	"time"
)

// queueEntry is task's merge or integration queue entry, if any.
func (d *delivering) queueEntry(t *testing.T, task string) (e QueueEntry, ok bool) {
	t.Helper()
	inTx(t, d.s, func(tx *Tx) { e, ok = tx.QueueEntry(task) })
	return e, ok
}

// The final request joins its repository's merge queue, and the repository
// queue's read shows the turn; a repeat keeps the one entry.
func TestTheFinalRequestJoinsTheMergeQueue(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, req := d.requested(t)
	e, ok := d.queueEntry(t, d.acc.ID)
	if !ok || e.Plan != "" || e.Repo != d.repo.ID || e.Request != req.ID || e.Head != sha('c') || e.PR != finalPR || e.Phase != QueueWaiting {
		t.Fatalf("the final request's entry %+v, %v", e, ok)
	}
	out := call(t, d.s, op, Request{Op: "merge-queue", ID: d.repo.ID})
	if len(out.Queue) != 1 || out.Final == nil || out.Final.Holder == nil || out.Final.Holder.Task != d.acc.ID || out.Final.Holder.Request != req.ID {
		t.Fatalf("the queue's read %+v, turn %+v", out.Queue, out.Final)
	}
	if again := call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c'))); again.Updates[0].ID != req.ID || len(again.Queue) != 1 || again.Queue[0] != e {
		t.Fatalf("a repeat %+v", again)
	}
	if plan := call(t, d.s, op, Request{Op: "merge-queue", ID: d.plan.ID}); plan.Final != nil {
		t.Fatalf("a plan's integration queue read shows a turn: %+v", plan.Final)
	}
}

// Every way the request or its turn ends takes the request out of the merge
// queue: an integration of a new tip, rework, the turn's release or lapse,
// and a refusal.
func TestAnEndedFinalRequestLeavesTheMergeQueue(t *testing.T) {
	t.Parallel()
	sync := fullGate('d')
	sync.Base, sync.Form = sha('c'), FormSync
	for name, end := range map[string]func(*testing.T, *delivering, Actor, Update){
		"an integration": func(t *testing.T, d *delivering, a Actor, _ Update) {
			if e := call(t, d.s, a, integrate(d.acc.ID, sync)).Queue[0]; e.Plan != d.plan.ID {
				t.Fatalf("the integration's entry %+v", e)
			}
		},
		"rework": func(t *testing.T, d *delivering, a Actor, _ Update) {
			call(t, d.s, a, Request{Op: "state", ID: d.acc.ID, Version: d.item(t, d.acc.ID).Version, State: "running"})
		},
		"the task's release": func(t *testing.T, d *delivering, a Actor, _ Update) {
			call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "found a bug"})
		},
		"the turn's lapse": func(t *testing.T, d *delivering, _ Actor, _ Update) {
			at := d.s.now().Add(FinalTurnWait)
			d.s.Now = func() time.Time { return at }
			sweep(t, d.s)
		},
		"a refusal": func(t *testing.T, d *delivering, _ Actor, req Update) {
			if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "check test is not green", "", Parts{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDelivering(t)
			a, req := d.requested(t)
			end(t, d, a, req)
			if e, ok := d.queueEntry(t, d.acc.ID); ok && e.Plan == "" {
				t.Fatalf("the ended request is still in the merge queue: %+v", e)
			}
			if h := Final(d.item(t, d.repo.ID)).Holder; h != nil && h.Request != 0 {
				t.Fatalf("the turn still names the request: %+v", h)
			}
		})
	}
}

// A refusal's notice reaches the operator, once; a red check's tells only
// the executor.
func TestAFinalRefusalTellsTheOperatorWhenItSaysTo(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	notice := NoticeOf(NoticeGeneric, finalPR+" left the merge queue.", "the PR is closed", "")
	for range 2 {
		if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "the PR is closed", "", notice); err != nil {
			t.Fatal(err)
		}
	}
	if got := operatorUpdates(t, d); len(got) != 1 || !strings.Contains(got[0].Body, "left the merge queue") {
		t.Fatalf("operator notices %+v", got)
	}
	if got := kinds(t, d.s, d.acc.ID, MergeRefused); len(got) != 1 || !strings.Contains(got[0].Body, "validate it under the acceptance gate contract") {
		t.Fatalf("the refusal %+v", got)
	}
	wantStatus(t, d.s.RecordFinalRefused(d.acc.ID, req.ID+100, "x", "", Parts{}), 404)
}

func operatorUpdates(t *testing.T, d *delivering) []Update {
	t.Helper()
	var out []Update
	for _, u := range call(t, d.s, op, Request{Op: "updates", ID: d.acc.ID}).Updates {
		if u.Recipient == "operator" {
			out = append(out, u)
		}
	}
	return out
}

// A final PR merged at another head is recorded for the operator once,
// never as a delivery, and releases the turn; after a delivery it is no-op.
func TestAMergeOutsideIsRecordedOnceAndNeverDelivers(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	for range 2 {
		if err := d.s.RecordMergedOutside(d.acc.ID, req.ID, "the plan's PR merged at "+sha('e')); err != nil {
			t.Fatal(err)
		}
	}
	if plan := d.item(t, d.plan.ID); plan.State == "done" || d.holder(t) != "" || len(operatorUpdates(t, d)) != 1 {
		t.Fatalf("plan %s, holder %q, notices %+v", plan.State, d.holder(t), operatorUpdates(t, d))
	}
	if _, ok := d.queueEntry(t, d.acc.ID); ok {
		t.Fatal("the request stayed queued")
	}
	wantStatus(t, d.s.RecordMergedOutside(d.acc.ID, req.ID-1, "x"), 404)
	d2 := newDelivering(t)
	_, req2 := d2.requested(t)
	if err := d2.s.RecordDelivered(d2.acc.ID, req2.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	if err := d2.s.RecordMergedOutside(d2.acc.ID, req2.ID, "late"); err != nil || len(operatorUpdates(t, d2)) != 0 {
		t.Fatalf("a merge outside after the delivery: %v, %+v", err, operatorUpdates(t, d2))
	}
}

// The cleanup after a delivery records each integrated task's release and
// the branch's deletion once, and says so on the plan once both are done,
// keeping the rollback.
func TestTheCleanupAfterADeliveryIsRecordedOnce(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	wantStatus(t, d.s.RecordTaskReleased(d.one.ID), 409) // not delivered yet
	wantStatus(t, d.s.RecordBranchDeleted(d.plan.ID, ""), 409)
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	inTx(t, d.s, func(tx *Tx) {
		if !CleanupPending(tx.item(d.plan.ID), tx.ItemsOfPlan(d.plan.ID)) {
			t.Fatal("no cleanup pending after the delivery")
		}
	})
	wantStatus(t, d.s.RecordTaskReleased(d.acc.ID), 404) // never integrated
	wantStatus(t, d.s.RecordBranchDeleted(d.acc.ID, ""), 404)
	wantStatus(t, d.s.RecordBranchDeleted(d.plan.ID, "abc"), 400)
	for range 2 {
		for _, id := range []string{d.one.ID, d.two.ID} {
			if err := d.s.RecordTaskReleased(id); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := kinds(t, d.s, d.plan.ID, KindDeliveryCleaned); len(got) != 0 {
		t.Fatalf("cleaned before the branch was settled: %+v", got)
	}
	for range 2 {
		if err := d.s.RecordBranchDeleted(d.plan.ID, sha('e')); err != nil {
			t.Fatal(err)
		}
	}
	dl := d.item(t, d.plan.ID).Delivered
	cleaned := kinds(t, d.s, d.plan.ID, KindDeliveryCleaned)
	if len(dl.ReleasedTasks) != 2 || dl.BranchKept != sha('e') || dl.BranchDeleted || len(cleaned) != 1 ||
		!strings.Contains(cleaned[0].Body, "git revert "+sha('7')) || !strings.Contains(cleaned[0].Body, "kept origin's") {
		t.Fatalf("delivery %+v, cleaned %+v", dl, cleaned)
	}
}

// A refusal that is not the plan's to repair carries its own advice.
func TestAFinalRefusalCarriesItsAdvice(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	_, req := d.requested(t)
	if err := d.s.RecordFinalRefused(d.acc.ID, req.ID, "host devbox is unreachable", "Wait for the host, then request again.", Parts{}); err != nil {
		t.Fatal(err)
	}
	if got := kinds(t, d.s, d.acc.ID, MergeRefused); len(got) != 1 || got[0].Body != "Not delivered: host devbox is unreachable. Wait for the host, then request again." {
		t.Fatalf("the refusal %+v", got)
	}
}

// A final request in refresh is bounded by its finalisation turn, which
// final-extend extends; merge-extend refuses it.
func TestMergeExtendRefusesAFinalRequest(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	if err := d.s.Store.Write(t.Context(), func(tx *Tx) error {
		e, _ := tx.QueueEntry(d.acc.ID)
		e.Phase, e.TurnAt = QueueRefresh, d.s.now()
		tx.PutQueueEntry(e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := d.s.Execute(a, Request{Op: "merge-extend", ID: d.acc.ID, Body: "syncing", Key: Secret()})
	wantStatus(t, err, 409)
	if !strings.Contains(err.Error(), "final-extend") {
		t.Fatalf("the refusal %v", err)
	}
}
