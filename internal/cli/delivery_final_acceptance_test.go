package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The final gate's failure path, end to end: the full gate fails on the
// tip, so the acceptance task cannot request the merge with it, releases
// the turn with the red evidence, repairs the tip as its own candidate and
// delivers it in one merge; nothing delivers it twice.
func TestAFailedFullGateIsRepairedAndDeliveredOnce(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	sc.bug = true
	sc.integrateTasks()
	sc.passes(2)
	s := sc.session(sc.acc)
	s.finalTurn()
	n := s.openFinal()
	red := sc.tip()
	if code, errOut := s.requestDelivery(n); code == 0 || !strings.Contains(errOut, "failed") {
		t.Fatalf("a request with a failed full gate: exit %d: %s", code, errOut)
	}
	s.must(append([]string{"task", "final-release", s.task, "--body", "The full gate is red: gate.fail.", "--head", red},
		s.evidence(sc.originAt("main"), red, control.ScopeFull, fullCommand)...)...)
	if acc := sc.get(sc.acc.ID); acc.State != "running" || control.Final(sc.get(sc.repo.ID)).Holder != nil || len(sc.github.merges) != 0 {
		t.Fatalf("after the release: acceptance %s, turn %+v, merges %v", acc.State, control.Final(sc.get(sc.repo.ID)).Holder, sc.github.merges)
	}
	s.h.git(s.worktree, "rm", "--quiet", "gate.fail")
	fix := s.candidate("reader/fix.txt", "Remove gate.fail")
	s.mustIntegrate(red, fix, control.ScopeFull, fullCommand)
	sc.pass()
	if sc.tip() != fix || sc.get(sc.acc.ID).State == "done" {
		t.Fatalf("the repair: tip %s, want %s; acceptance %s", sc.tip(), fix, sc.get(sc.acc.ID).State)
	}
	s.finalTurn()
	if code, errOut := s.requestDelivery(n); code != 0 {
		t.Fatalf("the repaired request: exit %d: %s", code, errOut)
	}
	sc.pass()
	sc.passes(2)
	if code, _ := s.requestDelivery(n); code == 0 {
		t.Fatal("a delivered plan took another final request")
	}
	sc.passes(2)
	plan := sc.get(sc.plan.ID)
	if len(sc.github.merges) != 1 || plan.State != "done" || plan.Delivered.Head != fix || len(sc.said(sc.plan.ID, control.KindDelivered)) != 1 {
		t.Fatalf("merges %v, plan %s delivered %+v, delivered updates %d", sc.github.merges, plan.State, plan.Delivered, len(sc.said(sc.plan.ID, control.KindDelivered)))
	}
	// Three full gates: the red one, the repair's and the final request's.
	if full := sc.progress().Validation.Full; full.Count != 3 || plan.Delivered.FullGates != 3 {
		t.Fatalf("full gates %+v, delivery's %d; want 3", full, plan.Delivered.FullGates)
	}
}

// The final PR merges only bound to what the plan recorded, end to end:
// each of a PR from another branch, into another base, missing integrated
// commits, with its required check red or missing, and a request whose
// review is of an older tip, is refused with nothing merged and the
// acceptance task back to repair; a PR whose head moved past the tip gets
// a merge turn. The bound PR then merges once.
func TestAFinalPRMergesOnlyBoundToThePlansGatedTip(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	sc.integrateTasks()
	sc.passes(2)
	s := sc.session(sc.acc)
	tip, branch := sc.tip(), sc.branch()
	older := sc.get(sc.b.ID).Integrated.Commit
	s.h.git(s.worktree, "push", "--quiet", "origin", tip+":refs/heads/elsewhere")
	for _, c := range []struct {
		name, reason string
		pr           ghPR
	}{
		{"wrong source", "not the plan's branch " + branch, ghPR{Branch: "elsewhere", Head: tip}},
		{"wrong base", "not the default branch main", ghPR{Branch: branch, Track: true, Base: "release"}},
		{"omitted commits", "lacks the plan's tip", ghPR{Branch: branch, Head: older}},
		{"red check", "required check test did not succeed", ghPR{Branch: branch, Track: true, Checks: []ghCheck{{Type: "CheckRun", Name: "test", Status: "COMPLETED", Conclusion: "FAILURE"}}}},
		{"missing check", "required check test has not run", ghPR{Branch: branch, Track: true, Checks: []ghCheck{{Type: "CheckRun", Name: "lint", Status: "COMPLETED", Conclusion: "SUCCESS"}}}},
	} {
		n := sc.openPR(c.pr)
		s.finalTurn()
		s.inReview(sc.github.url(n))
		if code, errOut := s.requestDelivery(n); code != 0 {
			t.Fatalf("%s: merge-ready: exit %d: %s", c.name, code, errOut)
		}
		sc.pass()
		refused := sc.said(sc.acc.ID, control.MergeRefused)
		if len(refused) == 0 || !strings.Contains(refused[len(refused)-1], c.reason) || sc.get(sc.acc.ID).State != "running" || len(sc.github.merges) != 0 {
			t.Fatalf("%s: refusals %q, acceptance %s, merges %v", c.name, refused, sc.get(sc.acc.ID).State, sc.github.merges)
		}
	}
	sc.outdatedReview(s, older)
	sc.movedHead(s, tip)
	n := sc.openPR(ghPR{Branch: branch, Track: true})
	s.finalTurn()
	s.inReview(sc.github.url(n))
	if code, errOut := s.requestDelivery(n); code != 0 {
		t.Fatalf("the bound PR: exit %d: %s", code, errOut)
	}
	sc.pass()
	if plan := sc.get(sc.plan.ID); len(sc.github.merges) != 1 || sc.github.merges[0] != n || plan.State != "done" {
		t.Fatalf("merges %v, plan %s; want PR %d's one merge", sc.github.merges, plan.State, n)
	}
}

// openPR opens a PR like pr, with a green test check unless it has checks.
func (sc *scenario) openPR(pr ghPR) int {
	g := sc.github
	n := g.open(pr.Branch, pr.Head, "Ship the reader", "Delivers the plan.")
	g.mu.Lock()
	p := g.prs[n]
	p.Track, p.Base, p.Checks = pr.Track, pr.Base, pr.Checks
	g.mu.Unlock()
	if pr.Checks == nil {
		g.check(n, "test", "SUCCESS", sc.clock.now())
	}
	return n
}

// outdatedReview has the acceptance task request the merge with review
// and evidence of an older tip: refused at the request.
func (sc *scenario) outdatedReview(s *planSession, older string) {
	t := sc.t
	t.Helper()
	n := sc.openPR(ghPR{Branch: sc.branch(), Track: true})
	s.finalTurn()
	s.inReview(sc.github.url(n))
	args := append([]string{"task", "merge-ready", s.task, "--pr", sc.github.url(n), "--head", older, "--method", "squash"},
		s.evidence(sc.originAt("main"), older, control.ScopeFull, fullCommand)...)
	if code, _, errOut := s.engine(args...); code == 0 || !strings.Contains(errOut, sc.tip()) {
		t.Fatalf("a request reviewed at %s: exit %d: %s", older, code, errOut)
	}
	s.must("task", "final-release", s.task, "--body", "The request named an older tip.")
}

// movedHead opens a PR whose head moved past the plan's tip: the merge is
// not made, and the acceptance task gets a merge turn to sync, gate and
// request again; it reworks instead.
func (sc *scenario) movedHead(s *planSession, tip string) {
	t := sc.t
	t.Helper()
	extra := s.candidate("reader/late.txt", "an unreviewed change")
	n := sc.openPR(ghPR{Branch: sc.branch(), Head: extra})
	s.finalTurn()
	s.inReview(sc.github.url(n))
	if code, errOut := s.requestDelivery(n); code != 0 {
		t.Fatalf("moved head: merge-ready: exit %d: %s", code, errOut)
	}
	sc.pass()
	if turns := sc.said(sc.acc.ID, control.MergeTurn); len(turns) != 1 || len(sc.github.merges) != 0 {
		t.Fatalf("a moved head: merge turns %q, merges %v", turns, sc.github.merges)
	}
	s.h.git(s.worktree, "reset", "--quiet", "--hard", tip)
	item := sc.get(sc.acc.ID)
	s.must("task", "state", s.task, "--version", fmt.Sprint(item.Version), "--state", "running")
	s.must("task", "final-release", s.task, "--body", "The PR's head moved; reworking.")
}
