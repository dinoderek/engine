package control

import (
	"testing"
	"time"
)

// at is a time on 2026-12-01, UTC, at hh:mm.
func at(hh, mm int) time.Time { return time.Date(2026, 12, 1, hh, mm, 0, 0, time.UTC) }

// metricRound is a round of model, from its span's start to its
// submission, with findings.
func metricRound(model, reason, verdict string, span [2]time.Time, findings ...Finding) ReviewRound {
	return ReviewRound{Model: model, Reason: reason, Verdict: verdict, Started: span[0], Finished: span[1],
		FindingsState: FindingsParsed, Findings: findings}
}

func unparsedRound(model, reason, verdict string, span [2]time.Time) ReviewRound {
	r := metricRound(model, reason, verdict, span)
	r.FindingsState = FindingsUnparsed
	return r
}

// finding is a finding of class, disposed as disposition (none when empty),
// first raised by earlier when set.
func finding(class, disposition, earlier string) Finding {
	f := Finding{BlockFinding: BlockFinding{Classification: class}}
	if disposition != "" {
		f.Disposition = &FindingDisposition{Disposition: disposition, Reason: "why", Earlier: earlier}
	}
	return f
}

// metricFixture is five tasks whose totals the tests count by hand:
//
//   - t1 (r1, p1, model m1): changes requested twice, then approved; merged
//     an hour after approval; one disputed must-fix, no escalation.
//   - t2 (r1, p2, model m2): approved at once, then a gate-fix round whose
//     block is unparsed; merged with uncovered commits; one escalation.
//   - t3 (r2, p3, model m1): one unparsed round requesting changes.
//   - t4 (r2, p3): no rounds; one delivery without a review, one pending.
//   - t5 (r2, p3): no records at all.
func metricFixture() []TaskReviews {
	return []TaskReviews{
		{Task: "t1", Repo: "r1", Plan: "p1", Rounds: []ReviewRound{
			metricRound("m1", "initial", VerdictChangesRequested, [2]time.Time{at(10, 0), at(10, 10)},
				finding(FindingMustFix, "implemented", ""), finding(FindingOptional, "deferred", "")),
			metricRound("m1", "after-changes", VerdictChangesRequested, [2]time.Time{at(11, 0), at(11, 20)},
				finding(FindingMustFix, "disputed", "v1.1"), finding(FindingOptional, "", "")),
			metricRound("m1", "after-changes", VerdictApproved, [2]time.Time{at(12, 0), at(12, 5)}, finding(FindingOptional, "implemented", "")),
		}, Audits: []ReviewAudit{{At: at(13, 5), Status: AuditCovered}}},
		{Task: "t2", Repo: "r1", Plan: "p2", Rounds: []ReviewRound{
			metricRound("m2", "initial", VerdictApproved, [2]time.Time{at(9, 0), at(9, 30)}, finding(FindingOptional, "declined", "")),
			unparsedRound("m2", "gate-fix", VerdictApproved, [2]time.Time{at(10, 0), at(10, 10)}),
		}, Audits: []ReviewAudit{{At: at(11, 0), Status: AuditUncovered}}, Escalations: []time.Time{at(9, 40)}},
		{Task: "t3", Repo: "r2", Plan: "p3", Rounds: []ReviewRound{
			unparsedRound("m1", "initial", VerdictChangesRequested, [2]time.Time{at(8, 0), at(8, 20)}),
		}},
		{Task: "t4", Repo: "r2", Plan: "p3", Audits: []ReviewAudit{
			{At: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), Status: AuditNoReview},
			{At: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), Status: AuditPending},
		}},
		{Task: "t5", Repo: "r2", Plan: "p3"},
	}
}

func TestReviewMetricsOverTheFixtureMatchTheHandCount(t *testing.T) {
	t.Parallel()
	got := ComputeReviewMetrics(metricFixture(), ReviewFilter{})
	want := ReviewMetrics{
		Tasks: 3, Rounds: 6, UnparsedRounds: 2,
		RoundsPerTask:      Stat{N: 3, Total: 6, Mean: 2, Median: 2},
		FirstRoundApproved: 1, ApprovedWithinTwo: 1, ThreePlusRounds: 1,
		// t1: 600+1200+300; t2: 1800+600; t3: 1200.
		ReviewSeconds: Stat{N: 3, Total: 5700, Mean: 1900, Median: 2100},
		// t1: 12:05 to 13:05; t2: 09:30 to 11:00.
		ApprovalToDeliverySeconds: Stat{N: 2, Total: 9000, Mean: 4500, Median: 4500},
		// Four parsed rounds: t1's three and t2's first.
		MustFix: 2, Optional: 4, MustFixPerRound: 0.5, OptionalPerRound: 1,
		// t1's second-round optional and third-round optional; its
		// second-round must-fix names an earlier finding.
		LaterFindings:        2,
		OptionalDispositions: map[string]int{"deferred": 1, "none": 1, "implemented": 1, "declined": 1},
		ReviewsAfterApproval: 1, AfterApprovalReasons: map[string]int{"gate-fix": 1},
		// t2's declined finding has t2's escalation; t1's disputed has none.
		Escalations: 1, Unescalated: 1,
		Audits: AuditCounts{Covered: 1, Uncovered: 1, NoReview: 1, Unsettled: 1},
	}
	if Encode(got) != Encode(want) {
		t.Fatalf("metrics\n got %s\nwant %s", Encode(got), Encode(want))
	}
}

func TestReviewMetricsFilterTasksAndRounds(t *testing.T) {
	t.Parallel()
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	for name, c := range map[string]struct {
		f                              ReviewFilter
		tasks, rounds, audits, unparsd int
	}{
		"model m1":                 {ReviewFilter{Model: "m1"}, 2, 4, 1, 1},
		"model m2":                 {ReviewFilter{Model: "m2"}, 1, 2, 1, 1},
		"an unknown model":         {ReviewFilter{Model: "m9"}, 0, 0, 0, 0},
		"repo r2":                  {ReviewFilter{Repo: "r2"}, 1, 1, 2, 1},
		"plan p1":                  {ReviewFilter{Plan: "p1"}, 1, 3, 1, 0},
		"task t2":                  {ReviewFilter{Task: "t2"}, 1, 2, 1, 1},
		"a task with no records":   {ReviewFilter{Task: "t5"}, 0, 0, 0, 0},
		"since the 5th":            {ReviewFilter{Since: day(5)}, 0, 0, 2, 0},
		"until 09:00":              {ReviewFilter{Until: at(9, 0)}, 1, 1, 0, 1},
		"since t2's start":         {ReviewFilter{Since: at(9, 30)}, 2, 5, 4, 1},
		"until t2's start":         {ReviewFilter{Until: at(9, 30)}, 1, 1, 0, 1},
		"a day, a repo and models": {ReviewFilter{Repo: "r1", Since: day(1), Until: day(2), Model: "m2"}, 1, 2, 1, 1},
	} {
		m := ComputeReviewMetrics(metricFixture(), c.f)
		a := m.Audits
		if m.Tasks != c.tasks || m.Rounds != c.rounds || a.Covered+a.Uncovered+a.NoReview+a.NoApproval+a.Unsettled != c.audits ||
			m.UnparsedRounds != c.unparsd || m.Filter != c.f {
			t.Errorf("%s: %s", name, Encode(m))
		}
	}
}

func TestReviewMetricsOfEdgeCases(t *testing.T) {
	t.Parallel()
	// No records: every count zero, never a division by zero.
	none := ComputeReviewMetrics(nil, ReviewFilter{})
	if Encode(none) != Encode(ReviewMetrics{OptionalDispositions: map[string]int{}, AfterApprovalReasons: map[string]int{}}) {
		t.Fatalf("no records: %s", Encode(none))
	}
	// Only unparsed rounds: rounds counted, findings per round zero.
	only := ComputeReviewMetrics(metricFixture(), ReviewFilter{Task: "t3"})
	if only.Tasks != 1 || only.UnparsedRounds != 1 || only.MustFixPerRound != 0 || only.FirstRoundApproved != 0 ||
		only.ApprovalToDeliverySeconds.N != 0 || only.ReviewSeconds.Total != 1200 {
		t.Fatalf("a task with only a non-approved, unparsed round: %s", Encode(only))
	}
	// A start after the submission counts no time; an approval delivered
	// only before it counts no delivery.
	odd := TaskReviews{Task: "t9", Rounds: []ReviewRound{metricRound("m", "initial", VerdictApproved, [2]time.Time{at(10, 0), at(9, 0)})},
		Audits: []ReviewAudit{{At: at(8, 0), Status: AuditCovered}}}
	if m := ComputeReviewMetrics([]TaskReviews{odd}, ReviewFilter{}); m.ReviewSeconds.Total != 0 || m.ApprovalToDeliverySeconds.N != 0 {
		t.Fatalf("odd times: %s", Encode(m))
	}
}

func TestStatTakesTheMiddleOrTheMeanOfTheTwoMiddles(t *testing.T) {
	t.Parallel()
	if s := stat([]float64{5, 1, 3}); s.Median != 3 || s.Mean != 3 || s.Total != 9 {
		t.Fatalf("odd count: %+v", s)
	}
	if s := stat([]float64{4, 1, 10, 2}); s.Median != 3 || s.Mean != 4.25 {
		t.Fatalf("even count: %+v", s)
	}
}
