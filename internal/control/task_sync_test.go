package control

import (
	"strings"
	"testing"
	"time"
)

// taskSync is a sync of head on base with the registered full gate, as a
// task that is not the acceptance task requests it.
func taskSync(base, head byte) Evidence {
	ev := fullGate(head)
	ev.Base, ev.Form = sha(base), FormSync
	return ev
}

// setState moves task to state, as its execution a.
func (d *delivering) setState(t *testing.T, a Actor, id, state string) {
	t.Helper()
	call(t, d.s, a, Request{Op: "state", ID: id, Version: d.item(t, id).Version, State: state})
}

func TestATasksSyncNeedsTheRegisteredFullGate(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	for name, c := range map[string]struct {
		edit func(*Evidence)
		want string
	}{
		"focused scope":            {func(e *Evidence) { e.Scope = ScopeFocused }, "needs the full gate"},
		"full command left out":    {func(e *Evidence) { *e = withGateCommand(*e, "make test-impacted") }, "registered full command"},
		"full command paraphrased": {func(e *Evidence) { *e = withGateCommand(*e, "make test ") }, "registered full command"},
		"refresh base": {func(e *Evidence) {
			e.Scope, e.RefreshBase = ScopeFocused, sha('8')
			*e = withGateCommand(*e, "make test-impacted")
		}, "only the acceptance task " + d.acc.ID},
		"stale base":   {func(e *Evidence) { e.Base = sha('c') }, "rebuild on it"},
		"not approved": {func(e *Evidence) { e.Verdict = "CHANGES_REQUESTED" }, "APPROVED"},
	} {
		t.Run(name, func(t *testing.T) {
			ev := taskSync('a', 'b')
			c.edit(&ev)
			req := integrate(d.one.ID, ev)
			req.Key = Secret()
			_, err := d.s.Execute(a, req)
			wantStatus(t, err, 409)
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("refused with %q, want it to say %q", err, c.want)
			}
		})
	}
	u := call(t, d.s, a, integrate(d.one.ID, taskSync('a', 'b'))).Updates[0]
	if u.Evidence.Form != FormSync || u.Evidence.Scope != ScopeFull {
		t.Fatalf("the admitted sync: %+v", u.Evidence)
	}
}

func TestATasksSyncAdvancesTheTipAndLeavesTheTaskOpen(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	sync := call(t, d.s, a, integrate(d.one.ID, taskSync('a', 'b'))).Updates[0]
	sibling := call(t, d.s, d.review(t, d.two), integrate(d.two.ID, evidence('a', 'c'))).Updates[0]
	before := d.item(t, d.one.ID)
	for range 2 { // the second is a repeat
		if err := d.s.RecordIntegrated(d.one.ID, sync.ID, sha('a'), "pushed"); err != nil {
			t.Fatal(err)
		}
	}
	one := d.item(t, d.one.ID)
	if one.State != "in-review" || one.Version != before.Version || one.Integrated != nil || d.item(t, d.plan.ID).Integration.Tip != sha('b') {
		t.Fatalf("after its sync landed: %+v", one)
	}
	if _, queued := d.queueEntry(t, d.one.ID); queued {
		t.Fatal("the landed sync is still queued")
	}
	if got := kinds(t, d.s, d.one.ID, KindIntegrated); len(got) != 1 || !strings.Contains(got[0].Body, "does not finish the task") {
		t.Fatalf("the integrated updates: %+v", got)
	}
	if got := kinds(t, d.s, d.two.ID, KindIntegrateTurn); len(got) != 1 || got[0].ReplyTo != sibling.ID || !strings.Contains(got[0].Body, "--base "+sha('b')) {
		t.Fatalf("the sibling's turns: %+v", got)
	}
	reject(t, d.s, a, Request{Op: Cleaned, ID: d.one.ID}, 409)

	d.setState(t, a, d.one.ID, "running")
	d.setState(t, a, d.one.ID, "in-review")
	own := call(t, d.s, a, integrate(d.one.ID, evidence('b', 'd'))).Updates[0]
	if err := d.s.RecordIntegrated(d.one.ID, own.ID, sha('b'), "pushed"); err != nil {
		t.Fatal(err)
	}
	one = d.item(t, d.one.ID)
	if one.State != "done" || one.Integrated == nil || *one.Integrated != (TaskIntegration{Commit: sha('d'), Base: sha('b'), Request: own.ID}) {
		t.Fatalf("after its own commit landed: %+v", one)
	}
	// The sync's lost reply, recorded again, changes nothing.
	if err := d.s.RecordIntegrated(d.one.ID, sync.ID, sha('a'), "again"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.plan.ID).Integration.Tip; got != sha('d') {
		t.Fatalf("a repeated sync moved the tip to %s", got)
	}
	inTx(t, d.s, func(tx *Tx) {
		if missing := missingAncestry(tx, tx.item(d.plan.ID)); missing != "" {
			t.Errorf("the tip's recorded history lacks %s", missing)
		}
	})
}

func TestASyncThatLandsAfterItsTaskLeftTheQueueLeavesItRunning(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	sync := call(t, d.s, a, integrate(d.one.ID, taskSync('a', 'b'))).Updates[0]
	d.setState(t, a, d.one.ID, "running")
	if err := d.s.RecordIntegrated(d.one.ID, sync.ID, sha('a'), "the branch is at the head"); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.one.ID); got.State != "running" || got.Integrated != nil {
		t.Fatalf("the task: %+v", got)
	}
	if got := afterNotes(t, d.s, d.one.ID); len(got) != 1 || !strings.Contains(got[0].Lead, "the task stays open") {
		t.Fatalf("the operator is told: %+v", got)
	}
}

func TestATurnAsksATasksSyncForTheFullGate(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	sync := call(t, d.s, a, integrate(d.one.ID, taskSync('a', 'b'))).Updates[0]
	if err := d.s.RecordIntegrateTurn(d.one.ID, sync.ID); err != nil {
		t.Fatal(err)
	}
	turn := lastUpdate(t, d.s, d.one.ID)
	for _, want := range []string{"evidence from the full gate", "merge whose first parent is", "set the task running instead"} {
		if !strings.Contains(turn.Body, want) {
			t.Errorf("the turn %q does not say %q", turn.Body, want)
		}
	}
	if strings.Contains(turn.Body, "focused") {
		t.Errorf("the turn offers a focused gate: %s", turn.Body)
	}
}

// Task two syncs last, on the full gate, so its evidence is on the tip the
// acceptance task starts from: that is still no acceptance proof.
func TestATasksSyncIsNoAcceptanceProof(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	land := func(task Item, a Actor, ev Evidence) {
		t.Helper()
		req := call(t, d.s, a, integrate(task.ID, ev)).Updates[0]
		if err := d.s.RecordIntegrated(task.ID, req.ID, ev.Base, "pushed"); err != nil {
			t.Fatal(err)
		}
	}
	land(d.one, d.review(t, d.one), evidence('a', 'b'))
	two := d.review(t, d.two)
	land(d.two, two, taskSync('b', 'c'))
	own := taskSync('c', 'd')
	own.Form = FormTask
	land(d.two, two, own)

	a := d.review(t, d.acc)
	reject(t, d.s, a, integrate(d.acc.ID, focusedSync('d', 'e', '8')), 409)
	inTx(t, d.s, func(tx *Tx) {
		acc := acceptanceGate{item: tx.item(d.acc.ID), plan: tx.item(d.plan.ID)}
		for _, tip := range []byte{'c', 'd'} {
			if got := acc.gateOn(tx, sha(tip), ""); got != nil {
				t.Errorf("another task's evidence on %c counts as acceptance proof: %+v", tip, got)
			}
		}
	})
}

// A task cancelled after its sync landed was never delivered, so none of its
// timeline is cleanup.
func TestALandedSyncIsNotATasksDelivery(t *testing.T) {
	t.Parallel()
	landed := []TimelineEvent{{Source: SourceUpdate, SourceID: "1", Kind: KindIntegrated, At: time.Unix(60, 0)}}
	for state, want := range map[string]bool{"done": true, StateCancelled: false, "failed": false, "running": false} {
		if got := deliveredAt(landed, Item{State: state}); !got.IsZero() != want {
			t.Errorf("a %s task's delivery: %v", state, got)
		}
	}
}
