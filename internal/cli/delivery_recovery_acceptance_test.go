package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// Integration's negative paths, end to end: a missing branch holds the
// plan until it is back; a push whose reply was lost, followed by a
// restart of the server and coordinator on the store on disk, is settled
// once; a moved executor's integration runs on its new host; a stale base
// is refused at the request, a candidate of the wrong ancestry by the
// host, and a conflicting refresh needs a fresh review; converting an
// active plan is refused. None of them merges anything.
func TestIntegrationNegativePathsMergeNothing(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	ops := sc.observeHosts()
	sc.passes(2)
	sa := sc.session(sc.a)
	if sa.h.name != "box" {
		t.Fatalf("a runs on %s; the scenario puts it on box", sa.h.name)
	}
	sc.mustOperator("task", "move", sc.b.ID, "--host", "box")
	main, branch := sc.originAt("main"), sc.branch()
	ha := sa.candidate("shared/notes.txt", "a")
	sa.mustIntegrate(main, ha, control.ScopeFocused, focusedCommand)
	sc.missingBranch(branch, main)
	ops.lose["box integrate"] = true
	sc.pass()
	if in := sc.get(sc.plan.ID).Integration; in.Call == nil || in.Tip != main || sc.originAt(branch) != ha || sc.get(sc.a.ID).State != "in-review" {
		t.Fatalf("after a lost reply: %+v, origin at %s, a %s; want the call recorded and the push on origin", in, sc.originAt(branch), sc.get(sc.a.ID).State)
	}
	sc.restart()
	sc.pass()
	if in, got := sc.get(sc.plan.ID).Integration, sc.get(sc.a.ID); in.Call != nil || in.Tip != ha || got.Integrated == nil || len(sc.said(sc.a.ID, control.KindIntegrated)) != 1 {
		t.Fatalf("after the restart: %+v, a %+v; want it integrated once", in, got.Integrated)
	}
	sa.integrated()
	sc.passes(2)
	sc.refusedCandidates(ops, main, ha)
	sc.refusedConversion()
	if len(sc.github.merges) != 0 || len(sc.github.prs) != 0 || sc.originAt("main") != main {
		t.Fatalf("PRs %d, merges %v, main at %s: want none and main unchanged", len(sc.github.prs), sc.github.merges, sc.originAt("main"))
	}
}

// missingBranch deletes the plan's branch from origin: the plan is held,
// the operator told once, until the branch is back at its recorded tip.
func (sc *scenario) missingBranch(branch, tip string) {
	t := sc.t
	t.Helper()
	sc.github.originGit("update-ref", "-d", "refs/heads/"+branch)
	sc.passes(2)
	p := sc.progress()
	if in := sc.get(sc.plan.ID).Integration; !in.Missing || in.Tip != tip || p.Waiting[0].Reason != control.WaitMissingBranch || sc.get(sc.a.ID).State != "in-review" {
		t.Fatalf("with the branch gone: %+v, waits %+v", in, p.Waiting)
	}
	if told := containing(sc.noticesOn(sc.plan.ID), "is missing"); len(told) != 1 {
		t.Fatalf("the operator was told %q; want once", told)
	}
	sc.github.originGit("update-ref", "refs/heads/"+branch, tip)
}

// refusedCandidates has b, moved to box, start from the old base: its
// stale request is refused, a candidate of the wrong ancestry is refused
// by the host, and its conflicting refresh needs a fresh review before it
// integrates on box.
func (sc *scenario) refusedCandidates(ops *hostOps, main, ha string) {
	t := sc.t
	t.Helper()
	sb := sc.session(sc.b)
	if at := sc.attempts(sc.b.ID); sb.h.name != "box" || len(at) != 2 || !at[0].Moved() {
		t.Fatalf("b runs on %s after %+v; want it moved to box", sb.h.name, at)
	}
	hb := sb.candidate("shared/notes.txt", "b")
	if code, errOut := sb.integrate(main, hb, control.ScopeFocused, focusedCommand); code == 0 || !strings.Contains(errOut, "the base is not "+sc.plan.ID+"'s integration tip "+ha) {
		t.Fatalf("a stale base: exit %d: %s", code, errOut)
	}
	before := ops.count("box integrate")
	sb.mustIntegrate(ha, hb, control.ScopeFocused, focusedCommand)
	sc.pass()
	if refused := sc.said(sc.b.ID, control.KindIntegrateRefused); len(refused) != 1 || !strings.Contains(refused[0], "sole parent is "+ha) || sc.tip() != ha || sc.originAt(sc.branch()) != ha {
		t.Fatalf("a candidate on %s claimed on %s: refusals %q, tip %s", main, ha, refused, sc.tip())
	}
	sb.h.git(sb.worktree, "reset", "--quiet", "--hard", ha)
	resolved := sb.candidate("shared/notes.txt", "a\nb")
	if code, out := sb.revalidate(hb, ha); code != 3 || !strings.Contains(out, "needs a fresh review") {
		t.Fatalf("a conflicting refresh: exit %d: %s", code, out)
	}
	sb.must("tell", sc.b.ID, "Fresh review of the conflict resolution: APPROVED.")
	sb.mustIntegrate(ha, resolved, control.ScopeFocused, focusedCommand)
	sc.pass()
	if got := sc.get(sc.b.ID); got.Integrated == nil || got.Integrated.Commit != resolved || ops.count("box integrate")-before != 2 {
		t.Fatalf("b %+v after %d integrate calls on box; want the resolution integrated there", got.Integrated, ops.count("box integrate")-before)
	}
}

// refusedConversion tries to convert the fleet's task-delivery plan while
// it dispatches: refused, and its mode stays.
func (sc *scenario) refusedConversion() {
	t := sc.t
	t.Helper()
	p := sc.get(sc.opsFleet.plan.ID)
	code, _, errOut := sc.engine("plan", "delivery", p.ID, "--version", fmt.Sprint(p.Version), "--delivery", control.DeliveryPlan)
	if code == 0 || !strings.Contains(errOut, "engine plan stop "+p.ID) {
		t.Fatalf("converting an active plan: exit %d: %s", code, errOut)
	}
	if got := sc.get(p.ID); got.Delivery != control.DeliveryTask || got.Version != p.Version || slices.Contains([]string{"stopped"}, got.State) {
		t.Fatalf("the refused conversion changed the plan: %+v", got)
	}
}
