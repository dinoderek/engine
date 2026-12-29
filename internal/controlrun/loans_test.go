package controlrun

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

type loanHost struct {
	*contended
	pending bool
	err     error
	seen    hostops.MergeRequest
}

func (h *loanHost) FinalCI(r hostops.MergeRequest) (bool, error) {
	h.seen = r
	return h.pending, h.err
}

type loanRig struct {
	*contention
	ci              *loanHost
	borrower, other control.Item
}

func waitingCI(t *testing.T) *loanRig {
	t.Helper()
	r := newContention(t, recovery.Legacy)
	h := &loanHost{contended: r.host, pending: true}
	r.c.Client = func(hosts.Host) remote.Client { return h }
	r.h.status.Slots = 1
	r.execute(r.holder, control.Request{Op: "state", ID: r.acc.ID, Version: r.item(r.acc.ID).Version, State: "in-review", Item: control.Item{PR: finalPRURL}})
	r.execute(r.holder, control.Request{Op: "final-wait", ID: r.acc.ID, Merge: &control.MergeRequest{PR: finalPRURL, Head: r.integration().Tip}})
	r.idle(r.acc)
	clear(r.woke)
	return &loanRig{contention: r, ci: h, borrower: r.plan1(""), other: r.plan1("")}
}

func (r *loanRig) lend() {
	r.t.Helper()
	r.pass(time.Minute) // Bring the candidate plans through lint.
	r.h.status.Checkpoints = true
	r.pass(time.Minute)
	at := r.attempt(r.borrower)
	if at.ID == "" || at.Loan.From != r.holder.Attempt || r.attempt(r.other).ID != "" || !r.attempt(r.acc).Parked {
		r.t.Fatalf("loan = %+v owner %+v other %q", at.Loan, r.attempt(r.acc).CI, r.attempt(r.other).ID)
	}
	if k := r.h.launches[at.RunID].Spawn.Kickoff; !strings.Contains(k, "engine task checkpoint "+r.borrower.ID) || !strings.Contains(k, "without skipping") {
		r.t.Fatal(k)
	}
	r.checkpoint("continue")
}

func (r *loanRig) checkpoint(want string) {
	r.t.Helper()
	got := r.execute(r.worker(r.borrower), control.Request{Op: "checkpoint", ID: r.borrower.ID})
	if got.Checkpoint != want {
		r.t.Fatalf("checkpoint %q, want %q", got.Checkpoint, want)
	}
}

func TestCIRecallWaitsForIdleThenResumesBeforeCompetition(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.pass(time.Minute)
	if r.attempt(r.borrower).ID != "" || r.attempt(r.acc).Parked || r.ci.seen.Head != r.integration().Tip || r.ci.seen.PR != finalPRNumber {
		t.Fatalf("old host: %+v", r.ci.seen)
	}
	r.lend()
	initial := control.Final(r.item(r.plan.Repo)).Holder.Deadline
	r.ci.pending = false
	r.pass(time.Minute)
	start := r.now
	r.restart()
	r.pass(2 * time.Minute)
	if !r.attempt(r.borrower).Loan.Recall || r.woke[windowOf(r.acc)] != 0 {
		t.Fatal("gate interrupted or recall lost")
	}
	r.checkpoint("yield")
	r.checkpoint("yield")
	r.pass(time.Minute)
	if r.attempt(r.borrower).Parked || r.woke[windowOf(r.acc)] != 0 {
		t.Fatal("acknowledgement freed capacity")
	}
	r.idle(r.borrower)
	r.pass(time.Minute)
	h := control.Final(r.item(r.plan.Repo)).Holder
	if r.woke[windowOf(r.acc)] != 1 || !r.attempt(r.borrower).Parked || !h.Deadline.Equal(initial.Add(r.now.Sub(start))) || !h.Paused.IsZero() {
		t.Fatalf("wake %v turn %+v", r.woke, h)
	}
	r.h.status.Slots = 2
	r.pass(time.Minute)
	if r.woke[windowOf(r.borrower)] != 1 || r.attempt(r.other).ID != "" || r.attempt(r.borrower).Loan.From != "" {
		t.Fatalf("displaced work lost: %v", r.woke)
	}
	r.checkpoint("continue")
}

func TestRecallTakesFreeCapacityAndIgnoresStaleYield(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.ci.err = context.DeadlineExceeded
	r.pass(time.Minute)
	r.h.status.Slots = 2
	r.pass(time.Minute)
	r.checkpoint("continue")
	if r.woke[windowOf(r.acc)] != 1 || r.attempt(r.acc).CI.Request != 0 {
		t.Fatal(r.woke)
	}
	if _, ok := entry(t, r.c, r.acc.ID); ok {
		t.Fatal("probe authorized merge")
	}
}

func TestRecallReturnsHoldAndRestoresOnlyUnspentWindow(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.ci.pending = false
	r.pass(time.Minute)
	left := control.Final(r.item(r.plan.Repo)).Holder.Deadline.Sub(r.now)
	r.restart()
	r.pass(control.FinalOfferWait)
	f := control.Final(r.item(r.plan.Repo))
	if f.Holder != nil || f.Waiting[0].Task != r.acc.ID || f.Waiting[0].Remaining != left {
		t.Fatalf("recalled %+v", f)
	}
	r.wantCalm("active gate", r.acc)
	r.checkpoint("yield")
	r.idle(r.borrower)
	r.pass(time.Minute)
	h := control.Final(r.item(r.plan.Repo)).Holder
	if h == nil || h.Task != r.acc.ID || h.Deadline.Sub(r.now) != left || r.woke[windowOf(r.acc)] != 1 {
		t.Fatalf("reacquired %+v wakes %v", h, r.woke)
	}
}

func queuedLoan(t *testing.T) *loanRig {
	t.Helper()
	r := newContention(t, recovery.Legacy)
	r.h.status.Checkpoints = true
	r.h.status.Slots = 1
	r.g.mergeReply = &hostops.Merged{Outcome: hostops.MergePending, Code: hostops.CodePendingChecks, Reason: "pending", RunningCI: true}
	r.deliver(r.holder, gate)
	r.idle(r.acc)
	task := r.plan1("")
	r.pass(time.Minute)
	r.pass(time.Minute)
	if at := r.attempt(task); at.Loan.From != r.holder.Attempt || !r.attempt(r.acc).CI.Queued {
		t.Fatalf("queued loan %+v %+v", at.Loan, r.attempt(r.acc).CI)
	}
	clear(r.woke)
	return &loanRig{contention: r, borrower: task}
}

func TestQueuedFinalCanLendOnlyOnConfirmedCI(t *testing.T) {
	t.Parallel()
	r := queuedLoan(t)
	r.g.mergeReply = &hostops.Merged{Outcome: hostops.MergeRefused, Code: hostops.CodeRed, Reason: "failed check"}
	r.pass(time.Minute)
	r.pass(time.Minute)
	if r.turn().Holder != nil || r.item(r.acc.ID).State != "running" {
		t.Fatalf("expected repair after red: %+v", r.turn())
	}
	r.checkReleaseWake()
}

func TestExpiredCIWaitRecallsAfterRelease(t *testing.T) {
	t.Parallel()
	for _, queued := range []bool{false, true} {
		var r *loanRig
		if queued {
			r = queuedLoan(t)
		} else {
			r = waitingCI(t)
			r.lend()
		}
		r.now = r.turn().Holder.Deadline.Add(time.Second)
		r.c.sweepTurns()
		if r.turn().Holder != nil || len(r.updatesOf(r.acc.ID, control.KindFinalReleased)) != 1 {
			t.Fatal("external CI did not expire")
		}
		r.restart()
		r.pass(time.Minute)
		r.checkReleaseWake()
	}
}

func (r *loanRig) checkReleaseWake() {
	t, task := r.t, r.borrower
	r.checkpoint("yield")
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 0 {
		t.Fatal("early repair")
	}
	r.idle(task)
	r.pass(time.Minute)
	if r.woke[windowOf(r.first)] != 1 || r.woke[windowOf(r.acc)] != 0 || !r.attempt(task).Parked {
		t.Fatalf("next turn lost priority: %v", r.woke)
	}
	r.h.status.Slots = 2
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 1 || !r.attempt(task).Parked {
		t.Fatal(r.woke)
	}
	// The borrower follows the older result wake.
	r.h.status.Slots = 3
	r.pass(time.Minute)
	if r.woke[windowOf(task)] != 1 {
		t.Fatal(r.woke)
	}
}

func TestRecallPromptsIdleBorrowerWithoutTakingTheSlot(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.idle(r.borrower)
	r.ci.pending = false
	r.pass(time.Minute)
	r.pass(time.Minute)
	if r.woke[windowOf(r.borrower)] != 1 || r.woke[windowOf(r.acc)] != 0 || r.attempt(r.borrower).Parked {
		t.Fatalf("prompt %v", r.woke)
	}
	r.busy(r.borrower)
	r.checkpoint("yield")
	sessionWindow(r.h, r.borrower).Background = true
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 0 {
		t.Fatal("background work was interrupted")
	}
	sessionWindow(r.h, r.borrower).Background = false
	r.idle(r.borrower)
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 1 {
		t.Fatal(r.woke)
	}
}

func TestOperatorRecallDuringCINeverAddsTime(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	deadline := r.turn().Holder.Deadline
	execute(t, r.c.Service, control.Request{Op: "say", ID: r.acc.ID, Body: "please check"})
	r.pass(time.Minute)
	r.checkpoint("yield")
	r.idle(r.borrower)
	r.pass(time.Minute)
	if r.woke[windowOf(r.acc)] != 1 || r.turn().Holder.Deadline != deadline {
		t.Fatalf("wake %v deadline %v", r.woke, r.turn().Holder)
	}
}

func TestEndedBorrowerReturnsChargeWhileCIContinues(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	r.closes(r.borrower)
	execute(t, r.c.Service, control.Request{Op: "task-stop", ID: r.borrower.ID})
	r.h.status.Checkpoints = false
	r.pass(time.Minute)
	if at := r.attempt(r.acc); at.CI.Borrower != "" || at.Parked || r.attempt(r.other).ID != "" {
		t.Fatalf("owner %+v parked %v", at.CI, at.Parked)
	}
}

func TestRecallPreservesIndependentHostAndHarnessCapacity(t *testing.T) {
	t.Parallel()
	f := reconcile.Fleet{Hosts: []reconcile.HostLoad{{Name: "busy", FreeSlots: 0}, {Name: "other", FreeSlots: 2}}, Caps: map[string]int{"a": 2, "b": 2}}
	p := sleeper{at: control.Attempt{Host: "busy", Harness: "a"}}
	running := f.Running()
	protect(&f, running, p)
	protect(&f, running, p)
	blockLoans(&f, nil, running)
	if f.Caps["a"] != 0 || f.Caps["b"] != 2 || f.Hosts[1].FreeSlots != 2 {
		t.Fatalf("protected %+v", f)
	}
}

func TestOperatorRecallDuringPendingCIReturnsHoldOnTime(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.lend()
	deadline := r.turn().Holder.Deadline
	execute(t, r.c.Service, control.Request{Op: "say", ID: r.acc.ID, Body: "please check"})
	r.pass(time.Minute)
	start := r.now
	if h := r.turn().Holder; !h.Recalled.Equal(start) || !h.Paused.IsZero() {
		t.Fatalf("recall %+v", h)
	}
	r.restart()
	r.pass(control.FinalOfferWait - time.Second)
	if h := r.turn().Holder; h == nil || h.Deadline != deadline || !h.Paused.IsZero() {
		t.Fatalf("before return %+v", h)
	}
	r.pass(time.Second)
	f := r.turn()
	if f.Holder != nil || len(f.Waiting) < 2 || f.Waiting[0].Task != r.acc.ID || f.Waiting[0].Remaining != deadline.Sub(r.now) {
		t.Fatalf("after return %+v", f)
	}
	r.checkpoint("yield")
}

func TestHolderMessagePreventsLoanClaimAndLaunch(t *testing.T) {
	t.Parallel()
	for _, claimed := range []bool{false, true} {
		for _, plan := range []bool{false, true} {
			checkMessageBeforeLaunch(t, claimed, plan)
		}
	}
}

func checkMessageBeforeLaunch(t *testing.T, claimed, plan bool) {
	t.Helper()
	r := waitingCI(t)
	r.pass(time.Minute)
	r.h.status.Checkpoints = true
	f := capacity(t, r.c)
	if len(f.Credits) != 1 {
		t.Fatal("missing credit")
	}
	c := f.Credits[0]
	target := r.acc.ID
	if plan {
		target = r.plan.ID
	}
	say := func() { execute(t, r.c.Service, control.Request{Op: "say", ID: target, Body: "please check"}) }
	inTx(t, r.c.Service.Store, func(tx *control.Tx) {
		item, _ := tx.Item(r.borrower.ID)
		if !claimed {
			say()
		}
		out, err := r.c.Service.DispatchAt(tx, item, control.LaunchSlot{Host: c.Host, Harness: c.Harness, Lender: c.Attempt, Rule: control.RuleRatio})
		if claimed {
			if err != nil {
				t.Fatal(err)
			}
			say()
			_, err = r.c.Service.CheckLaunch(item.ID, out.Attempt.ID)
		}
		if err == nil || !strings.Contains(err.Error(), "CI loan is no longer available") {
			t.Fatalf("claimed %v plan %v: %v", claimed, plan, err)
		}
	})
	r.pass(time.Minute)
	r.pass(time.Minute)
	if b := r.attempt(r.borrower); r.woke[windowOf(r.acc)] != 1 || b.State == "running" || b.Launching {
		t.Fatalf("wake %v borrower %s", r.woke, b.State)
	}
}

func TestUnknownResetProbeNeedsOrdinaryCapacity(t *testing.T) {
	t.Parallel()
	r := waitingCI(t)
	r.pass(time.Minute)
	at := r.attempt(r.acc)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		tx.PutAttempt(control.Attempt{ID: "a999", Item: r.other.ID, Host: at.Host, Harness: at.Harness, State: "ended", Limited: true, Ended: r.now})
		return tx.Err()
	})
	r.h.status.Checkpoints = true
	r.h.refuse = "temporarily busy"
	r.pass(reconcile.ProbeEvery)
	r.restart()
	r.pass(time.Minute)
	if r.attempt(r.borrower).ID != "" || r.attempt(r.acc).CI.Borrower != "" {
		t.Fatal("lent to a subscription probe")
	}
	r.h.status.Slots = 2
	r.pass(time.Minute)
	b := r.attempt(r.borrower)
	if b.State != "dispatching" || b.Refusals == 0 || b.Loan.From != "" {
		t.Fatalf("ordinary probe %s %+v", b.State, b.Loan)
	}
	r.restart()
	r.h.refuse = ""
	r.pass(time.Minute)
	if got := r.attempt(r.borrower); got.ID != b.ID || got.State != "running" {
		t.Fatalf("probe replay %s %s", got.ID, got.State)
	}
}

func TestLoanReservedBeforeLimitCannotReplayAsProbe(t *testing.T) {
	t.Parallel()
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
	r.now = r.now.Add(time.Minute)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		tx.PutAttempt(control.Attempt{ID: "a999", Item: r.other.ID, Host: b.Host, Harness: b.Harness, State: "ended", Limited: true, Ended: r.now})
		return tx.Err()
	})
	r.restart()
	r.pass(reconcile.ProbeEvery)
	if got := r.attempt(r.borrower); got.ID != b.ID || got.State != "dispatching" || got.Launching {
		t.Fatalf("probe replay %s %s", got.ID, got.State)
	}
	f := r.c.fleet(r.c.Config, r.c.Host)
	inTx(t, r.c.Service.Store, func(tx *control.Tx) { f.Limits = control.HarnessLimits(tx) })
	h, _ := f.Host(b.Host)
	w := reconcile.Want{Host: b.Host, Harness: b.Harness, Repo: r.plan.Repo}
	if f.CanReplayLoan(w, h) {
		t.Fatal("probe eligible")
	}
	w.APIKeyName = "independent"
	if !f.CanReplayLoan(w, h) {
		t.Fatal("subscription blocked keyed replay")
	}
}
