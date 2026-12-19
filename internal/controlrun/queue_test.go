package controlrun

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// refusedOnce checks that task's entry ended with a merge-refused update
// whose body has want, and that the operator was told once.
func refusedOnce(t *testing.T, c *Coordinator, id, want string) {
	t.Helper()
	if e, ok := entry(t, c, id); ok {
		t.Fatalf("still queued: %+v", e)
	}
	u, ok := lastUpdate(t, c, id, control.MergeRefused)
	if notices := operatorNotices(t, c, id); !ok || !strings.Contains(u.Body, want) || len(notices) != 1 {
		t.Fatalf("refusal %+v; %d operator notices", u, len(notices))
	}
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[id].State != "in-review" {
		t.Fatalf("task %s after the refusal", st.Items[id].State)
	}
}

func TestAHeadThatDoesNotRefreshIsRefused(t *testing.T) {
	t.Parallel()
	c, _, task, _ := requested(t, reply(hostops.CodeBehind, "main moved"))
	pass(t, c) // its turn
	later(c, reconcile.TurnWait)
	pass(t, c)
	refusedOnce(t, c, task.ID, "not refreshed")
}

func TestChecksPendingTooLongRefuseTheHead(t *testing.T) {
	t.Parallel()
	c, _, task, _ := requested(t, reply(hostops.CodePendingChecks, "check test is still running"))
	pass(t, c)
	later(c, reconcile.ChecksWait)
	pass(t, c)
	refusedOnce(t, c, task.ID, "check test is still running")
}

func TestMergeabilityUnknownTooLongRefusesTheHead(t *testing.T) {
	t.Parallel()
	c, _, task, _ := requested(t, reply(hostops.CodePendingMergeable, "unknown"))
	pass(t, c)
	later(c, reconcile.MergeableWait)
	pass(t, c)
	refusedOnce(t, c, task.ID, "mergeable")
}

func TestRepeatedGhFailuresRefuseTheHead(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, func(hostops.MergeRequest) (hostops.Merged, error) {
		return hostops.Merged{}, errors.New("gh: authentication required")
	})
	for range reconcile.GhFailures + 2 {
		pass(t, c)
		later(c, reconcile.CheckEvery)
	}
	if len(m.merges()) != reconcile.GhFailures {
		t.Fatalf("%d calls, want %d", len(m.merges()), reconcile.GhFailures)
	}
	refusedOnce(t, c, task.ID, "gh auth status")
}

func TestAnUnreachableHostLeavesTheMergeUnknownThenRefusesIt(t *testing.T) {
	t.Parallel()
	c, _, task, _ := requested(t, func(hostops.MergeRequest) (hostops.Merged, error) {
		return hostops.Merged{}, &remote.UnreachableError{Host: "devbox", Address: "devbox", Detail: "timeout"}
	})
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if e := st.Queue[task.ID]; e.FailSince.IsZero() || len(operatorNotices(t, c, task.ID)) != 0 || st.Attempts[st.Items[task.ID].Attempt].State == "ended" {
		t.Fatalf("an outage acted: entry %+v", e)
	}
	later(c, reconcile.HostWait)
	pass(t, c)
	refusedOnce(t, c, task.ID, "unreachable")
}

func TestAHostMissingFromTheConfigRefusesTheHead(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodeMerged, "merged"))
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task.ID)
		at, _ := tx.Attempt(item.Attempt)
		at.Host = "gone"
		tx.PutAttempt(at)
		return nil
	})
	if err := c.queues(c.Config); err != nil {
		t.Fatal(err)
	}
	if len(m.requests) != 0 {
		t.Fatalf("calls %+v", m.requests)
	}
	refusedOnce(t, c, task.ID, "hosts.toml")
}

// queuedTask adds task id of plan, in-review on devbox with a live attempt,
// to repo's merge queue behind the others.
func queuedTask(t *testing.T, c *Coordinator, repo, plan, id string) {
	t.Helper()
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		at := "a" + id[1:]
		u := tx.AppendUpdate(control.Actor{Name: at}, control.Request{ID: id}, "merge-request", "", c.now())
		u.Merge = &control.MergeRequest{PR: reviewedPR, Head: reviewedHead, Method: "squash", Verdict: "APPROVED"}
		tx.PutUpdate(u)
		tx.PutItem(control.Item{ID: id, Kind: "task", Repo: repo, Plan: plan, Title: id, State: "in-review", PR: reviewedPR, Attempt: at, Version: 1})
		tx.PutAttempt(control.Attempt{ID: at, Item: id, Host: "devbox", State: "running"})
		tx.PutQueueEntry(control.QueueEntry{Task: id, Repo: repo, Request: u.ID, PR: reviewedPR, Head: reviewedHead, Seq: u.ID, Phase: control.QueueWaiting})
		return nil
	})
}

func TestOneMergeInFlightPerRepositoryInRequestOrder(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodePendingChecks, "running"))
	queuedTask(t, c, task.Repo, task.Plan, "t90")
	if err := c.queues(c.Config); err != nil {
		t.Fatal(err)
	}
	if len(m.requests) != 1 || m.requests[0].Head != reviewedHead {
		t.Fatalf("calls %+v: want the head alone called", m.requests)
	}
	m.reply = reply(hostops.CodeMerged, "merged")
	if err := c.queues(c.Config); err != nil {
		t.Fatal(err)
	}
	st, _ := snapshotOf(c.Service.Store)
	if st.Queue[task.ID].CheckedAt.IsZero() || st.Items["t90"].State != "done" || len(m.requests) != 2 {
		t.Fatalf("queue %+v, calls %+v", st.Queue, m.requests)
	}
}

func TestRefreshExtensionDoesNotReserveTheQueue(t *testing.T) {
	t.Parallel()
	c, m, task, worker := requested(t, reply(hostops.CodeBehind, "behind"))
	queuedTask(t, c, task.Repo, task.Plan, "t90")
	pass(t, c)
	_, err := c.Service.Execute(worker, control.Request{Op: "merge-extend", ID: task.ID, Body: "running gates", Key: control.Secret()})
	if err != nil {
		t.Fatal(err)
	}
	m.reply = reply(hostops.CodeMerged, "merged")
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if e := st.Queue[task.ID]; e.Phase != control.QueueRefresh || e.Extensions != 1 || st.Items["t90"].State != "done" {
		t.Fatalf("refresh %+v, next task %+v", e, st.Items["t90"])
	}
	later(c, 2*reconcile.TurnWait)
	pass(t, c)
	refusedOnce(t, c, task.ID, "not refreshed")
}

func TestTheHeadIsCalledOncePerIntervalAndAtOnceOnANewRequest(t *testing.T) {
	t.Parallel()
	c, m, task, worker := requested(t, reply(hostops.CodePendingChecks, "running"))
	pass(t, c)
	pass(t, c)
	later(c, reconcile.CheckEvery-time.Second)
	pass(t, c)
	if len(m.requests) != 1 {
		t.Fatalf("%d calls within one interval, want 1", len(m.requests))
	}
	later(c, time.Second)
	pass(t, c)
	if len(m.requests) != 2 {
		t.Fatalf("%d calls once the interval passed, want 2", len(m.requests))
	}
	request(t, c, worker, task.ID, strings.Repeat("b", 40))
	pass(t, c)
	if len(m.requests) != 3 || m.requests[2].Head != strings.Repeat("b", 40) {
		t.Fatalf("calls %+v: want the new request called at once", m.requests)
	}
}

// The queue rereads the server just before a host call: a question asked
// after the pass decided to merge holds the merge instead.
func TestAMergeRereadsTheServerBeforeTheHostCall(t *testing.T) {
	t.Parallel()
	c2, m2, task2, worker2 := requested(t, reply(hostops.CodeMerged, "merged"))
	v, err := c2.queueView(task2.Repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.steps(reconcile.DecideQueue(v)); err != nil {
		t.Fatal(err)
	}
	v, _ = c2.queueView(task2.Repo)
	acts := reconcile.DecideQueue(v)
	if len(acts) != 1 || acts[0].Kind != reconcile.Merge {
		t.Fatalf("actions %+v", acts)
	}
	if _, err := c2.Service.Execute(worker2, control.Request{Op: "ask", ID: task2.ID, Body: "Wait", Key: "ask"}); err != nil {
		t.Fatal(err)
	}
	if err := c2.call(task2.Repo, acts[0], c2.Config); err != nil {
		t.Fatal(err)
	}
	if len(m2.requests) != 0 {
		t.Fatalf("merged after the question: %+v", m2.requests)
	}
}

// A merge that lands while the executor withdraws the task is still
// recorded, and the operator is told of the race.
func TestAMergeRacingAWithdrawalIsRecorded(t *testing.T) {
	t.Parallel()
	c, m, task, worker := requested(t, nil)
	m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
		st, _ := snapshotOf(c.Service.Store)
		if _, err := c.Service.Execute(worker, control.Request{Op: "state", ID: task.ID, Version: st.Items[task.ID].Version, State: "running", Key: control.Secret()}); err != nil {
			t.Fatal(err)
		}
		return hostops.Merged{Outcome: hostops.MergeDone, Code: hostops.CodeMerged, Reason: "merged at " + reviewedHead}, nil
	}
	if err := c.queues(c.Config); err != nil {
		t.Fatal(err)
	}
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[task.ID].State != "done" || st.Items[task.ID].PR != reviewedPR || len(operatorNotices(t, c, task.ID)) != 1 {
		t.Fatalf("task %+v, notices %d", st.Items[task.ID], len(operatorNotices(t, c, task.ID)))
	}
	// The withdrawal ended the entry, but the merged update still names the
	// head the host merged at.
	inTx(t, c.Service.Store, func(tx *control.Tx) {
		if got := control.MergedHead(tx, task.ID); got != reviewedHead {
			t.Fatalf("merged head %q, want %q", got, reviewedHead)
		}
	})
}

// A head whose session vanishes during its turn is resumed in-review, and
// its turn's bound still refuses it.
func TestAResumedHeadKeepsItsTurnsBound(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodeBehind, "main moved"))
	pass(t, c) // its turn; the window was seen live
	m.status.Windows = nil
	pass(t, c) // vanished
	pass(t, c) // resumed
	st, _ := snapshotOf(c.Service.Store)
	if at := st.Attempts[st.Items[task.ID].Attempt]; at.State == "ended" || st.Items[task.ID].State != "in-review" || st.Queue[task.ID].Phase != control.QueueRefresh {
		t.Fatalf("after the resume: task %s, attempt %+v, entry %+v", st.Items[task.ID].State, at, st.Queue[task.ID])
	}
	later(c, reconcile.TurnWait)
	pass(t, c)
	if _, ok := entry(t, c, task.ID); ok {
		t.Fatal("still queued after its turn's bound")
	}
	if _, ok := lastUpdate(t, c, task.ID, control.MergeRefused); !ok {
		t.Fatal("not refused")
	}
}

func TestExtendedTurnExpiresAtItsNewDeadline(t *testing.T) {
	t.Parallel()
	c, m, task, worker := requested(t, reply(hostops.CodeBehind, "main moved"))
	pass(t, c)
	turn, _ := lastUpdate(t, c, task.ID, control.MergeTurn)
	if !strings.Contains(turn.Body, "merge-extend "+task.ID+" --body") {
		t.Fatalf("missing instructions: %s", turn.Body)
	}
	for range 2 {
		later(c, 40*time.Minute)
		_, err := c.Service.Execute(worker, control.Request{Op: "merge-extend", ID: task.ID, Body: "running gates", Key: control.Secret()})
		if err != nil {
			t.Fatal(err)
		}
		pass(t, c)
	}
	later(c, 55*time.Minute-time.Second)
	pass(t, c)
	if e, ok := entry(t, c, task.ID); !ok || e.Phase != control.QueueRefresh || len(m.merges()) != 1 {
		t.Fatalf("lost or probed the refreshing head: %+v", e)
	}
	later(c, time.Second)
	pass(t, c)
	refusedOnce(t, c, task.ID, "2h15m0s")
}
