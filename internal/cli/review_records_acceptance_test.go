package cli

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The acceptance tests of review records and the approval audit, end to
// end on the operations fleet (opsfleet_test.go), with the review rig in
// reviewrun_test.go.

// Every review round of a task is one structured record, as its reviewer
// submitted it with engine review submit: its repository, plan, task and
// attempt, which the kickoff names; its round, reason and reviewer; its
// start and finish, reviewed base and head, the whole report, verdict and
// findings. Each finding carries its classification, place, explanation and
// fix, and the disposition the executor gave it with engine review dispose,
// with the earlier round's finding that first raised it; each round names
// the round that followed it and why, and the task's delivery audit holds
// its final validated head and its outcome.
func TestEveryReviewRoundIsOneRecordWithItsFindingsDispositionsFollowUpAndOutcome(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	r := reviewAndMerge(f)
	attempt := f.attempts(r.task.ID)[0].ID
	if !contains(r.kickoff, "Execution: "+attempt+".", "Reviewer harness: claude.") {
		t.Errorf("the kickoff does not name the attempt %s and the reviewer harness: %s", attempt, r.kickoff)
	}
	got := f.records(r.task.ID)
	if len(got.Reviews) != 3 {
		t.Fatalf("%d rounds recorded; want 3: %+v", len(got.Reviews), got.Reviews)
	}
	follow := func(i int, reason string) *control.ReviewFollow {
		return &control.ReviewFollow{ID: got.Reviews[i].ID, Round: i + 1, Reason: reason}
	}
	for i, w := range []struct {
		reason, base, head, report, verdict string
		findings                            int
		next                                *control.ReviewFollow
	}{
		{"initial", r.base, r.first, changesRequested, "CHANGES_REQUESTED", 2, follow(1, "after-changes")},
		{"after-changes", r.base, r.fix, approvedWithOptional, "APPROVED", 1, follow(2, "ci-fix")},
		{"ci-fix", r.optional, r.ciFix, approvedScoped, "APPROVED", 0, nil},
	} {
		g := got.Reviews[i]
		identity := []string{g.Repo, g.Plan, g.Task, g.Attempt, g.Reason, g.Harness, g.Model, g.Effort, g.Base, g.Head, g.Verdict, g.FindingsState}
		want := []string{f.repo.ID, f.plan.ID, r.task.ID, attempt, w.reason, "claude", "opus", "high", w.base, w.head, w.verdict, control.FindingsParsed}
		if !slices.Equal(identity, want) || g.Round != i+1 || g.ID != r.rounds[i].ID {
			t.Errorf("round %d is %q; want %q", i+1, identity, want)
		}
		if !g.Started.Equal(r.rounds[i].Started) || g.Finished.Sub(g.Started) != 4*time.Minute {
			t.Errorf("round %d ran from %s to %s; want four minutes from its start", i+1, g.Started, g.Finished)
		}
		if g.Report != w.report || len(g.Findings) != w.findings || !reflect.DeepEqual(g.Next, w.next) {
			t.Errorf("round %d: report %q, %d findings, next %+v; want the report whole, %d findings, next %+v",
				i+1, g.Report, len(g.Findings), g.Next, w.findings, w.next)
		}
	}
	wantFindings(t, got.Reviews)
	wantOutcome(t, r, got.Audits, got.Reviews[1].ID)
	text := f.mustOperator("review", "list", r.task.ID)
	for _, want := range []string{"Round 1 " + got.Reviews[0].ID + " (initial): CHANGES_REQUESTED", "claude opus high",
		"deferred: The README is written last.", "Round 3 " + got.Reviews[2].ID + " (ci-fix): APPROVED", "covered"} {
		if !strings.Contains(text, want) {
			t.Errorf("engine review list lacks %q:\n%s", want, text)
		}
	}
}

// wantFindings fails unless the rounds' findings and dispositions are as
// the reviewers and the executor gave them.
func wantFindings(t *testing.T, rounds []control.ReviewRound) {
	t.Helper()
	one, two := rounds[0].ID, rounds[1].ID
	finding := func(id, review, class, file string, line int, explanation, fix string, d control.FindingDisposition) control.Finding {
		d.Finding = id
		return control.Finding{ID: id, Review: review, Task: rounds[0].Task, Disposition: &d, BlockFinding: control.BlockFinding{
			Classification: class, File: file, Line: line, Explanation: explanation, Fix: fix}}
	}
	want := []control.Finding{
		finding(one+".1", one, control.FindingMustFix, "flag.go", 1, "The flag has no test.", "Add a test of the flag.",
			control.FindingDisposition{Disposition: "implemented"}),
		finding(one+".2", one, control.FindingOptional, "README.md", 0, "The README does not name the flag.", "Name the flag in the README.",
			control.FindingDisposition{Disposition: "deferred", Reason: "The README is written last."}),
		finding(two+".1", two, control.FindingOptional, "README.md", 1, "The README still does not name the flag.", "Name the flag in the README.",
			control.FindingDisposition{Disposition: "implemented", Earlier: one + ".2"}),
	}
	if got := append(slices.Clone(rounds[0].Findings), rounds[1].Findings...); !reflect.DeepEqual(got, want) {
		t.Errorf("findings:\n%+v\nwant:\n%+v", got, want)
	}
	for i, d := range []*control.ReviewDisposition{rounds[0].Disposition, rounds[1].Disposition, rounds[2].Disposition} {
		if d == nil || d.Attempt != rounds[i].Attempt || d.At.IsZero() {
			t.Fatalf("round %d's disposition %+v; want it recorded with its execution and time", i+1, d)
		}
	}
	if rounds[0].Disposition.Attestation != nil {
		t.Errorf("the changes-requested round has an attestation: %+v", rounds[0].Disposition.Attestation)
	}
	if a := rounds[2].Disposition.Attestation; a == nil || len(a.Commits) != 0 {
		t.Errorf("the scoped round's attestation is %+v; want one with no later commits", a)
	}
}

// wantOutcome fails unless the task's one delivery audit holds its merge
// of the validated head, covered by the approved round's attestation.
func wantOutcome(t *testing.T, r *reviewedRun, audits []control.ReviewAudit, approved string) {
	t.Helper()
	main := r.f.github.originGit("rev-parse", "main")
	if len(audits) != 1 {
		t.Fatalf("%d delivery audits; want the merge's one: %+v", len(audits), audits)
	}
	a := audits[0]
	got := []string{a.Outcome, a.PR, a.ValidatedHead, a.DeliveredHead, a.LandedCommit, a.Review, a.ReviewedHead, a.Status}
	want := []string{"merged", r.f.github.url(r.pr), r.ciFix, r.ciFix, main, approved, r.fix, "covered"}
	if !slices.Equal(got, want) {
		t.Errorf("the audit is %q; want %q", got, want)
	}
	commits := []control.AuditCommit{{SHA: r.optional, Covers: control.CoveredFinding}, {SHA: r.ciFix, Covers: control.CoveredRound}}
	if !reflect.DeepEqual(a.Commits, commits) {
		t.Errorf("the audited commits are %+v; want %+v", a.Commits, commits)
	}
}

// Approval is audited, never enforced: in plan delivery, a candidate
// reviewed at its head integrates covered, one with no review record
// integrates flagged, one amended after its approval integrates with its
// commit uncovered, and the final delivery of a reviewed tip is covered;
// then a task-delivery merge of a head with a commit after its approval is
// flagged uncovered. Every request was served, and the metrics count each
// flag.
func TestDeliveredHeadsAreAuditedAndFlaggedWithoutBlockingAnyRequest(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	sc.passes(2)
	main := sc.originAt("main")
	sa, sb := sc.session(sc.a), sc.session(sc.b)
	ha := sa.candidate("schema/schema.txt", "Add the schema")
	approve(sa.opsSession, 1, "initial", main, ha)
	hb := sb.candidate("parser/parser.txt", "Add the parser")
	sa.mustIntegrate(main, ha, control.ScopeFocused, focusedCommand)
	sb.mustIntegrate(main, hb, control.ScopeFocused, focusedCommand)
	sc.pass()
	hb2 := sb.refresh(ha)
	sb.mustIntegrate(ha, hb2, control.ScopeFocused, focusedCommand)
	sa.integrated()
	sc.pass()
	sb.integrated()
	sc.passes(2)
	hc := sc.amendedAfterApproval()
	tip := sc.tip()
	acc := sc.session(sc.acc)
	approve(acc.opsSession, 1, "initial", sc.originAt("main"), tip)
	acc.finalTurn()
	n := acc.openFinal()
	if code, errOut := acc.requestDelivery(n); code != 0 {
		t.Fatalf("the final request: exit %d: %s", code, errOut)
	}
	sc.passes(3)
	later := sc.mergedAfterApproval()
	sc.audit()
	if plan := sc.get(sc.plan.ID); plan.State != "done" || plan.Delivered == nil {
		t.Fatalf("the plan is %s, delivered %+v; want every request served\n%s", plan.State, plan.Delivered, sc.logs)
	}
	for _, c := range []struct {
		task                    control.Item
		outcome, head, status   string
		uncovered, flaggedEvent string
	}{
		{sc.a, "integrated", ha, "covered", "", ""},
		{sc.b, "integrated", hb2, "no-review", "", "no-review"},
		{sc.c, "integrated", hc, "uncovered", hc, "uncovered"},
		{sc.acc, "delivered", tip, "covered", "", ""},
		{sc.later, "merged", later, "uncovered", later, "uncovered"},
	} {
		audits := sc.records(c.task.ID).Audits
		if sc.get(c.task.ID).State != "done" || len(audits) != 1 {
			t.Fatalf("%s is %s with audits %+v; want it done with one", c.task.ID, sc.get(c.task.ID).State, audits)
		}
		a := audits[0]
		if a.Outcome != c.outcome || a.DeliveredHead != c.head || a.ValidatedHead != c.head || a.Status != c.status {
			t.Errorf("%s's audit: %s %s (validated %s) %s; want %s %s %s", c.task.ID, a.Outcome, a.DeliveredHead, a.ValidatedHead, a.Status, c.outcome, c.head, c.status)
		}
		if c.uncovered != "" && !reflect.DeepEqual(a.Commits, []control.AuditCommit{{SHA: c.uncovered}}) {
			t.Errorf("%s's audited commits %+v; want %s uncovered", c.task.ID, a.Commits, c.uncovered)
		}
		if c.flaggedEvent != "" && !slices.ContainsFunc(sc.timeline(c.task.ID).Events, func(e control.TimelineEvent) bool {
			return e.Source == "review-audit" && strings.HasSuffix(e.Detail, ": "+c.flaggedEvent)
		}) {
			t.Errorf("%s's timeline does not flag its head %s", c.task.ID, c.flaggedEvent)
		}
	}
	var m control.ReviewMetrics
	sc.operatorJSON(&m, "review", "metrics", "--json")
	if got := m.Audits; got.Covered != 2 || got.Uncovered != 2 || got.NoReview != 1 || got.NoApproval != 0 || got.Unsettled != 0 {
		t.Errorf("the delivered heads counted %+v; want 2 covered, 2 uncovered, 1 with no review", got)
	}
}

// amendedAfterApproval has c, started from the tip, approved at its
// candidate, then amend it and integrate the amended candidate, which the
// coordinator accepts; it returns the amended candidate.
func (sc *scenario) amendedAfterApproval() string {
	t := sc.t
	t.Helper()
	s := sc.session(sc.c)
	start := s.headOf()
	approve(s.opsSession, 1, "initial", start, s.candidate("reader/reader.txt", "Add the reader"))
	writeFile(t, s.worktree+"/reader/late.txt", "an unreviewed change\n")
	s.h.git(s.worktree, "add", "reader/late.txt")
	s.h.git(s.worktree, "commit", "--quiet", "--amend", "--no-edit")
	s.h.git(s.worktree, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+s.branch)
	hc := s.headOf()
	s.mustIntegrate(start, hc, control.ScopeFocused, focusedCommand)
	sc.pass()
	if got := sc.get(sc.c.ID).Integrated; got == nil || got.Commit != hc {
		t.Fatalf("c's amended candidate was not integrated: %+v\n%s", got, sc.logs)
	}
	s.integrated()
	return hc
}

// mergedAfterApproval has the waiting plan's task, released by the
// delivery, approved at its first commit, then add one and merge it; it
// returns the merged head.
func (sc *scenario) mergedAfterApproval() string {
	t := sc.t
	t.Helper()
	idleAfterCleanup(sc.opsFleet, sc.opsFleet.session(sc.acc))
	s := runningSession(sc.opsFleet, sc.later)
	base := s.headOf()
	approve(s, 1, "initial", base, s.commit("docs.txt", "Document the reader"))
	head := s.commit("docs-more.txt", "Document more after the approval")
	n := s.review(head, "Document the reader", "Documents the reader.")
	sc.passes(2)
	if got := sc.github.pr(n).State; got != "MERGED" {
		t.Fatalf("the merge request of a head past its approval was not served: PR %s\n%s", got, sc.logs)
	}
	return head
}
