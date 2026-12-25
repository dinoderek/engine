package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// restart is a new coordinator over the same database, reopened.
func (d *delivery) restart() {
	d.t.Helper()
	store := restartStore(d.t, d.c.Service.Store, d.path)
	c := *d.c
	c.Service.Store = store
	d.c = &c
}

// pendingRequest is task's queued integration request.
func (d *delivery) pendingRequest(task control.Item) control.QueueEntry {
	d.t.Helper()
	e, ok := entry(d.t, d.c, task.ID)
	if !ok {
		d.t.Fatalf("%s is not in the integration queue", task.ID)
	}
	return e
}

// A push whose reply is lost leaves its call recorded: the next pass reads
// the branch, finds it at the head and records the integration, before any
// other candidate is admitted, and calls integrate no more.
func TestALostIntegrateReplyIsSettledBeforeAnotherCandidate(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	head := d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.request(d.worker(d.two), d.two, "two.txt", "two\n")
	d.g.loseNext = true
	pass(t, d.c)
	in := d.integration()
	if in.Call == nil || in.Call.Head != head || d.o.tip(in.Branch) != head || d.item(d.one.ID).State != "in-review" {
		t.Fatalf("after the lost reply: call %+v, origin at %s, one %s", in.Call, d.o.tip(in.Branch), d.item(d.one.ID).State)
	}
	pass(t, d.c)
	if got := d.item(d.one.ID); got.Integrated == nil || got.Integrated.Commit != head || d.integration().Call != nil {
		t.Fatalf("one %+v, call %+v: want the lost reply settled as integrated", got, d.integration().Call)
	}
	if len(d.g.integrates) != 1 {
		t.Fatalf("%d integrate calls, want the lost one only: %+v", len(d.g.integrates), d.g.integrates)
	}
	if e := d.pendingRequest(d.two); e.Phase != control.QueueRefresh {
		t.Fatalf("two, built on the old tip, was not turned: %+v", e)
	}
}

// A coordinator that restarts with a call recorded settles it by a read:
// a push that never ran is cleared and made, one that landed is recorded,
// and neither is called twice.
func TestARestartMidQueueSettlesTheRecordedCall(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, true)
	d.started()
	head1 := d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.failNext = true
	pass(t, d.c)
	if d.integration().Call == nil || d.o.tip(d.integration().Branch) != d.o.main {
		t.Fatalf("a call that never ran: %+v", d.integration())
	}
	d.restart()
	pass(t, d.c)
	if got := d.item(d.one.ID); got.Integrated == nil || got.Integrated.Commit != head1 || len(d.g.integrates) != 2 {
		t.Fatalf("one %+v after %d calls, want integrated by a second call", got, len(d.g.integrates))
	}
	// The push lands, then the coordinator dies before it records anything.
	head2 := d.request(d.worker(d.two), d.two, "two.txt", "two\n")
	in := d.integration()
	call := control.BranchCall{Task: d.two.ID, Request: d.pendingRequest(d.two).Request, ExpectedTip: in.Tip, Head: head2, Form: control.FormTask, Host: "devbox"}
	if err := d.c.Service.RecordBranchCall(d.plan.ID, call); err != nil {
		t.Fatal(err)
	}
	if got, err := remote.Integrate(d.g.inner, hostops.IntegrateRequest{Repo: "owner/demo", Remote: d.o.bare, Branch: in.Branch,
		ExpectedTip: in.Tip, Head: head2, Form: hostops.FormTask}); err != nil || got.Code != hostops.IntegrateDone {
		t.Fatalf("the landed push: %+v, %v", got, err)
	}
	d.restart()
	pass(t, d.c)
	if got := d.item(d.two.ID); got.Integrated == nil || got.Integrated.Commit != head2 || len(d.g.integrates) != 2 || d.integration().Call != nil {
		t.Fatalf("two %+v after %d calls, call %+v: want the landed push recorded without a call", got, len(d.g.integrates), d.integration().Call)
	}
}

// A branch gone from origin holds the plan's integrations and tells the
// operator once; found again at its recorded tip, they resume.
func TestAMissingBranchIsHeldAndNoticedOnce(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	in := d.integration()
	head := d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.o.git(d.o.bare, "update-ref", "-d", "refs/heads/"+in.Branch)
	for range 3 {
		pass(t, d.c)
	}
	if !d.integration().Missing || len(d.g.integrates) != 1 || d.item(d.one.ID).State != "in-review" {
		t.Fatalf("missing %v after %d integrate calls, one %s", d.integration().Missing, len(d.g.integrates), d.item(d.one.ID).State)
	}
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, "missing") {
		t.Fatalf("the operator was told %+v, want once", n)
	}
	d.o.set(in.Branch, in.Tip)
	pass(t, d.c)
	if got := d.item(d.one.ID); got.Integrated == nil || got.Integrated.Commit != head || d.integration().Missing {
		t.Fatalf("one %+v, missing %v: want the found branch to resume", got, d.integration().Missing)
	}
}

// A branch moved where engine did not put it holds the plan, as a missing
// one does, and is never integrated past.
func TestABranchMovedOutsideEngineIsHeld(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	in := d.integration()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	foreign := d.o.change(in.Tip, "foreign.txt", "x\n", "elsewhere")
	d.o.set(in.Branch, foreign)
	pass(t, d.c)
	pass(t, d.c)
	if got := d.integration(); got.Moved != foreign || got.Tip != in.Tip || d.o.tip(in.Branch) != foreign || len(d.g.integrates) != 1 {
		t.Fatalf("integration %+v, origin at %s, %d calls", got, d.o.tip(in.Branch), len(d.g.integrates))
	}
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, foreign) {
		t.Fatalf("the operator was told %+v, want once", n)
	}
}

// A branch of the plan's name already on origin, at a commit engine did not
// create it at, is never adopted: the plan's tasks wait, and the operator
// is told once. A recorded creation that landed before its reply was lost
// is the plan's.
func TestACollisionIsNeverAdoptedButAnInterruptedCreationIs(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	pass(t, d.c)
	branch := d.integration().Branch
	foreign := d.o.change(d.o.main, "foreign.txt", "x\n", branch)
	for range 3 {
		pass(t, d.c)
	}
	if in := d.integration(); in.Base != "" || in.Call != nil || len(d.h.launches) != 0 || d.item(d.one.ID).Attempt != "" || d.o.tip(branch) != foreign {
		t.Fatalf("integration %+v, %d launches, origin at %s: want nothing adopted or dispatched", in, len(d.h.launches), d.o.tip(branch))
	}
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, "never adopts") {
		t.Fatalf("the operator was told %+v, want once", n)
	}
	// A creation recorded at main whose push landed, its reply lost.
	d.o.git(d.o.bare, "update-ref", "-d", "refs/heads/"+branch)
	if err := d.c.Service.RecordBranchCall(d.plan.ID, control.BranchCall{Base: d.o.main, Host: "devbox"}); err != nil {
		t.Fatal(err)
	}
	d.o.set(branch, d.o.main)
	d.started()
	if in := d.integration(); in.Base != d.o.main || in.Tip != d.o.main || in.Call != nil || d.g.creates != 1 {
		t.Fatalf("integration %+v after %d creations, want the interrupted creation adopted", in, d.g.creates)
	}
}

// A recorded creation whose branch is now elsewhere is a collision: the
// call is cleared, whichever host recorded it, and nothing adopted.
func TestARecordedCreationFoundElsewhereIsACollision(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	pass(t, d.c)
	branch := d.integration().Branch
	// Recorded by a coordinator on another host.
	if err := d.c.Service.RecordBranchCall(d.plan.ID, control.BranchCall{Base: d.o.main, Host: "old-coordinator"}); err != nil {
		t.Fatal(err)
	}
	d.o.change(d.o.main, "foreign.txt", "x\n", branch)
	pass(t, d.c)
	if in := d.integration(); in.Base != "" || in.Call != nil || len(d.h.launches) != 0 {
		t.Fatalf("integration %+v, %d launches", in, len(d.h.launches))
	}
	pass(t, d.c)
	wantStuck(t, d.c, "while the name is taken", d.plan.ID+"/branch")
	since := stuckNow(t, d.c)[0].Since
	d.g.unread = true
	later(d.c, time.Minute)
	pass(t, d.c)
	wantStuck(t, d.c, "while the branch is not read", d.plan.ID+"/branch")
	d.g.unread = false
	pass(t, d.c)
	if got := stuckNow(t, d.c); len(got) != 1 || !got[0].Since.Equal(since) {
		t.Errorf("read again: %+v, want it since %s", got, since)
	}
}

// A candidate the host refuses for its shape ends its request, telling its
// executor why; the branch stays where it was.
func TestAnInvalidCandidateIsRefused(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	in := d.integration()
	worker := d.worker(d.one)
	head := d.request(worker, d.one, "one.txt", "one\n")
	two := d.o.change(head, "more.txt", "more\n", "two-commits")
	ev := control.Evidence{Base: in.Tip, Head: two, Tree: d.o.git(d.o.work, "rev-parse", two+"^{tree}"), Scope: control.ScopeFocused,
		Runs: []control.GateRun{{Command: "make focused", Result: control.RunPassed}}, Verdict: "APPROVED", Text: "green",
		Started: d.c.now(), Ended: d.c.now()}
	if _, err := d.c.Service.Execute(worker, control.Request{Op: control.KindIntegrateRequest, ID: d.one.ID, Evidence: &ev, Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
	pass(t, d.c)
	u, ok := lastUpdate(t, d.c, d.one.ID, control.KindIntegrateRefused)
	if _, queued := entry(t, d.c, d.one.ID); !ok || queued || !strings.Contains(u.Body, "sole parent") || d.o.tip(in.Branch) != in.Tip || d.integration().Call != nil {
		t.Fatalf("refusal %q, queued %v, origin at %s", u.Body, queued, d.o.tip(in.Branch))
	}
	if !slices.Equal(d.kinds(d.one.ID)[2:], []string{control.KindIntegrateRefused}) {
		t.Errorf("updates %v", d.kinds(d.one.ID))
	}
}

// olderRead is a host whose plan-branch read predates the default branch's
// commit in its reply.
type olderRead struct{ *gitHost }

func (o olderRead) PlanBranch(r hostops.PlanBranchRequest) (hostops.Branched, error) {
	got, err := o.gitHost.PlanBranch(r)
	got.Default = ""
	return got, err
}

// A host whose read gives no default branch commit cannot verify a base:
// nothing is created, and the operator is told once to update it.
func TestAnOlderHostCreatesNoBranch(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.c.Client = func(hosts.Host) remote.Client { return olderRead{d.g} }
	for range 3 {
		pass(t, d.c)
	}
	if in := d.integration(); in.Base != "" || in.Call != nil || d.g.creates != 0 || len(d.h.launches) != 0 {
		t.Fatalf("integration %+v after %d creations, %d launches", in, d.g.creates, len(d.h.launches))
	}
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, "engine setup --host devbox") {
		t.Fatalf("the operator was told %+v, want once", n)
	}
}
