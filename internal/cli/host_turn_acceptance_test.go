package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func acceptancePlan(f *opsFleet, name string) *scenario {
	f.t.Helper()
	sc := &scenario{opsFleet: f, gates: f.clock.now()}
	sc.plan = f.create(control.Item{Kind: "plan", Repo: f.repo.ID, Title: name, Body: "## Outcome\n\n" + name})
	sc.acc = f.create(control.Item{Kind: "task", Repo: f.repo.ID, Plan: sc.plan.ID, Title: name, Body: "## Outcome\n\nShip.\n\n## Tests\n\n- Full."})
	f.call(control.Request{Op: "approve", ID: sc.plan.ID, Version: f.get(sc.plan.ID).Version})
	f.call(control.Request{Op: "state", ID: sc.plan.ID, Version: f.get(sc.plan.ID).Version, State: "planned"})
	f.mustOperator("run", sc.plan.ID)
	return sc
}

func hostPlans(t *testing.T) (*planSession, *planSession, *opsSession) {
	t.Helper()
	f := newOpsFleet(t, "mac", "box")
	f.localServerHost()
	f.oneSlotEach()
	f.seedMain(map[string]string{"AGENTS.md": deliveryAgents, "dev": deliveryDev})
	version := func() string { return fmt.Sprint(f.get(f.repo.ID).Version) }
	f.mustOperator("repo", "gates", f.repo.ID, "--version", version(), "--focused", focusedCommand, "--full", fullCommand, "--check", "test")
	f.mustOperator("repo", "delivery", f.repo.ID, "--version", version(), "--delivery", "plan")
	a, b := acceptancePlan(f, "Reader"), acceptancePlan(f, "Writer")
	f.passes(3)
	left, right := a.session(a.acc), b.session(b.acc)
	if left.h.name == right.h.name {
		t.Fatal("expected separate hosts")
	}
	for _, s := range []*planSession{left, right} {
		s.must("task", "final-turn", s.task)
		s.mustIntegrate(s.sc.tip(), s.candidate(s.task+".txt", s.task), control.ScopeFull, fullCommand)
	}
	f.config = ""
	f.writeConfig()
	task := f.task("Single")
	f.passes(3)
	single := runningSession(f, task)
	if left.h.name != single.h.name {
		left, right = right, left
	}
	return left, right, single
}

func TestHostTurnsAndPinnedMerges(t *testing.T) {
	t.Parallel()
	left, right, single := hostPlans(t)
	f := single.f
	single.review(single.commit("single.txt", "Single"), "Single", "One change")
	f.pass()
	var q control.Response
	left.sc.decode(f.mustOperator("merge-queue", f.repo.ID), &q)
	if len(q.Queue) != 1 || q.Queue[0].HeldBy != left.task || q.Queue[0].Host != single.h.name || len(q.Final.Others) != 1 || !strings.Contains(right.sc.progress().Turn, right.h.name) {
		t.Fatalf("queue %+v turns %+v", q.Queue, q.Final)
	}
	left.must("task", "final-release", left.task, "--body", "Recheck")
	f.pass()
	if f.get(single.task).State != "done" || len(f.github.merges) != 1 {
		t.Fatal("other host blocked single PR")
	}
	left.must("task", "final-turn", left.task)
	prs := map[string]int{}
	for _, s := range []*planSession{left, right} {
		if item := f.get(s.task); item.State == "in-review" {
			s.must("task", "state", s.task, "--version", fmt.Sprint(item.Version), "--state", "running")
		}
		prs[s.task] = s.openFinal()
		if code, msg := s.requestDelivery(prs[s.task]); code != 0 {
			t.Fatal(msg)
		}
	}
	// Strict mode hands the first head back. The other host can still
	// deliver under a map, and the first then sees both incoming commits.
	f.pass()
	if len(f.said(left.task, control.MergeTurn)) != 1 || len(f.github.merges) != 1 {
		t.Fatalf("strict: %+v", f.updates(left.task))
	}
	f.call(control.Request{Op: "repo-behind", ID: f.repo.ID, Version: f.get(f.repo.ID).Version, State: "relaxed", Item: control.Item{BehindRule: &control.BehindRule{
		Full: []string{"build"}, Paths: map[string][]string{"dev": {"build"}, "single.txt": {"reader"}, left.task + ".txt": {"reader"}, right.task + ".txt": {"writer"}},
	}}})
	f.pass()
	d := f.get(right.sc.plan.ID).Delivered
	if d == nil || d.Behind == nil || d.Behind.Commits != 1 || d.Behind.Rule == 0 {
		t.Fatalf("rule delivery %+v updates %+v", d, f.said(right.task, control.MergeTurn))
	}
	if code, msg := left.requestDelivery(prs[left.task]); code != 0 {
		t.Fatal(msg)
	}
	f.pass()
	turns := f.said(left.task, control.MergeTurn)
	if len(turns) != 2 || !strings.Contains(turns[1], "--scope focused") || !strings.Contains(turns[1], "shared area") {
		t.Fatalf("refresh %v", turns)
	}
	f.mustOperator("task", "merge-approve", left.task, "--head", left.sc.tip(), "--body", "Reviewed both changes")
	f.pass()
	d = f.get(left.sc.plan.ID).Delivered
	if d == nil || d.Behind == nil || d.Behind.Commits != 2 || d.Behind.Approval == 0 || len(f.github.merges) != 3 {
		t.Fatalf("approved delivery %+v merges %v", d, f.github.merges)
	}
	for _, file := range []string{"single.txt", left.task + ".txt", right.task + ".txt"} {
		f.github.originGit("show", "main:"+file)
	}
}
