package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The acceptance tests of plan delivery, end to end on the scenario in
// delivery_fleet_test.go.

// The happy path: the repository opts in, a plan built before keeps task
// delivery and a plan overrides it; the plan's independent tasks build at
// once on two hosts, one in process and one over ssh, each on a focused
// gate, one refreshing on its sibling's tip and keeping its review; the
// dependent task starts from the tip; the acceptance task gates the
// unchanged tip fully once and delivers it through the plan's one PR in one
// pinned merge. A waiting plan and a direct dependant stay blocked through
// integration and start on delivery, then run task delivery's ordinary path
// to their own merges.
func TestAPlanIsDeliveredThroughOneBranchOnePROneFullGate(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	if got := []string{sc.show(sc.get(sc.plan.ID)).Delivery, sc.show(sc.waiter).Delivery, sc.show(sc.opsFleet.plan).Delivery}; !slices.Equal(got, []string{control.DeliveryPlan, control.DeliveryTask, control.DeliveryTask}) {
		t.Fatalf("delivery of the opted-in plan, the override and the plan made before: %q", got)
	}
	sc.integrateTasks()
	sc.wantBlockedConsumers("through integration")
	before := len(sc.github.prs)
	if before != 0 {
		t.Fatalf("%d PRs opened before the acceptance task: want none", before)
	}
	n := sc.deliver()
	sc.wantDelivered(n)
	sc.consumersMerge()
	p := sc.progress()
	// The seconds are what the sessions attested, which the fixture sets.
	t.Logf("counts: %d pull requests before the plan's own, %d full gates (%ds attested), %d focused gates (%ds attested), %d merges of the plan's pull request",
		before, p.Validation.Full.Count, p.Validation.Full.Seconds, p.Validation.Focused.Count, p.Validation.Focused.Seconds,
		len(slices.DeleteFunc(slices.Clone(sc.github.merges), func(m int) bool { return m != n })))
}

// integrateTasks has a and b build at once and integrate, b refreshing on
// a's tip, then c from the tip after them.
func (sc *scenario) integrateTasks() {
	t := sc.t
	t.Helper()
	sc.passes(2)
	in := sc.get(sc.plan.ID).Integration
	main := sc.originAt("main")
	if in == nil || in.Base != main || in.Tip != main || sc.originAt(in.Branch) != main {
		t.Fatalf("the plan's branch %+v; want it created on origin at main %s", in, main)
	}
	sa, sb := sc.session(sc.a), sc.session(sc.b)
	if hostsOf := []string{sa.h.name, sb.h.name}; !slices.Contains(hostsOf, "mac") || !slices.Contains(hostsOf, "box") {
		t.Fatalf("a and b run on %v; want one on each host", hostsOf)
	}
	ha := sa.candidate("schema/schema.txt", "Add the schema")
	hb := sb.candidate("parser/parser.txt", "Add the parser")
	sa.mustIntegrate(main, ha, control.ScopeFocused, focusedCommand)
	sb.mustIntegrate(main, hb, control.ScopeFocused, focusedCommand)
	sc.pass()
	if got := sc.get(sc.a.ID); got.State != "done" || got.Integrated == nil || got.Integrated.Commit != ha || sc.tip() != ha || sc.originAt(in.Branch) != ha {
		t.Fatalf("a %s integrated %+v; tip %s, origin %s; want %s", got.State, got.Integrated, sc.tip(), sc.originAt(in.Branch), ha)
	}
	if turns := sc.said(sc.b.ID, control.KindIntegrateTurn); len(turns) != 1 || !strings.Contains(turns[0], ha) {
		t.Fatalf("b's integrate turns %q; want one naming %s", turns, ha)
	}
	sc.stage("a integrated, b refreshing")
	hb2 := sb.refresh(ha)
	if code, out := sb.revalidate(hb, ha); code != 0 || !strings.Contains(out, "Review of "+hb+" retained") || !strings.Contains(out, "Focused gate passed") {
		t.Fatalf("revalidate: exit %d: %s", code, out)
	}
	sb.mustIntegrate(ha, hb2, control.ScopeFocused, focusedCommand)
	sa.integrated()
	sc.pass()
	if sc.tip() != hb2 || sc.originAt(in.Branch) != hb2 || sc.get(sc.b.ID).Integrated.Commit != hb2 {
		t.Fatalf("tip %s, origin %s; want b's refresh %s", sc.tip(), sc.originAt(in.Branch), hb2)
	}
	sb.integrated()
	sc.passes(2)
	sc.integrateC()
}

// integrateC has c, started once a was integrated, build on the tip.
func (sc *scenario) integrateC() {
	t := sc.t
	t.Helper()
	s := sc.session(sc.c)
	start := s.headOf()
	if tip := sc.tip(); start != tip {
		t.Fatalf("c started at %s, not the tip %s", start, tip)
	}
	if sc.bug {
		writeFile(t, filepath.Join(s.worktree, "gate.fail"), "a bug the focused gate misses\n")
		s.h.git(s.worktree, "add", "gate.fail")
	}
	hc := s.candidate("reader/reader.txt", "Add the reader")
	s.mustIntegrate(start, hc, control.ScopeFocused, focusedCommand)
	sc.pass()
	if sc.tip() != hc || sc.get(sc.c.ID).Integrated == nil {
		t.Fatalf("c was not integrated: tip %s, want %s", sc.tip(), hc)
	}
	s.integrated()
}

// wantBlockedConsumers fails unless the waiting plan and the dependant
// have no attempt and the plan shows them waiting for its delivery.
func (sc *scenario) wantBlockedConsumers(when string) {
	t := sc.t
	t.Helper()
	if w := sc.get(sc.waiter.ID); w.Status != "waiting" || len(sc.attempts(sc.later.ID)) != 0 || len(sc.attempts(sc.dependant.ID)) != 0 {
		t.Fatalf("%s: the waiting plan is %s, later has %d attempts, the dependant %d", when, w.Status, len(sc.attempts(sc.later.ID)), len(sc.attempts(sc.dependant.ID)))
	}
	want := fmt.Sprint([]control.DeliveryWait{{Reason: control.WaitConsumers, Item: sc.waiter.ID, ItemName: sc.waiter.Name}, {Reason: control.WaitConsumers, Item: sc.dependant.ID, ItemName: sc.dependant.Name}})
	if got := fmt.Sprint(sc.progress().Waiting); !strings.Contains(got, want[1:len(want)-1]) {
		t.Fatalf("%s: the plan waits %s; want %s", when, got, want)
	}
}

// deliver has the acceptance task take the turn, gate the tip fully and
// request the merge of the plan's one PR; it returns the PR.
func (sc *scenario) deliver() int {
	t := sc.t
	t.Helper()
	sc.passes(2)
	s := sc.session(sc.acc)
	if start := s.headOf(); start != sc.tip() {
		t.Fatalf("the acceptance task started at %s, not the tip %s", start, sc.tip())
	}
	s.finalTurn()
	if w := sc.progress().Waiting; len(w) == 0 || w[0] != (control.DeliveryWait{Reason: control.WaitFullGate, Task: sc.acc.ID, TaskName: sc.acc.Name}) {
		t.Fatalf("holding the turn, the plan waits %+v", w)
	}
	sc.stage("the turn held")
	n := s.openFinal()
	if code, errOut := s.requestDelivery(n); code != 0 {
		t.Fatalf("merge-ready: exit %d: %s", code, errOut)
	}
	if w := sc.progress().Waiting; len(w) == 0 || w[0] != (control.DeliveryWait{Reason: control.WaitMerge, Task: sc.acc.ID, TaskName: sc.acc.Name}) {
		t.Fatalf("with the final request queued, the plan waits %+v", w)
	}
	sc.stage("the final request queued")
	sc.wantBlockedConsumers("with the final request queued")
	sc.pass()
	return n
}

// wantDelivered fails unless PR n merged once at the tip, delivering the
// plan, and the coordinator cleaned up after it.
func (sc *scenario) wantDelivered(n int) {
	t := sc.t
	t.Helper()
	plan, tip, main := sc.get(sc.plan.ID), sc.tip(), sc.originAt("main")
	if !slices.Equal(sc.github.merges, []int{n}) || plan.State != "done" || plan.Delivered == nil {
		t.Fatalf("merges %v, plan %s delivered %+v; want PR %d's one merge\n%s", sc.github.merges, plan.State, plan.Delivered, n, sc.logs)
	}
	if d := plan.Delivered; d.Head != tip || d.Commit != main || d.FullGates != 1 || d.PR != sc.github.url(n) {
		t.Fatalf("the delivery %+v; want PR %d at %s merged as %s by one full gate", d, n, tip, main)
	}
	if sc.originGit(main+"^{tree}") != sc.originGit(tip+"^{tree}") {
		t.Fatal("main does not hold the plan's tip")
	}
	p := sc.progress()
	if p.Tasks != 4 || p.Delivered != 4 || p.Integrated != 0 || p.Validation.Full.Count != 1 || p.Validation.Focused.Count != 4 {
		t.Fatalf("progress after delivery %+v", p)
	}
	for _, task := range []control.Item{sc.a, sc.b, sc.c, sc.acc} {
		if got := sc.show(task); got.State != "done" || got.Landed != control.LandedDelivered {
			t.Fatalf("%s is %s, landed %q", task.ID, got.State, got.Landed)
		}
	}
	sc.passes(2)
	if sc.originAt(sc.branch()) != "" || len(sc.said(sc.plan.ID, control.KindDeliveryCleaned)) != 1 {
		t.Fatalf("after delivery the branch is at %q, cleanups %q", sc.originAt(sc.branch()), sc.said(sc.plan.ID, control.KindDeliveryCleaned))
	}
}

func (sc *scenario) originGit(args ...string) string {
	return sc.github.originGit(append([]string{"rev-parse"}, args...)...)
}

// consumersMerge has the waiting plan's task and the dependant, released
// by the delivery, start from a main that holds it; the waiting plan's
// task then runs task delivery's ordinary path to its merge.
func (sc *scenario) consumersMerge() {
	t := sc.t
	t.Helper()
	delivered := sc.originAt("main")
	idleAfterCleanup(sc.opsFleet, sc.opsFleet.session(sc.acc))
	for _, task := range []control.Item{sc.later, sc.dependant} {
		s := runningSession(sc.opsFleet, task)
		if _, err := s.h.run(s.worktree, nil, "git", "merge-base", "--is-ancestor", delivered, "HEAD"); err != nil {
			t.Fatalf("%s started without the delivery %s: %v", task.ID, delivered, err)
		}
		if got := sc.show(task); got.Landed != "" || got.DeliveryWait != "" {
			t.Fatalf("a task-delivery task shows delivery facts: %+v", got)
		}
	}
	s := sc.opsFleet.session(sc.later)
	n := s.review(s.commit("docs.txt", "Document the reader"), "Document the reader", "After the reader.")
	sc.passes(2)
	if got := sc.github.pr(n).State; got != "MERGED" || sc.get(sc.later.ID).State != "done" {
		t.Fatalf("PR %d is %s, task %s\n%s", n, got, sc.get(sc.later.ID).State, sc.logs)
	}
	if got := sc.show(sc.get(sc.waiter.ID)); got.Progress != nil {
		t.Fatalf("the task-delivery plan shows progress %+v", got.Progress)
	}
}
