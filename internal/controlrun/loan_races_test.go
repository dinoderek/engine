package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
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
	r.h.status.Slots = 5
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
	r.cap(3)
	r.pass(time.Minute)
	if r.woke[windowOf(r.other)] != 1 || r.woke[windowOf(r.borrower)] != 0 {
		t.Fatalf("older yield %v", r.woke)
	}
	r.cap(4)
	r.pass(time.Minute)
	r.pass(time.Minute)
	if r.woke[windowOf(r.borrower)] != 1 || r.woke[windowOf(r.other)] != 1 || r.attempt(competing).ID != "" {
		t.Fatalf("resumes %v", r.woke)
	}
}
