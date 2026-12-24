package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
)

// An integrate call that keeps failing with no known outcome is settled by
// a read each pass and made again, up to reconcile.GhFailures times; then
// its request is refused, its executor and the operator told why.
func TestAnIntegrateCallThatKeepsFailingIsRefused(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.failing = true
	for range reconcile.GhFailures + 1 {
		pass(t, d.c)
	}
	d.g.failing = false
	u, ok := lastUpdate(t, d.c, d.one.ID, control.KindIntegrateRefused)
	if _, queued := entry(t, d.c, d.one.ID); !ok || queued || !strings.Contains(u.Body, "no known outcome") || len(d.g.integrates) != reconcile.GhFailures {
		t.Fatalf("refusal %q, queued %v, after %d calls", u.Body, queued, len(d.g.integrates))
	}
	if n := operatorNotices(t, d.c, d.one.ID); len(n) != 1 || !strings.Contains(n[0].Body, "engine setup") {
		t.Fatalf("the operator was told %+v", n)
	}
	if in := d.integration(); in.Call != nil || in.Tip != d.o.main || !in.FailSince.IsZero() {
		t.Fatalf("integration %+v: want the call settled and the failures ended by the reads", in)
	}
}

// Branch reads that keep failing hold the plan's tasks, and tell the
// operator once they have failed for reconcile.HostWait; a read that
// answers ends the spell.
func TestBranchReadsThatKeepFailingAreNoticed(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	pass(t, d.c)
	d.g.unread = true
	pass(t, d.c)
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 0 || d.integration().FailSince.IsZero() {
		t.Fatalf("told %+v at once; failing since %v", n, d.integration().FailSince)
	}
	wantStuck(t, d.c, "before HostWait")
	later(d.c, reconcile.HostWait)
	pass(t, d.c)
	pass(t, d.c)
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, "fatal: could not read") || len(d.h.launches) != 0 {
		t.Fatalf("the operator was told %+v; %d launches", n, len(d.h.launches))
	}
	wantStuck(t, d.c, "after HostWait", d.plan.ID+"/blocked")
	d.g.unread = false
	d.started()
	if in := d.integration(); !in.FailSince.IsZero() || in.Tip != d.o.main {
		t.Fatalf("integration %+v", in)
	}
	wantStuck(t, d.c, "once a read answers")
}

// A host refusing an integrate call changed nothing: the operator is told
// once, the request stays queued, and nothing is recorded as its outcome.
func TestAnIntegrateRefusalIsTheOperators(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.refusing = "origin owner/demo is not cloned here; pass --remote to clone it"
	pass(t, d.c)
	pass(t, d.c)
	if e, queued := entry(t, d.c, d.one.ID); !queued || e.Phase != control.QueueWaiting || d.integration().Call != nil {
		t.Fatalf("entry %+v queued %v, call %+v", e, queued, d.integration().Call)
	}
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 1 || !strings.Contains(n[0].Body, "--remote") {
		t.Fatalf("the operator was told %+v", n)
	}
	if _, refused := lastUpdate(t, d.c, d.one.ID, control.KindIntegrateRefused); refused {
		t.Fatal("the executor was refused a request it cannot fix")
	}
	wantStuck(t, d.c, "while the host refuses", d.plan.ID+"/blocked")
	d.g.refusing = ""
	pass(t, d.c)
	wantStuck(t, d.c, "once it does not")
	if d.item(d.one.ID).Integrated == nil {
		t.Fatal("not integrated once the host stopped refusing")
	}
}

// A creation that landed before its reply was lost is still the plan's
// after the default branch is rewritten past its base.
func TestALandedCreationSurvivesARewrittenDefaultBranch(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	pass(t, d.c)
	branch := d.integration().Branch
	if err := d.c.Service.RecordBranchCall(d.plan.ID, control.BranchCall{Base: d.o.main, Host: "devbox"}); err != nil {
		t.Fatal(err)
	}
	d.o.set(branch, d.o.main)
	tree := d.o.git(d.o.work, "rev-parse", d.o.main+"^{tree}")
	rewritten := d.o.git(d.o.work, "commit-tree", tree, "-m", "rewritten")
	d.o.git(d.o.work, "push", "--quiet", "--force", d.o.bare, rewritten+":refs/heads/main")
	d.started()
	if in := d.integration(); in.Base != d.o.main || in.Tip != d.o.main || in.Call != nil {
		t.Fatalf("integration %+v: want the landed creation adopted", in)
	}
	if n := operatorNotices(t, d.c, d.plan.ID); len(n) != 0 {
		t.Fatalf("told %+v", n)
	}
}

// A reply the coordinator cannot read is an unknown outcome: settled by a
// read and counted, so the request is refused past the bound.
func TestAnUnreadableIntegrateReplyIsCounted(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.reply = "queued-elsewhere"
	for range reconcile.GhFailures + 1 {
		pass(t, d.c)
	}
	u, ok := lastUpdate(t, d.c, d.one.ID, control.KindIntegrateRefused)
	if !ok || !strings.Contains(u.Body, "queued-elsewhere") || len(d.g.integrates) != reconcile.GhFailures {
		t.Fatalf("refusal %q after %d calls", u.Body, len(d.g.integrates))
	}
}

// A request replacing one whose calls failed counts afresh. (A call the
// host answers resetting the count is proved in package control.)
func TestANewRequestCountsFailuresAfresh(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	worker := d.worker(d.one)
	d.request(worker, d.one, "one.txt", "one\n")
	d.g.failing = true
	for range reconcile.GhFailures - 1 {
		pass(t, d.c)
	}
	if e, _ := entry(t, d.c, d.one.ID); e.Failures != reconcile.GhFailures-1 {
		t.Fatalf("entry %+v", e)
	}
	pass(t, d.c) // settles the last call
	d.g.failing = false
	d.request(worker, d.one, "one.txt", "one, again\n")
	if e, _ := entry(t, d.c, d.one.ID); e.Failures != 0 || !e.FailSince.IsZero() {
		t.Fatalf("the new request inherited %+v", e)
	}
	d.g.refusing = "a setup refusal"
	pass(t, d.c)
	d.g.refusing = ""
	pass(t, d.c)
	if d.item(d.one.ID).Integrated == nil {
		t.Fatal("the new request was not integrated")
	}
}

// An unreachable task host keeps the call, counts nothing on the entry,
// and leaves the operator to the fleet's unreachable-host question; once
// it is back, the call is settled and the request integrated.
func TestAnUnreachableTaskHostKeepsTheCall(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.g.unreachable = true
	for range reconcile.GhFailures + 1 {
		pass(t, d.c)
	}
	if e, queued := entry(t, d.c, d.one.ID); !queued || e.Failures != 0 {
		t.Fatalf("entry %+v queued %v", e, queued)
	}
	d.g.unreachable = false
	pass(t, d.c)
	pass(t, d.c)
	if d.item(d.one.ID).Integrated == nil || d.integration().Call != nil {
		t.Fatalf("not integrated once reachable: %+v", d.integration())
	}
}

// A task whose host left hosts.toml leaves the queue, telling the
// operator.
func TestATaskWhoseHostLeftIsRefused(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.started()
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	cfg := *d.c.Config
	cfg.Hosts = map[string]hosts.Host{}
	if err := d.c.integration(d.plan.ID, &cfg, d.c.Host); err != nil {
		t.Fatal(err)
	}
	u, ok := lastUpdate(t, d.c, d.one.ID, control.KindIntegrateRefused)
	if !ok || !strings.Contains(u.Body, "not in hosts.toml") || len(d.g.integrates) != 0 {
		t.Fatalf("refusal %q after %d calls", u.Body, len(d.g.integrates))
	}
}
