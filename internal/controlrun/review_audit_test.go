package controlrun

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

type auditMerger struct {
	*merger
	audit *cannedAudit
}

type planAuditor struct {
	*gitHost
	audit *cannedAudit
}

type cannedAudit struct {
	calls []hostops.ReviewAuditRequest
	fail  bool
}

func (m auditMerger) ReviewAudit(r hostops.ReviewAuditRequest) (hostops.ReviewAuditReply, error) {
	return m.audit.run(r)
}

func (m planAuditor) ReviewAudit(r hostops.ReviewAuditRequest) (hostops.ReviewAuditReply, error) {
	return m.audit.run(r)
}

func (a *cannedAudit) run(r hostops.ReviewAuditRequest) (hostops.ReviewAuditReply, error) {
	a.calls = append(a.calls, r)
	if a.fail {
		return hostops.ReviewAuditReply{}, errors.New("git unreachable")
	}
	if r.Head == "" {
		r.Head, r.Landed = reviewedHead, strings.Repeat("f", 40)
	}
	return hostops.ReviewAuditReply{Head: r.Head, Landed: r.Landed, Commits: []string{r.Head}}, nil
}

func auditOf(t *testing.T, c *Coordinator, task string) control.ReviewAudit {
	t.Helper()
	var out []control.ReviewAudit
	if err := c.Service.Store.Read(t.Context(), func(tx *control.Tx) error {
		out = tx.ReviewAuditsOf(task)
		return tx.Err()
	}); err != nil || len(out) != 1 {
		t.Fatalf("audits for %s: %+v, %v", task, out, err)
	}
	return out[0]
}

func saveAuditReview(t *testing.T, c *Coordinator, task string) string {
	t.Helper()
	head := strings.Repeat("a", 40)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task)
		tx.PutReview(control.ReviewRound{ID: tx.NextID("v"), Repo: item.Repo, Plan: item.Plan, Task: task,
			Attempt: item.Attempt, Round: 1, Reason: "initial", Head: head, Verdict: "APPROVED"})
		return tx.Err()
	})
	return head
}

func TestTaskMergeSurvivesAFailedAuditAndRetriesOnceDue(t *testing.T) {
	c, m, task, _ := requested(t, reply(hostops.CodeMerged, "merged at "+reviewedHead))
	reviewed := saveAuditReview(t, c, task.ID)
	fake := &cannedAudit{fail: true}
	c.Client = func(hosts.Host) remote.Client { return auditMerger{merger: m, audit: fake} }
	now := c.now()
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	c.ReviewAudits(t.Context())
	a := auditOf(t, c, task.ID)
	if a.Status != control.AuditFailed || a.Outcome != control.AuditMerged || a.Failure == "" || a.ValidatedHead != reviewedHead || a.Failures != 1 {
		t.Fatalf("failed audit: %+v", a)
	}
	st, err := snapshotOf(c.Service.Store)
	if err != nil || st.Items[task.ID].State != "done" || len(m.requests) != 1 {
		t.Fatalf("merge did not complete: %v, %+v, %v", err, st.Items[task.ID], m.requests)
	}
	c.ReviewAudits(t.Context())
	if len(fake.calls) != 1 {
		t.Fatalf("retried before due: %v", fake.calls)
	}
	fake.fail, now = false, a.Due
	c.ReviewAudits(t.Context())
	c.ReviewAudits(t.Context())
	a = auditOf(t, c, task.ID)
	if a.Status != control.AuditUncovered || a.DeliveredHead != reviewedHead || a.LandedCommit == a.DeliveredHead ||
		len(fake.calls) != 2 || fake.calls[1].Reviewed != reviewed || fake.calls[1].PR != control.PRNumber(reviewedPR) {
		t.Fatalf("retried audit: %+v, calls %+v", a, fake.calls)
	}
	ev := storedEvents(t, c, task.ID)
	for _, id := range []string{control.SourceReviewAudit + ":" + strconv.Itoa(a.Request), control.SourceReviewAudit + ":" + strconv.Itoa(a.Request) + "/failed/1"} {
		if !slices.Contains(ev, id) {
			t.Errorf("event %s missing from %v", id, ev)
		}
	}
}

func TestPlanIntegrationAndFinalDeliveryRecordDistinctAudits(t *testing.T) {
	d := newDelivery(t, false)
	fake := &cannedAudit{}
	d.c.Client = func(hosts.Host) remote.Client { return planAuditor{gitHost: d.g, audit: fake} }
	reviewed := saveAuditReview(t, d.c, d.one.ID)
	tip, commits := d.integrateAll()
	d.c.ReviewAudits(t.Context())
	first := auditOf(t, d.c, d.one.ID)
	if first.Outcome != control.AuditIntegrated || first.Status != control.AuditUncovered ||
		first.ValidatedHead != commits[d.one.ID] || first.DeliveredHead != first.ValidatedHead || first.LandedCommit != first.DeliveredHead {
		t.Fatalf("integration audit: %+v", first)
	}
	w := d.worker(d.acc)
	d.takeTurn(w)
	saveAuditReview(t, d.c, d.acc.ID)
	req := d.deliver(w, gate)
	pass(t, d.c)
	d.c.ReviewAudits(t.Context())
	d.c.ReviewAudits(t.Context())
	a := auditOf(t, d.c, d.acc.ID)
	if a.Outcome != control.AuditDelivered || a.Status != control.AuditUncovered || a.Request != req.ID ||
		a.ValidatedHead != tip || a.DeliveredHead != tip || a.LandedCommit != d.o.tip("main") {
		t.Fatalf("final audit: %+v", a)
	}
	if len(fake.calls) != 2 || fake.calls[0].Base != d.o.main || fake.calls[0].Reviewed != reviewed ||
		fake.calls[1].PR != finalPRNumber || fake.calls[1].Landed != a.LandedCommit {
		t.Fatalf("host requests: %+v", fake.calls)
	}
	testAuditReopens(t, d, a)
}

func testAuditReopens(t *testing.T, d *delivery, a control.ReviewAudit) {
	t.Helper()
	if err := d.c.Service.RecordDelivered(a.Task, a.Request, a.DeliveredHead, a.LandedCommit); err != nil {
		t.Fatal(err)
	}
	if err := d.c.Service.Store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := control.Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	d.c.Service.Store = reopened
	pass(t, d.c)
	d.c.ReviewAudits(t.Context())
	got := auditOf(t, d.c, a.Task)
	if got.Status != a.Status || !slices.Equal(got.Commits, a.Commits) ||
		!slices.Contains(storedEvents(t, d.c, a.Task), control.SourceReviewAudit+":"+strconv.Itoa(a.Request)) {
		t.Fatalf("audit after reopen: %+v", got)
	}
}

type stalledAudit struct {
	*merger
	ctx     context.Context
	entered chan struct{}
}

func (m stalledAudit) ReviewAudit(hostops.ReviewAuditRequest) (hostops.ReviewAuditReply, error) {
	close(m.entered)
	<-m.ctx.Done()
	return hostops.ReviewAuditReply{}, m.ctx.Err()
}

func TestReconciliationContinuesDuringAStalledAudit(t *testing.T) {
	c, m, task, _ := requested(t, reply(hostops.CodeMerged, "merged at "+reviewedHead))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	worker := stalledAudit{merger: m, ctx: ctx, entered: make(chan struct{})}
	c.Client = func(hosts.Host) remote.Client { return worker }
	pass(t, c)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c.RunReviewAudits(ctx)
	}()
	t.Cleanup(func() { cancel(); <-stopped })
	select {
	case <-worker.entered:
	case <-ctx.Done():
		t.Fatal("audit worker did not call the host")
	}

	passed := make(chan error, 1)
	go func() { passed <- c.Pass(ctx) }()
	select {
	case err := <-passed:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("reconciliation waited for the audit host")
	}
	if a := auditOf(t, c, task.ID); a.Status != control.AuditPending {
		t.Fatalf("stalled audit already changed: %+v", a)
	}
	cancel()
	<-stopped
	if a := auditOf(t, c, task.ID); a.Status != control.AuditPending || a.Failures != 0 {
		t.Fatalf("shutdown changed the pending audit: %+v", a)
	}
}
