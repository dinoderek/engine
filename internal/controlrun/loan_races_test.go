package controlrun

import (
	"errors"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

func TestYieldNeedsAPollAfterCommit(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.ci.pending = false
	r.pass(time.Minute)
	r.idle(r.borrower)
	before := r.c.fleet(r.c.Config, r.c.Host)
	r.checkpoint("yield")
	r.restart()
	if err := r.c.settleTurns(before); err != nil {
		t.Fatal(err)
	}
	inTx(t, r.c.Service.Store, func(tx *control.Tx) {
		mergeCapacity(tx, &before)
	})
	if r.attempt(r.borrower).Parked || !before.Parked[r.holder.Attempt] || before.Hosts[0].FreeSlots != 0 {
		t.Fatalf("stale evidence freed a slot %+v", before.Parked)
	}
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 1 || !r.attempt(r.borrower).Parked {
		t.Fatal(r.woke)
	}
}

func TestRecallReleasesAnIneligibleTurnAtTheLimit(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.ci.pending = false
	r.pass(time.Minute)
	execute(t, r.c.Service, control.Request{Op: "ask", ID: r.plan.ID, Body: "which direction?"})
	r.now = r.now.Add(control.FinalOfferWait)
	r.c.sweepTurns()
	if r.turn().Holder != nil || len(r.updatesOf(r.acc.ID, control.KindFinalReleased)) != 1 {
		t.Fatalf("ineligible hold %+v", r.turn())
	}
}

func TestLoanLaunchReservesCapacityAcrossRefusalAndRestart(t *testing.T) {
	t.Parallel()
	for _, recall := range []bool{false, true} {
		r := waitingCI(t)
		r.pass(time.Minute)
		r.h.status.Checkpoints = true
		r.h.refuse = "temporarily busy"
		r.pass(time.Minute)
		at := r.attempt(r.borrower)
		if at.State != "dispatching" || at.Refusals == 0 || r.attempt(r.other).ID != "" {
			t.Fatalf("unexpected dispatch %+v", at)
		}
		r.restart()
		if f := capacity(t, r.c); f.Hosts[0].FreeSlots != 0 || f.Running()[at.Harness] != 1 {
			t.Fatalf("lost reservation %+v", f.Hosts[0])
		}
		r.h.refuse = ""
		r.ci.pending = !recall
		if !recall {
			// Another live window plus the pending launch exceed the configured cap.
			r.h.status.Windows = append(r.h.status.Windows, hostops.Window{Name: "extra", Alive: true, State: session.StateWorking})
			r.h.status.Runs = append(r.h.status.Runs, hostops.Run{Name: "extra", Record: session.Record{Harness: at.Harness}})
			r.pass(time.Minute)
			if r.attempt(r.borrower).State != "dispatching" {
				t.Fatal("replayed without capacity")
			}
			r.h.status.Windows = r.h.status.Windows[:len(r.h.status.Windows)-1]
			r.h.status.Runs = r.h.status.Runs[:len(r.h.status.Runs)-1]
		}
		r.pass(time.Minute)
		r.pass(time.Minute)
		got := r.attempt(r.borrower)
		if recall && (got.State != "ended" || r.woke[windowOf(r.acc)] != 1) {
			t.Fatalf("recall %+v, wakes %v", got, r.woke)
		}
		if !recall && (got.State != "running" || got.ID != at.ID) {
			t.Fatalf("replay %+v", got)
		}
		if r.attempt(r.other).ID != "" {
			t.Fatal("reservation consumed by competitor")
		}
	}
}

func (r *loanRig) cap(n int) {
	model := r.c.Config.Harnesses["claude"]
	model.MaxSessions = n
	r.c.Config.Harnesses["claude"] = model
}

// Two repositories recall on one harness. The later borrower's idle
// acknowledgement supplies the first holder's slot. Extra host slots do
// not bypass the fleet cap, and the older yield resumes first.
func TestTwoRecallsShareCapacityInAgeOrder(t *testing.T) {
	t.Parallel()
	for name, mixed := range map[string]bool{"same harness": false, "mixed weight and harness": true} {
		t.Run(name, func(t *testing.T) { t.Parallel(); twoRecalls(t, mixed) })
	}
}

func twoRecalls(t *testing.T, mixed bool) {
	r := waitingCI(t)
	r.splits(0)
	r.run(r.first).Record.Heavy = false
	r.h.status.Slots = 2
	r.cap(2)
	r.pass(time.Minute)
	item := r.item(r.first.ID)
	plan := r.item(item.Plan)
	r.execute(r.firstW, control.Request{Op: "state", ID: item.ID, Version: item.Version, State: "in-review", Item: control.Item{PR: finalPRURL}})
	r.execute(r.firstW, control.Request{Op: "final-wait", ID: item.ID, Merge: &control.MergeRequest{PR: finalPRURL, Head: plan.Integration.Tip}})
	r.h.status.Checkpoints = true
	competing := r.plan1("")
	r.pass(time.Minute)
	if r.attempt(r.other).Loan.From != r.firstW.Attempt || r.attempt(r.borrower).Loan.From != r.holder.Attempt {
		t.Fatal("missing paired loans")
	}
	if mixed {
		// Give the second pair a different live harness and heavy charge.
		r.cap(4)
		r.c.Config.Harnesses["codex"] = r.c.Config.Harnesses["claude"]
		for _, task := range []control.Item{r.first, r.other} {
			run := r.run(task)
			run.Record.Heavy, run.Record.Harness = true, "codex"
			mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
				it, _ := tx.Item(task.ID)
				at, _ := tx.Attempt(it.Attempt)
				at.Harness = "codex"
				tx.PutAttempt(at)
				return nil
			})
		}
	}
	clear(r.woke)
	r.ci.pending = false
	r.pass(time.Minute)
	r.restart()
	if !r.attempt(r.borrower).Loan.Recall || !r.attempt(r.other).Loan.Recall {
		t.Fatal("lost recall")
	}
	if out := r.execute(r.worker(r.other), control.Request{Op: "checkpoint", ID: r.other.ID}); out.Checkpoint != "yield" {
		t.Fatal(out)
	}
	r.idle(r.other)
	if !mixed {
		r.h.status.Slots = 5
	}
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 1 || r.woke[windowOf(r.first)] != 0 || r.attempt(competing).ID != "" {
		t.Fatalf("first opening %v", r.woke)
	}
	r.checkpoint("yield")
	r.idle(r.borrower)
	r.pass(time.Minute)
	if r.woke[windowOf(r.first)] != 1 || r.attempt(competing).ID != "" {
		t.Fatalf("second opening %v", r.woke)
	}
	if mixed {
		r.h.status.Slots, r.h.status.HeavySlots = 3, 2
	} else {
		r.cap(3)
	}
	r.pass(time.Minute)
	if r.woke[windowOf(r.other)] != 1 || r.woke[windowOf(r.borrower)] != 0 {
		t.Fatalf("older yield %v", r.woke)
	}
	if mixed {
		r.h.status.Slots = 4
	} else {
		r.cap(4)
	}
	r.pass(time.Minute)
	r.pass(time.Minute)
	if r.woke[windowOf(r.borrower)] != 1 || r.woke[windowOf(r.other)] != 1 || r.attempt(competing).ID != "" {
		t.Fatalf("resumes %v", r.woke)
	}
}

func TestSignOutInterruptsCreditWithoutResettingRecall(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	deadline := r.turn().Holder.Deadline
	r.ci.pending = false
	r.pass(time.Minute)
	recall := r.now
	r.h.status.SignedOut = []string{"claude"}
	r.pass(2 * time.Minute)
	if h := r.turn().Holder; !h.Paused.IsZero() || !h.Recalled.Equal(recall) {
		t.Fatalf("blocked %+v", h)
	}
	r.restart()
	r.h.status.SignedOut = nil
	r.pass(3 * time.Minute)
	if h := r.turn().Holder; !h.Paused.Equal(r.now) || !h.Recalled.Equal(recall) {
		t.Fatalf("recovered %+v", h)
	}
	r.pass(5 * time.Minute)
	f := r.turn()
	if f.Holder != nil || f.Waiting[0].Remaining != deadline.Sub(recall)-3*time.Minute {
		t.Fatalf("wrong balance %+v", f)
	}
}

func TestBorrowedAcceptanceWaitsForIndependentCapacity(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.awaitIndependentTurn()
	settle := func() {
		if err := r.c.settleTurns(r.c.fleet(r.c.Config, r.c.Host)); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	r.restart()
	settle()
	if control.Final(r.item("r901")).Holder != nil || r.attempt(r.acc).Parked || r.attempt(r.borrower).Loan.From != "" {
		t.Fatal("borrower took its own loan as a grant")
	}
	r.h.status.Slots = 2
	settle()
	if h := control.Final(r.item("r901")).Holder; h == nil || !h.Pending() {
		t.Fatalf("no independent offer %+v", h)
	}
}

func (r *loanRig) awaitIndependentTurn() {
	t := r.t
	// Move the fixture's single task plan into its own repository with
	// an integrated tip, as a second acceptance session.
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		repo, _ := tx.Item(r.plan.Repo)
		repo.ID, repo.Final = "r901", nil
		tx.PutItem(repo)
		it, _ := tx.Item(r.borrower.ID)
		p, _ := tx.Item(it.Plan)
		source, _ := tx.Item(r.plan.ID)
		p.Repo, it.Repo = repo.ID, repo.ID
		p.Delivery, p.Integration, p.Gates = source.Delivery, source.Integration, source.Gates
		tx.PutItem(it)
		tx.PutItem(p)
		return nil
	})
	r.execute(r.worker(r.borrower), control.Request{Op: "final-turn", ID: r.borrower.ID})
	r.idle(r.borrower)
	r.h.status.Checkpoints = false
}

func TestKeyedLoanSurvivesSubscriptionLimit(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	b := r.attempt(r.borrower)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		for _, id := range []string{r.holder.Attempt, b.ID} {
			at, _ := tx.Attempt(id)
			at.APIKeyName = "independent"
			tx.PutAttempt(at)
		}
		tx.PutAttempt(control.Attempt{ID: "a999", Item: r.other.ID, Host: b.Host, Harness: b.Harness, State: "ended", Limited: true, Ended: r.now, ResetsAt: r.now.Add(time.Hour).Unix()})
		if len(control.HarnessLimits(tx)) == 0 {
			t.Fatal("missing subscription limit")
		}
		return nil
	})
	r.ci.pending = false
	r.pass(time.Minute)
	if r.turn().Holder.Paused.IsZero() {
		t.Fatal("keyed recall clock kept running")
	}
	r.checkpoint("yield")
	r.idle(r.borrower)
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 1 {
		t.Fatal(r.woke)
	}
	r.h.status.Slots = 2
	r.pass(time.Minute)
	if r.woke[windowOf(r.borrower)] != 1 {
		t.Fatal(r.woke)
	}
}

func TestReturnedLoanTracksFailedWakeAndSignOut(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	deadline := r.turn().Holder.Deadline
	r.ci.pending = false
	r.pass(time.Minute)
	start := r.now
	r.awaitIndependentTurn()
	r.c.Wake = func(reconcile.Session, string) error { return errors.New("wake failed") }
	r.pass(time.Minute)
	if at := r.attempt(r.acc); at.CI.Borrower != "" || !at.Unsure {
		t.Fatalf("wake %+v %v", at.CI, at.Unsure)
	}
	r.restart()
	r.h.status.SignedOut = []string{"claude"}
	r.pass(time.Minute)
	if h := r.turn().Holder; !h.Paused.IsZero() || !h.Recalled.Equal(start) {
		t.Fatalf("blocked %+v", h)
	}
	r.now = start.Add(control.FinalOfferWait)
	r.c.sweepTurns()
	if f := r.turn(); f.Holder != nil || f.Waiting[0].Remaining != deadline.Sub(start)-8*time.Minute {
		t.Fatalf("returned %+v", f)
	}
}

func TestRefusedLoanNeedsFreshQueuedCIForReplay(t *testing.T) {
	t.Parallel()
	r := newContention(t, recovery.Legacy)
	r.h.status.Checkpoints = true
	r.h.status.Slots = 1
	r.g.mergeReply = &hostops.Merged{Outcome: hostops.MergePending, Code: hostops.CodePendingChecks, Reason: "pending", RunningCI: true}
	r.deliver(r.holder, gate)
	r.idle(r.acc)
	task := r.plan1("")
	r.h.refuse = "temporarily busy"
	r.pass(time.Minute)
	r.pass(time.Minute)
	b := r.attempt(task)
	if b.State != "dispatching" || b.Refusals == 0 {
		t.Fatal(b.State)
	}
	e, _ := entry(t, r.c, r.acc.ID)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error { tx.QueueCI(e, false, r.now); return tx.Err() })
	r.g.mergeReply = &hostops.Merged{Outcome: hostops.MergePending, Code: hostops.CodePendingMergeable, Reason: "unknown"}
	r.h.refuse = ""
	r.restart()
	r.pass(time.Minute)
	if got := r.attempt(task); got.State != "ended" || got.ID != b.ID {
		t.Fatalf("replayed without confirmed CI: %s %s", got.ID, got.State)
	}
	r.pass(time.Minute)
	if got := r.attempt(r.acc); got.Parked || got.CI.Borrower != "" || r.attempt(task).State != "ended" {
		t.Fatalf("reservation not returned: %+v, parked %v", got.CI, got.Parked)
	}
}

func TestLoanReplayRespectsHostHolds(t *testing.T) {
	t.Parallel()
	for _, hold := range []control.Request{{Op: "host-pause", ID: "devbox"}, {Op: control.OpHostQuiet, ID: "devbox", Body: "measure", QuietSeconds: 600}} {
		r := waitingCI(t)
		r.pass(time.Minute)
		r.h.status.Checkpoints = true
		r.h.refuse = "temporarily busy"
		r.pass(time.Minute)
		b := r.attempt(r.borrower)
		if b.State != "dispatching" || b.Refusals == 0 || b.Loan.From == "" {
			t.Fatal(b.State)
		}
		r.h.refuse = ""
		execute(t, r.c.Service, hold)
		r.restart()
		r.pass(time.Minute)
		if at := r.attempt(r.borrower); at.ID != b.ID || at.State != "dispatching" || at.Launching || at.Refusals != b.Refusals {
			t.Fatalf("%s: %s %s", hold.Op, at.ID, at.State)
		}
		execute(t, r.c.Service, control.Request{Op: "host-resume", ID: "devbox"})
		r.pass(time.Minute)
		if at := r.attempt(r.borrower); at.ID != b.ID || at.State != "running" {
			t.Fatalf("after %s: %s %s", hold.Op, at.ID, at.State)
		}
	}
}

func TestCIOvercommitSuppressesCredits(t *testing.T) {
	t.Parallel()
	for _, heavy := range []bool{false, true} {
		r := waitingCI(t)
		r.h.status.Checkpoints = true
		r.run(r.acc).Record.Heavy = heavy
		r.cap(5)
		r.h.status.Slots = 2
		r.h.status.HeavySlots = 2
		r.h.status.Windows = append(r.h.status.Windows, hostops.Window{Name: "extra", Alive: true, State: session.StateWorking})
		r.h.status.Runs = append(r.h.status.Runs, hostops.Run{Name: "extra", Record: session.Record{Harness: "claude", Heavy: heavy}})
		r.pass(time.Minute)
		if len(capacity(t, r.c).Credits) != 1 {
			t.Fatal("missing initial credit")
		}
		if heavy {
			r.h.status.HeavySlots = 1
		} else {
			r.h.status.Slots = 1
		}
		if len(capacity(t, r.c).Credits) != 0 {
			t.Fatalf("credit above reduced limit, heavy %v", heavy)
		}
		r.pass(time.Minute)
		if r.attempt(r.borrower).ID != "" {
			t.Fatal("started above host limit")
		}
	}
}

func TestReplayWaitsForSubscriptionEligibility(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.pass(time.Minute)
	r.h.status.Checkpoints = true
	r.h.refuse = "temporarily busy"
	r.pass(time.Minute)
	b := r.attempt(r.borrower)
	if b.State != "dispatching" || b.Refusals == 0 {
		t.Fatal(b.State)
	}
	r.h.refuse = ""
	r.h.status.SignedOut = []string{b.Harness}
	r.pass(time.Minute)
	if r.attempt(r.borrower).State != "dispatching" {
		t.Fatal("launched while signed out")
	}
	r.h.status.SignedOut = nil
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		tx.PutAttempt(control.Attempt{ID: "a999", Item: r.other.ID, Host: b.Host, Harness: b.Harness, State: "ended", Limited: true, Ended: r.now, ResetsAt: r.now.Add(2 * time.Minute).Unix()})
		return nil
	})
	r.restart()
	r.pass(time.Minute)
	if r.attempt(r.borrower).State != "dispatching" {
		t.Fatal("launched during usage hold")
	}
	r.pass(time.Minute + reconcile.ResumeDelay)
	if at := r.attempt(r.borrower); at.ID != b.ID || at.State != "running" {
		t.Fatalf("after reset %s %s", at.ID, at.State)
	}
}

func TestEarlyWakePreservesPendingLoanUntilReconciled(t *testing.T) {
	t.Parallel()
	for _, unknown := range []bool{false, true} {
		r := waitingCI(t)
		r.pass(time.Minute)
		r.h.status.Checkpoints = true
		r.h.refuse = "temporarily busy"
		r.pass(time.Minute)
		b := r.attempt(r.borrower)
		if b.State != "dispatching" || b.Refusals == 0 {
			t.Fatal(b.State)
		}
		r.h.refuse = ""
		if unknown {
			if _, err := r.c.Service.CheckLaunch(b.Item, b.ID); err != nil {
				t.Fatal(err)
			}
		}
		r.h.status.Slots = 2
		r.ci.pending = false
		if err := r.c.checkFinalCI(r.c.Config); err != nil {
			t.Fatal(err)
		}
		f := capacity(t, r.c)
		owner := r.attempt(r.acc)
		if f.Parked[owner.ID] || owner.CI.Ready == 0 {
			t.Fatal("no spare wake")
		}
		if err := r.c.recordWake(reconcile.View{Fleet: f}, reconcile.Item{Item: r.item(r.acc.ID), Current: owner}, owner.CI.Ready); err != nil {
			t.Fatal(err)
		}
		r.restart()
		if after := capacity(t, r.c); after.Hosts[0].FreeSlots != 0 || after.Running()[b.Harness] != 2 || r.attempt(r.borrower).Loan.From != owner.ID {
			t.Fatal("pending reservation lost")
		}
		execute(t, r.c.Service, control.Request{Op: "host-pause", ID: b.Host})
		r.pass(time.Minute)
		got := r.attempt(r.borrower)
		if unknown && (got.State != "dispatching" || got.Loan.From != owner.ID) || !unknown && got.State != "ended" || r.attempt(r.other).ID != "" {
			t.Fatalf("unknown %v: %s %+v", unknown, got.State, got.Loan)
		}
	}
}
