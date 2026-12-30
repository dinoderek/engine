package control

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheFleetQueueTellsMergeStatesApart(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	old := w.now.Add(-time.Minute)
	cases := []struct {
		id, state, why string
		unsettled      bool
		entry          QueueEntry
		change         func(*Item, *Attempt)
	}{
		{id: "t20", state: WorkQueued, entry: QueueEntry{}},
		{id: "t21", state: WorkChecking, why: "had not finished", entry: QueueEntry{CheckedAt: old}},
		{id: "t22", state: WorkChecking, why: "mergeable", entry: QueueEntry{CheckedAt: old, WaitSince: old}},
		{id: "t23", state: WorkChecking, why: "unreachable since", unsettled: true, entry: QueueEntry{CheckedAt: old, FailSince: old}},
		{id: "t24", state: WorkChecking, why: "last 2 host calls", unsettled: true, entry: QueueEntry{CheckedAt: old, Failures: 2}},
		{id: "t25", state: WorkChecking, why: "outstayed", entry: QueueEntry{CheckedAt: old, Reason: "outstayed"}},
		{id: "t26", state: WorkChecking, why: "answer was lost", unsettled: true, entry: QueueEntry{Phase: QueueCheck}},
		{id: "t41", state: WorkChecking, why: "had not finished", unsettled: true, entry: QueueEntry{CheckedAt: old, PendingRule: 2}},
		{id: "t27", state: WorkRefreshing, why: "behind", entry: QueueEntry{Phase: QueueRefresh, TurnAt: old, Reason: "3 commits behind"}},
		{id: "t28", state: WorkRefreshWait, why: "slot", entry: QueueEntry{Phase: QueueRefresh, TurnAt: old, Request: 28}, change: func(_ *Item, at *Attempt) { at.DeferredRefresh = 28 }},
		{id: "t29", state: WorkHeld, why: "held", entry: QueueEntry{}, change: func(i *Item, _ *Attempt) { i.Held = true }},
		{id: "t30", state: WorkHeld, why: "its task is ", entry: QueueEntry{}, change: func(i *Item, _ *Attempt) { i.State = "needs-human" }},
		{id: "t31", state: WorkHeld, why: "dropped", entry: QueueEntry{}, change: func(i *Item, _ *Attempt) { i.Dropped = &Drop{} }},
		{id: "t32", state: WorkHeld, why: "another plan", entry: QueueEntry{}, change: func(i *Item, _ *Attempt) { i.PlanMove = &PlanMove{} }},
		{id: "t33", state: WorkHeld, why: "t40 has the finalisation turn on pi", entry: QueueEntry{CheckedAt: old}, change: func(_ *Item, at *Attempt) { at.Host = "pi" }},
	}
	w.edit(func(tx *Tx) {
		for i, c := range cases {
			at := onSlot(tx, c.id, "mac", "in-review", w.now)
			if item := tx.item(c.id); c.change != nil {
				c.change(&item, &at)
				tx.PutItem(item)
				tx.PutAttempt(at)
			}
			c.entry.Task, c.entry.Repo, c.entry.Seq, c.entry.PR, c.entry.Head = c.id, "r1", i+1, tx.item(c.id).PR, sha('a')
			c.entry.Request = Number(c.id)
			if c.entry.Phase == "" {
				c.entry.Phase = QueueWaiting
			}
			tx.PutQueueEntry(c.entry)
		}
		onSlot(tx, "t40", "pi", "in-review", w.now)
		repo := tx.item("r1")
		repo.Final = &Finalisation{Holder: &FinalTurn{Host: "pi", Task: "t40", Attempt: "a40", Granted: old, Deadline: w.now.Add(time.Hour)}}
		tx.PutItem(repo)
	})
	got := w.read("").Merges
	if len(got) != len(cases) {
		t.Fatalf("%d merges, want %d", len(got), len(cases))
	}
	for i, c := range cases {
		r := got[i]
		if r.ID != c.id || r.Place != i+1 || r.State != c.state || !strings.Contains(r.Why, c.why) || r.Unsettled != c.unsettled || r.Call != nil || r.Head == "" || r.PR == "" {
			t.Errorf("%s: %+v, want %s, %q", c.id, r, c.state, c.why)
		}
	}
	if want := old.Add(TurnWait); !queueRow(t, got, "t27").Deadline.Equal(want) || !queueRow(t, got, "t28").Deadline.IsZero() {
		t.Errorf("refresh deadlines %v and %v, want %v and none", queueRow(t, got, "t27").Deadline, queueRow(t, got, "t28").Deadline, want)
	}
	editItem(t, w.s.Store, "p2", func(p *Item) { p.Coordinating = false })
	if r := w.read("").Merges[0]; r.State != WorkHeld || !strings.Contains(r.Why, "stopped") {
		t.Errorf("a stopped plan's merge: %+v", r)
	}
}

// The first call made under a rule or an approval has nothing unsettled, though
// the entry already says what it was made under; one that asks after it has.
func TestTheFleetQueueTellsAFirstCallFromAReadback(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	entry := QueueEntry{Task: "t20", Repo: "r1", Seq: 1, Request: 5, Phase: QueueCheck, PendingRule: 1}
	w.edit(func(tx *Tx) { onSlot(tx, "t20", "mac", "in-review", w.now); tx.PutQueueEntry(entry) })
	for _, readback := range []bool{false, true} {
		release, err := w.s.BeginMerge(entry, readback)
		if err != nil || release == nil {
			t.Fatal(err)
		}
		if r := w.read("").Merges[0]; r.State != WorkCalling || r.Unsettled != readback {
			t.Errorf("readback %v: %+v", readback, r)
		}
		release()
	}
	if r := w.read("").Merges[0]; !r.Unsettled {
		t.Errorf("a call lost with the server: %+v", r)
	}
	// A call for a request made since the records were read has not outlived it.
	late := entry
	late.Task, late.Request = "t21", 1000
	w.edit(func(tx *Tx) { onSlot(tx, "t21", "mac", "in-review", w.now) })
	w.s.Store.mergeCalls.Store("t21", mergeCall{entry: late, host: "mac", at: w.now})
	if r := queueRow(t, w.read("").Merges, "t21"); r.State != WorkCalling || r.Place != 0 {
		t.Errorf("a call newer than the records: %+v", r)
	}
}

// A final request's refresh ends with its turn, whose clock can stop.
func TestAFinalRefreshIsBoundedByItsTurn(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	d.requested(t)
	storeWrite(t, d.s, func(tx *Tx) {
		e, _ := tx.QueueEntry(d.acc.ID)
		e.Phase, e.TurnAt, e.Reason = QueueRefresh, d.s.now(), "behind"
		tx.PutQueueEntry(e)
	})
	read := func() (QueueWork, QueueTurn) {
		q := call(t, d.s, op, Request{Op: OpFleetQueue}).FleetQueue
		return queueRow(t, q.Merges, d.acc.ID), q.Turns[0]
	}
	if row, turn := read(); row.State != WorkRefreshing || row.Deadline.IsZero() || !row.Deadline.Equal(turn.Deadline) {
		t.Fatalf("refresh until %v, its turn until %v", row.Deadline, turn.Deadline)
	}
	editItem(t, d.s.Store, d.repo.ID, func(r *Item) { r.Final.Holder.Paused = d.s.now() })
	if row, _ := read(); !row.Deadline.IsZero() {
		t.Fatalf("a stopped clock has the deadline %v", row.Deadline)
	}
}

// A call out is shown with where and since when it was made, never as a merge,
// and stays shown when its entry is withdrawn, or requested again, meanwhile.
func TestTheFleetQueueShowsACallThatOutlivesItsEntry(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	entry := QueueEntry{Task: "t20", Repo: "r1", Seq: 1, Request: 5, Phase: QueueCheck, PR: fmt.Sprintf("https://github.com/owner/demo/pull/%d", 20), Head: sha('a')}
	w.edit(func(tx *Tx) {
		onSlot(tx, "t20", "mac", "in-review", w.now)
		tx.PutQueueEntry(entry)
		for tx.NewestUpdate() < 6 { // the requests are among the records
			tx.AppendUpdate(op, Request{ID: "t20"}, "say", "", w.now)
		}
	})
	release, err := w.s.BeginMerge(entry, false)
	if err != nil || release == nil {
		t.Fatal(err)
	}
	started := w.now
	w.now = w.now.Add(time.Minute)
	check := func(r QueueWork, state string) {
		t.Helper()
		if r.State != state || r.Call == nil || r.Call.Host != "mac" || !r.Call.Started.Equal(started) || r.Head != entry.Head || r.PR != entry.PR || r.Host != "mac" {
			t.Fatalf("%+v, call %+v; want %s", r, r.Call, state)
		}
	}
	got := w.read("").Merges
	if check(got[0], WorkCalling); len(got) != 1 {
		t.Fatalf("one call has %d rows", len(got))
	}
	again := entry
	again.Request, again.Head, again.Phase = 6, sha('b'), QueueWaiting
	w.edit(func(tx *Tx) { tx.PutQueueEntry(again) })
	if got = w.read("").Merges; len(got) != 2 || got[0].State != WorkQueued || got[0].Head != again.Head || got[0].Call != nil {
		t.Fatalf("a new request during the call: %+v", got)
	}
	check(got[1], WorkDetached)
	w.edit(func(tx *Tx) { tx.DeleteQueueEntry("t20") })
	if got = w.read("mac").Merges; len(got) != 1 || got[0].Place != 0 {
		t.Fatalf("a withdrawn entry: %+v", got)
	}
	check(got[0], WorkDetached)
	editItem(t, w.s.Store, "t20", func(i *Item) { i.State = "done" })
	if got = w.read("").Merges; len(got) != 0 {
		t.Fatalf("a recorded merge: %+v", got)
	}
	editItem(t, w.s.Store, "t20", func(i *Item) { i.State = StateCancelled })
	check(w.read("").Merges[0], WorkDetached)
	release()
	if got = w.read("").Merges; len(got) != 0 {
		t.Fatalf("after the call: %+v", got)
	}
}

func TestTheFleetQueueShowsIntegrationsApartFromMerges(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	set := func(in *Integration) {
		editItem(t, w.s.Store, "p2", func(p *Item) { p.Delivery, p.Integration = DeliveryPlan, in })
	}
	w.edit(func(tx *Tx) {
		for i, id := range []string{"t20", "t21", "t22"} {
			onSlot(tx, id, "mac", "in-review", w.now)
			tx.PutQueueEntry(QueueEntry{Task: id, Repo: "r1", Plan: "p2", Seq: i + 1, Request: 20 + i, Phase: QueueWaiting, Head: sha('a')})
		}
		e, _ := tx.QueueEntry("t22")
		e.Phase, e.Reason = QueueRefresh, "the tip moved"
		tx.PutQueueEntry(e)
	})
	states := func() (out []string) {
		q := w.read("")
		if len(q.Merges) != 0 {
			t.Fatalf("integrations among merges: %+v", q.Merges)
		}
		for _, r := range q.Integrations {
			out = append(out, r.ID+" "+r.State)
		}
		return out
	}
	open := Integration{Branch: "b", Base: sha('b'), Tip: sha('b')}
	call := open
	call.Call = &BranchCall{Task: "t20", Request: 20, Head: sha('a'), Host: "mac", At: w.now}
	gone := open
	gone.Call = &BranchCall{Task: "t23", Request: 3, Head: sha('c'), Host: "pi", At: w.now}
	missing, moved := open, open
	missing.Missing, moved.Moved = true, sha('d')
	for name, c := range map[string]struct {
		in   *Integration
		want []string
	}{
		"open":      {&open, []string{"t20 queued", "t21 queued", "t22 refreshing"}},
		"calling":   {&call, []string{"t20 calling", "t21 queued", "t22 refreshing"}},
		"withdrawn": {&gone, []string{"t20 queued", "t21 queued", "t22 refreshing", "t23 detached"}},
		"missing":   {&missing, []string{"t20 held", "t21 held", "t22 held"}},
		"moved":     {&moved, []string{"t20 held", "t21 held", "t22 held"}},
		"creating":  {&Integration{Branch: "b", Call: &BranchCall{Base: sha('b'), Host: "mac", At: w.now}}, []string{"t20 held", "t21 held", "t22 held", "p2 calling"}},
	} {
		w.edit(func(tx *Tx) { tx.PutItem(Item{ID: "t23", Kind: "task", Plan: "p2", Repo: "r1", State: "done"}) })
		set(c.in)
		if got := states(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	set(&open)
	editAttempt(t, w.s.Store, "a22", func(at *Attempt) { at.State, at.Reason = "ended", EndVanished })
	if got := states(); got[2] != "t22 refresh-waiting" {
		t.Errorf("a refresh whose session died: %q", got)
	}
}

// Every list is cut, with how much is left out, after it is narrowed to a host.
func TestTheFleetQueueIsBounded(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.edit(func(tx *Tx) {
		for i := range queueRows + 7 {
			host := "mac"
			if i < 5 {
				host = "pi"
			}
			id := fmt.Sprintf("t%d", 100+i)
			onSlot(tx, id, host, "in-review", w.now)
			tx.PutQueueEntry(QueueEntry{Task: id, Repo: "r1", Seq: i + 1, Phase: QueueWaiting})
		}
	})
	all, pi, mac := w.read(""), w.read("pi"), w.read("mac")
	if len(all.Sessions) != queueRows || len(all.Merges) != queueRows || all.More["sessions"] != 7 || all.More["merges"] != 7 {
		t.Errorf("all: %d sessions, %d merges, more %v", len(all.Sessions), len(all.Merges), all.More)
	}
	if len(pi.Sessions) != 5 || len(pi.More) != 0 || len(mac.Merges) != queueRows || mac.More["merges"] != 2 {
		t.Errorf("one host: %d on pi, %d on mac, more %v and %v", len(pi.Sessions), len(mac.Merges), pi.More, mac.More)
	}
}
