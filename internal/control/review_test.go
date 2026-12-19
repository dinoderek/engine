package control

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	reviewBase = "1111111111111111111111111111111111111111"
	reviewHead = "2222222222222222222222222222222222222222"
)

// twoFindings is a report requesting changes, with one must-fix and one
// optional finding.
var twoFindings = fenced(VerdictChangesRequested, `[
 {"classification": "must-fix", "file": "a.go", "line": 3, "explanation": "it panics", "fix": "check nil"},
 {"classification": "optional", "location": "PR body", "explanation": "terse", "fix": "say more"}]`)

// submitted is a review-submit of round n at head with the report.
func submitted(task string, round int, head, report string) Request {
	return Request{Op: "review-submit", ID: task, Review: &ReviewSubmission{Round: round, Reason: "initial", Harness: "harness-x",
		Model: "model-y", Effort: "high", Started: time.Date(2026, 11, 7, 8, 30, 0, 0, time.UTC), Base: reviewBase, Head: head, Report: report}}
}

// reviewing is a running task of a new plan and its execution, on a store
// whose clock the returned pointer sets.
func reviewing(t *testing.T) (Service, Item, Actor, *time.Time) {
	t.Helper()
	s := service(t)
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	task, a, _ := reviewed(t, s)
	return s, task, a, &now
}

func TestASubmittedRoundIsStoredWithItsFindings(t *testing.T) {
	t.Parallel()
	s, task, a, now := reviewing(t)
	got := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review
	want := ReviewRound{ID: got.ID, Repo: task.Repo, Plan: task.Plan, Task: task.ID, Attempt: a.Attempt, Round: 1, Reason: "initial",
		Harness: "harness-x", Model: "model-y", Effort: "high", Started: time.Date(2026, 11, 7, 8, 30, 0, 0, time.UTC), Finished: *now,
		Base: reviewBase, Head: reviewHead, Report: twoFindings, Verdict: VerdictChangesRequested, FindingsState: FindingsParsed}
	findings := got.Findings
	got.Findings = nil
	if !strings.HasPrefix(got.ID, "v") || Encode(*got) != Encode(want) {
		t.Fatalf("round\n got %s\nwant %s", Encode(*got), Encode(want))
	}
	if len(findings) != 2 || findings[0].ID != got.ID+".1" || findings[1].ID != got.ID+".2" ||
		findings[0].Classification != FindingMustFix || findings[1].Location != "PR body" || findings[1].Review != got.ID || findings[1].Task != task.ID {
		t.Fatalf("findings %s", Encode(findings))
	}
	read := call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews
	if len(read) != 1 || Encode(read[0].Findings) != Encode(findings) || read[0].Next != nil {
		t.Fatalf("read back %s", Encode(read))
	}
	// The task's own execution reads it too.
	if mine := call(t, s, a, Request{Op: "reviews", ID: task.ID}).Reviews; len(mine) != 1 {
		t.Fatalf("the execution reads %d rounds", len(mine))
	}
}

func TestARepeatedSubmitReturnsTheStoredRoundAtAnyAge(t *testing.T) {
	t.Parallel()
	s, task, a, now := reviewing(t)
	first := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review
	// A new request key, another report: the key's round, as stored.
	again := call(t, s, a, submitted(task.ID, 1, reviewHead, fenced(VerdictApproved, "[]"))).Review
	if Encode(again) != Encode(first) {
		t.Fatalf("resubmit\n got %s\nwant %s", Encode(again), Encode(first))
	}
	// Past the receipt window, the same request key is a new request, and
	// still finds the round.
	key := Secret()
	r := submitted(task.ID, 1, reviewHead, twoFindings)
	r.Key = key
	call(t, s, a, r)
	*now = now.Add(receiptRetention + time.Hour)
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "a write sweeps the receipts"})
	if late := call(t, s, a, r).Review; Encode(late) != Encode(first) {
		t.Fatalf("after the receipt window\n got %s\nwant %s", Encode(late), Encode(first))
	}
	if n := len(call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews); n != 1 {
		t.Fatalf("%d rounds after resubmits", n)
	}
	// Another head, round or attempt is another round.
	call(t, s, a, submitted(task.ID, 1, sha('3'), twoFindings))
	call(t, s, a, submitted(task.ID, 2, reviewHead, twoFindings))
	if n := len(call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews); n != 3 {
		t.Fatalf("%d rounds, want 3", n)
	}
}

func TestAnUnparsedRoundTakesOnlyItsFindingsFromAValidResubmit(t *testing.T) {
	t.Parallel()
	s, task, a, now := reviewing(t)
	broken := "Verdict: CHANGES_REQUESTED\n\nThe nil check is missing in a.go."
	first := call(t, s, a, submitted(task.ID, 1, reviewHead, broken)).Review
	if first.FindingsState != FindingsUnparsed || len(first.Findings) != 0 ||
		!strings.Contains(first.FindingsProblem, "no fenced engine-findings block") || !strings.Contains(first.FindingsProblem, "submit the round again") {
		t.Fatalf("unparsed round %s", Encode(first))
	}
	// A dispose waits for the findings.
	reject(t, s, a, disposed(first.ID, ReviewDisposition{}), 409)
	// Another bad block says what is wrong with it now.
	*now = now.Add(time.Minute)
	worse := call(t, s, a, submitted(task.ID, 1, reviewHead, fenced(VerdictChangesRequested, "[{"))).Review
	if worse.FindingsState != FindingsUnparsed || !strings.Contains(worse.FindingsProblem, "not a JSON array") || worse.Finished != first.Finished {
		t.Fatalf("second unparsed submit %s", Encode(worse))
	}
	// A valid block with another verdict is another review.
	reject(t, s, a, submitted(task.ID, 1, reviewHead, fenced(VerdictApproved, "[]")), 409)
	fixed := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review
	if fixed.FindingsState != FindingsParsed || fixed.FindingsProblem != "" || len(fixed.Findings) != 2 || fixed.Findings[0].ID != first.ID+".1" {
		t.Fatalf("fixed round %s", Encode(fixed))
	}
	if fixed.Report != broken || fixed.Finished != first.Finished || fixed.ID != first.ID {
		t.Fatalf("the resubmit changed more than the findings: %s", Encode(fixed))
	}
	// Now parsed, it no longer changes.
	if again := call(t, s, a, submitted(task.ID, 1, reviewHead, fenced(VerdictChangesRequested, "[]"))).Review; Encode(again) != Encode(fixed) {
		t.Fatalf("a parsed round changed: %s", Encode(again))
	}
}

func TestASubmitIsTheTasksOwnExecutionsAndComplete(t *testing.T) {
	t.Parallel()
	s, task, a, now := reviewing(t)
	other, b, _ := inReview(t, s, readTx(s).item(task.Repo), readTx(s).item(task.Plan))
	reject(t, s, op, submitted(task.ID, 1, reviewHead, twoFindings), 403)
	reject(t, s, b, submitted(task.ID, 1, reviewHead, twoFindings), 403)
	reject(t, s, a, submitted(other.ID, 1, reviewHead, twoFindings), 403)
	reject(t, s, a, submitted(task.Plan, 1, reviewHead, twoFindings), 403)
	bad := func(edit func(*ReviewSubmission)) Request {
		r := submitted(task.ID, 1, reviewHead, twoFindings)
		edit(r.Review)
		return r
	}
	for name, c := range map[string]struct {
		r      Request
		status int
	}{
		"another attempt":   {bad(func(r *ReviewSubmission) { r.Attempt = "a999" }), 403},
		"round 0":           {bad(func(r *ReviewSubmission) { r.Round = 0 }), 400},
		"unknown reason":    {bad(func(r *ReviewSubmission) { r.Reason = "again" }), 400},
		"no harness":        {bad(func(r *ReviewSubmission) { r.Harness = " " }), 400},
		"no model":          {bad(func(r *ReviewSubmission) { r.Model = "" }), 400},
		"no start":          {bad(func(r *ReviewSubmission) { r.Started = time.Time{} }), 400},
		"a future start":    {bad(func(r *ReviewSubmission) { r.Started = now.Add(reviewSkew + time.Second) }), 400},
		"short head":        {bad(func(r *ReviewSubmission) { r.Head = "2222222" }), 400},
		"uppercase base":    {bad(func(r *ReviewSubmission) { r.Base = strings.Repeat("A", 40) }), 400},
		"no verdict":        {bad(func(r *ReviewSubmission) { r.Report = "Fine by me.\n" }), 400},
		"too long a report": {bad(func(r *ReviewSubmission) { r.Report = twoFindings + strings.Repeat("x", maxReport) }), 400},
		"no submission":     {Request{Op: "review-submit", ID: task.ID}, 400},
		"another op's":      {Request{Op: "say", ID: task.ID, Body: "x", Review: &ReviewSubmission{}}, 400},
		"a disposition":     {Request{Op: "say", ID: task.ID, Body: "x", Disposition: &ReviewDisposition{}}, 400},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, a, c.r, c.status) })
	}
	// Within the skew, and with the attempt left to the credential, it is
	// stored.
	ok := bad(func(r *ReviewSubmission) { r.Started, r.Attempt = now.Add(reviewSkew), "" })
	if got := call(t, s, a, ok).Review; got.Attempt != a.Attempt {
		t.Fatalf("attempt %q, want %q", got.Attempt, a.Attempt)
	}
	// Reads are scoped like the task's own.
	reject(t, s, b, Request{Op: "reviews", ID: task.ID}, 403)
	reject(t, s, op, Request{Op: "reviews", ID: task.Plan}, 404)
	reject(t, s, op, Request{Op: "reviews", ID: "t999"}, 404)
}

func TestEachRoundShowsTheRoundThatFollowedIt(t *testing.T) {
	t.Parallel()
	s, task, a, _ := reviewing(t)
	call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings))
	second := submitted(task.ID, 2, sha('3'), fenced(VerdictApproved, "[]"))
	second.Review.Reason = "after-changes"
	call(t, s, a, second)
	rounds := call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews
	if len(rounds) != 2 || rounds[0].Round != 1 || rounds[1].Round != 2 || rounds[1].Next != nil ||
		rounds[0].Next == nil || *rounds[0].Next != (ReviewFollow{ID: rounds[1].ID, Round: 2, Reason: "after-changes"}) {
		t.Fatalf("rounds %s", Encode(rounds))
	}
}

func TestReviewRecordsSurviveReopenAndRetention(t *testing.T) {
	t.Parallel()
	s, task, a, now := reviewing(t)
	round := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review
	call(t, s, a, disposed(round.ID, ReviewDisposition{Findings: []FindingDisposition{
		{Finding: round.ID + ".1", Disposition: "implemented"}, {Finding: round.ID + ".2", Disposition: "declined", Reason: "out of scope"}}}))
	want := Encode(call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews)
	// A year of writes sweeps every receipt, never a review record.
	*now = now.Add(365 * 24 * time.Hour)
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "a year on"})
	edit(t, s.Store, func(tx *Tx) { tx.DeleteExpiredReceipts(now.Add(time.Hour), 1000) })
	path := s.Store.path
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := Service{Store: openAt(t, path), Now: s.Now}
	if got := Encode(call(t, reopened, op, Request{Op: "reviews", ID: task.ID}).Reviews); got != want {
		t.Fatalf("after a year and a reopen\n got %s\nwant %s", got, want)
	}
}

func TestADatabaseWithoutReviewOrTimelineTablesGainsThemAndKeepsItsRecords(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	s := Service{Store: openAt(t, path), Now: fixtureNow}
	task, a, _ := reviewed(t, s)
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "before the review tables"})
	want := mustSnapshot(t, s)
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	// A current database from before the review and timeline tables.
	rawSQL(t, path, "DROP TABLE reviews; DROP TABLE findings; DROP TABLE timeline; DROP TABLE timeline_due")
	s.Store = openAt(t, path)
	got := mustSnapshot(t, s)
	got.store, want.store = nil, nil
	if fingerprint(got) != fingerprint(want) {
		t.Fatalf("records changed on gaining the review tables\n got %s\nwant %s", Encode(got), Encode(want))
	}
	if rounds := call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews; len(rounds) != 0 {
		t.Fatalf("rounds before any submit: %s", Encode(rounds))
	}
	if round := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review; len(round.Findings) != 2 {
		t.Fatalf("a submit on the gained tables: %s", Encode(round))
	}
	if n := derive(t, s.Store, task.ID); n == 0 {
		t.Fatal("nothing derived onto the gained timeline table")
	}
}

// readTx is a read Tx on s's store outside any transaction.
func readTx(s Service) *Tx {
	return &Tx{ctx: context.Background(), q: s.Store.readers}
}

// A task's reviews read returns every report whole: the report limit keeps
// thirty full-length rounds within a response's limit.
func TestThirtyFullRoundsFitOneReviewsRead(t *testing.T) {
	t.Parallel()
	rounds := make([]ReviewRound, 30)
	for i := range rounds {
		rounds[i] = ReviewRound{ID: "v1", Task: "t1", Attempt: "a1", Base: reviewBase, Head: reviewHead,
			Report: "Verdict: APPROVED\n" + strings.Repeat("x", maxReport-18), Verdict: VerdictApproved, FindingsState: FindingsParsed}
	}
	if n := len(Encode(Response{Reviews: rounds})); n > maxBody {
		t.Fatalf("thirty full rounds encode to %d bytes, over %d", n, maxBody)
	}
}
