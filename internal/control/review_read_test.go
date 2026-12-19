package control

import (
	"context"
	"testing"
	"time"
)

// seededReviews is a store holding two tasks of one plan: the first with
// two rounds, a disposition, a `review`-class question and a covered
// delivery audit; the second with one approved round. It returns the
// service, both tasks, the first's execution and its question's time.
func seededReviews(t *testing.T) (Service, Item, Item, Actor, time.Time) {
	t.Helper()
	s, task, a, now := reviewing(t)
	first := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review
	call(t, s, a, Request{Op: "review-dispose", ID: first.ID, Disposition: &ReviewDisposition{Findings: []FindingDisposition{
		{Finding: first.ID + ".1", Disposition: "implemented"}, {Finding: first.ID + ".2", Disposition: "declined", Reason: "out of scope"}}}})
	*now = now.Add(time.Hour)
	call(t, s, a, submitted(task.ID, 2, sha('3'), fenced(VerdictApproved, "[]")))
	asked := *now
	call(t, s, a, Request{Op: "ask", ID: task.ID, Body: "Is the declined finding right?", Class: "review"})
	audit := reviewAuditRecord{ReviewAudit: ReviewAudit{Task: task.ID, Request: 1, At: now.Add(time.Hour), Status: AuditCovered}}
	if err := s.Store.Write(context.Background(), func(tx *Tx) error { tx.putReviewAudit(audit, true); return nil }); err != nil {
		t.Fatal(err)
	}
	var repo, plan Item
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { repo, plan = tx.item(task.Repo), tx.item(task.Plan); return nil }); err != nil {
		t.Fatal(err)
	}
	other, b, _ := inReview(t, s, repo, plan)
	*now = now.Add(time.Hour)
	call(t, s, b, submitted(other.ID, 1, reviewHead, fenced(VerdictApproved, "[]")))
	return s, task, other, a, asked
}

func TestTheMetricsReadMatchesTheModuleOverTheStore(t *testing.T) {
	t.Parallel()
	s, task, other, a, asked := seededReviews(t)
	got := call(t, s, op, Request{Op: "review-metrics"}).Metrics
	var tasks []TaskReviews
	for _, id := range []string{task.ID, other.ID} {
		read := call(t, s, op, Request{Op: "reviews", ID: id})
		tr := TaskReviews{Task: id, Repo: task.Repo, Plan: task.Plan, Rounds: read.Reviews, Audits: read.Audits}
		if id == task.ID {
			tr.Escalations = []time.Time{asked}
		}
		tasks = append(tasks, tr)
	}
	want := ComputeReviewMetrics(tasks, ReviewFilter{})
	if got == nil || Encode(*got) != Encode(want) {
		t.Fatalf("metrics read\n got %s\nwant %s", Encode(got), Encode(want))
	}
	// By hand: three rounds over two tasks, one approved at once; the
	// declined finding was escalated; one covered delivery an hour after
	// approval.
	if got.Tasks != 2 || got.Rounds != 3 || got.FirstRoundApproved != 1 || got.Escalations != 1 || got.Unescalated != 0 ||
		got.Audits.Covered != 1 || got.ApprovalToDeliverySeconds.Total != 3600 || got.OptionalDispositions["declined"] != 1 {
		t.Fatalf("metrics %s", Encode(got))
	}
	// Filters reach the module; a task's execution reads only what it may.
	if m := call(t, s, op, Request{Op: "review-metrics", Filter: &ReviewFilter{Task: other.ID}}).Metrics; m.Tasks != 1 || m.Rounds != 1 {
		t.Fatalf("by task: %s", Encode(m))
	}
	if m := call(t, s, op, Request{Op: "review-metrics", Filter: &ReviewFilter{Model: "model-z"}}).Metrics; m.Tasks != 0 {
		t.Fatalf("by an unused model: %s", Encode(m))
	}
	if m := call(t, s, a, Request{Op: "review-metrics"}).Metrics; m.Tasks != 1 || m.Rounds != 2 {
		t.Fatalf("an execution's read: %s", Encode(m))
	}
	reject(t, s, op, Request{Op: "get", ID: task.ID, Filter: &ReviewFilter{}}, 400)
}

func TestExportsPageTaskByTask(t *testing.T) {
	s, task, other, _, _ := seededReviews(t)
	all := call(t, s, op, Request{Op: "review-export"}).Export
	if len(all.Reviews) != 3 || all.Reviews[0].Task != task.ID || all.Reviews[2].Task != other.ID || all.Next != "" {
		t.Fatalf("one page: %s", Encode(all))
	}
	if len(all.Reviews[0].Findings) != 2 || all.Reviews[0].Findings[1].Disposition == nil || all.Reviews[0].Next == nil {
		t.Fatalf("an exported round lacks its findings, dispositions or next: %s", Encode(all.Reviews[0]))
	}
	defer func(n int) { exportPage = n }(exportPage)
	exportPage = 1
	first := call(t, s, op, Request{Op: "timeline-export"}).Export
	if first.Next != task.ID || len(first.Events) == 0 || first.Events[0].Task != task.ID {
		t.Fatalf("first page: %s", Encode(first))
	}
	second := call(t, s, op, Request{Op: "timeline-export", After: Number(first.Next)}).Export
	if second.Next != "" || len(second.Events) == 0 || second.Events[0].Task != other.ID {
		t.Fatalf("the last page: %s", Encode(second))
	}
	if last := call(t, s, op, Request{Op: "timeline-export", After: Number(other.ID)}).Export; last.Next != "" || len(last.Events) != 0 {
		t.Fatalf("past the last page: %s", Encode(last))
	}
	// A filter selects tasks before paging.
	only := call(t, s, op, Request{Op: "review-export", Filter: &ReviewFilter{Plan: task.Plan, Since: time.Date(2026, 11, 7, 10, 30, 0, 0, time.UTC)}}).Export
	if len(only.Reviews) != 1 || only.Reviews[0].Task != other.ID {
		t.Fatalf("since the second task's start: %s", Encode(only))
	}
}
