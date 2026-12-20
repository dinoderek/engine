package hostops

import (
	"errors"
	"strings"
	"testing"
)

func wantIntegrated(t *testing.T, got Integrated, err error, code, tip string) {
	t.Helper()
	if err != nil || got.Code != code || got.Tip != tip || got.Reason == "" {
		t.Fatalf("got %+v, %v; want %s at %q", got, err, code, tip)
	}
}

// created is a plan remote whose plan branch is at main.
func created(t *testing.T) *planRemote {
	t.Helper()
	p := newPlanRemote(t)
	got, err := p.branch(p.main)
	wantBranched(t, got, err, BranchCreated, p.main)
	return p
}

func TestIntegrateFastForwardsAndReconcilesALostReply(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	b := p.publish(p.commit("task b", p.main), "task-b")
	got, err := p.integrate(p.main, a, FormTask)
	wantIntegrated(t, got, err, IntegrateDone, a)
	// Two candidates on the same tip: the second finds it moved.
	got, err = p.integrate(p.main, b, FormTask)
	wantIntegrated(t, got, err, IntegrateStale, a)
	// The first again, as after a lost reply: already done, nothing pushed.
	got, err = p.integrate(p.main, a, FormTask)
	wantIntegrated(t, got, err, IntegrateAlready, a)
	if p.tip() != a {
		t.Fatalf("the branch is at %s, want %s", p.tip(), a)
	}
}

func TestIntegrateReportsAMissingBranch(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	got, err := p.integrate(p.main, a, FormTask)
	wantIntegrated(t, got, err, IntegrateMissing, "")
	if p.tip() != "" {
		t.Fatal("integration created the branch")
	}
}

func TestIntegrateRefusesACandidateOfTheWrongShape(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.commit("task a", p.main)
	twoCommits := p.publish(p.commit("task a, part 2", a), "task-a")
	wrongParent := p.publish(p.commit("task c", p.publish(p.commit("elsewhere", p.main), "other")), "task-c")
	merge := p.publish(p.commit("a merge", p.main, a), "task-m")
	unpublished := p.commit("never pushed", p.main)
	tagged := p.commit("tagged", p.main)
	p.git(p.work, "tag", "--annotate", "-m", "a tag", "v1", tagged)
	p.git(p.work, "push", "--quiet", "origin", "refs/tags/v1")
	tag := p.rev(p.work, "refs/tags/v1")
	for name, head := range map[string]string{
		"two commits": twoCommits, "the wrong parent": wrongParent, "a merge": merge, "unpublished": unpublished, "a tag": tag,
	} {
		got, err := p.integrate(p.main, head, FormTask)
		wantIntegrated(t, got, err, IntegrateInvalid, "")
		if p.tip() != p.main {
			t.Fatalf("%s moved the branch to %s", name, p.tip())
		}
	}
}

func TestIntegrateTakesASyncOnlyWithItsSecondParentOnTheDefaultBranch(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	got, err := p.integrate(p.main, a, FormTask)
	wantIntegrated(t, got, err, IntegrateDone, a)
	newer := p.publish(p.commit("main moves on", p.main), "main")
	side := p.publish(p.commit("unmerged work", p.main), "feature")
	for name, head := range map[string]string{
		"a side branch":   p.publish(p.commit("sync from a side branch", a, side), "sync-side"),
		"one parent":      p.publish(p.commit("not a merge", a), "sync-one"),
		"the wrong first": p.publish(p.commit("sync from main first", newer, a), "sync-swapped"),
	} {
		got, err := p.integrate(a, head, FormSync)
		wantIntegrated(t, got, err, IntegrateInvalid, "")
		if p.tip() != a {
			t.Fatalf("%s moved the branch to %s", name, p.tip())
		}
	}
	sync := p.publish(p.commit("sync with main", a, newer), "sync")
	got, err = p.integrate(a, sync, FormSync)
	wantIntegrated(t, got, err, IntegrateDone, sync)
}

func TestIntegrateRefusesMalformedRequests(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	for _, r := range []IntegrateRequest{
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: "abc", Head: a, Form: FormTask},
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: p.main, Head: a, Form: "rebase"},
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: a, Head: a, Form: FormTask},
		{Repo: "o/r", Remote: p.bare, Branch: "main", ExpectedTip: p.main, Head: a, Form: FormTask},
		{Repo: "o/r", Remote: p.bare, Branch: "bad..name", ExpectedTip: p.main, Head: a, Form: FormTask},
	} {
		if _, err := Integrate(p.d, r); !isRefusal(err) {
			t.Errorf("%+v: %v, want a refusal", r, err)
		}
	}
	if p.rev(p.bare, "refs/heads/main") != p.main || p.tip() != p.main {
		t.Fatal("a refused request moved a branch")
	}
}

func TestIntegrateReportsAFailedPushAsUnknownUnlessTheBranchSaysOtherwise(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	p.d.Run = failPush(false)
	got, err := p.integrate(p.main, a, FormTask)
	if err == nil || isRefusal(err) || !strings.Contains(err.Error(), "connection reset") || p.tip() != p.main {
		t.Fatalf("a push that never landed: %+v, %v, tip %s", got, err, p.tip())
	}
	p.d.Run = failPush(true)
	got, err = p.integrate(p.main, a, FormTask)
	wantIntegrated(t, got, err, IntegrateDone, a)
}

// The lease, not origin, keeps the push off a tip that moved between the
// op's read and its push: forward, which a forced push would overwrite, or
// back to an ancestor, which a plain push would fast-forward.
func TestIntegrateLeasesItsPushFromTheExpectedTip(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	got, err := p.integrate(p.main, a, FormTask)
	wantIntegrated(t, got, err, IntegrateDone, a)
	b := p.publish(p.commit("task b", a), "task-b")
	c := p.publish(p.commit("task c", a), "task-c")
	p.d.Run = raceThenPush(func() { p.git(p.work, "push", "--quiet", "origin", b+":refs/heads/"+planBranch) })
	got, err = p.integrate(a, c, FormTask)
	wantIntegrated(t, got, err, IntegrateStale, b)
	d := p.publish(p.commit("task d", b), "task-d")
	p.d.Run = raceThenPush(func() { p.rewind(a) })
	got, err = p.integrate(b, d, FormTask)
	wantIntegrated(t, got, err, IntegrateStale, a)
	if p.tip() != a {
		t.Fatalf("the branch moved back to %s was pushed to %s", a, p.tip())
	}
}

func TestIntegrateTellsAnUnreachableOriginFromAMissingCommit(t *testing.T) {
	t.Parallel()
	p := created(t)
	a := p.publish(p.commit("task a", p.main), "task-a")
	p.d.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "fetch" && strings.HasSuffix(strings.Join(args, " "), a) {
			return "", errors.New("fatal: unable to access origin: Could not resolve host")
		}
		return realGit(dir, env, name, args...)
	}
	if got, err := p.integrate(p.main, a, FormTask); err == nil || isRefusal(err) {
		t.Fatalf("an unreachable origin: %+v, %v", got, err)
	}
	p.d.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "ls-remote" {
			return "", errors.New("fatal: unable to access origin")
		}
		return realGit(dir, env, name, args...)
	}
	if got, err := p.integrate(p.main, a, FormTask); err == nil || isRefusal(err) {
		t.Fatalf("an unreadable branch: %+v, %v", got, err)
	}
	if p.tip() != p.main {
		t.Fatal("an unknown outcome moved the branch")
	}
}

func TestAcceptanceRefreshChecksTheDefaultParentAndCleanTestedTree(t *testing.T) {
	t.Parallel()
	p := created(t)
	old := p.publish(p.commit("accepted plan", p.main), "accepted")
	got, err := p.integrate(p.main, old, FormTask)
	wantIntegrated(t, got, err, IntegrateDone, old)
	next := p.publish(p.commit("default branch change", p.main), "main")
	sync := p.publish(p.commit("clean merge", old, next), "sync")
	tree := p.git(p.work, "rev-parse", sync+"^{tree}")
	otherTree := p.git(p.work, "mktree")
	edited := p.git(p.work, "commit-tree", otherTree, "-p", old, "-p", next, "-m", "additional edit")
	p.publish(edited, "sync-edited")
	request := IntegrateRequest{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: old, Head: sync,
		Form: FormRefresh, RefreshBase: next, Tree: tree, PriorTree: tree}
	for name, change := range map[string]func(*IntegrateRequest){
		"wrong default parent": func(r *IntegrateRequest) { r.RefreshBase = p.main },
		"wrong baseline tree":  func(r *IntegrateRequest) { r.PriorTree = otherTree },
		"wrong tested tree":    func(r *IntegrateRequest) { r.Tree = otherTree },
		"extra edit":           func(r *IntegrateRequest) { r.Head, r.Tree = edited, otherTree },
	} {
		t.Run(name, func(t *testing.T) {
			bad := request
			change(&bad)
			got, err := Integrate(p.d, bad)
			wantIntegrated(t, got, err, IntegrateInvalid, "")
			if p.tip() != old {
				t.Fatal("an invalid focused sync advanced the plan branch")
			}
		})
	}
	probe := request
	probe.VerifyOnly = true
	got, err = Integrate(p.d, probe)
	wantIntegrated(t, got, err, IntegrateStale, old)
	got, err = Integrate(p.d, request)
	wantIntegrated(t, got, err, IntegrateDone, sync)
	got, err = Integrate(p.d, probe)
	wantIntegrated(t, got, err, IntegrateAlready, sync)

	// Finding the exact requested head is insufficient when it landed outside
	// Engine and its tree contains changes beyond the automatic merge.
	p.rewind(old)
	p.publish(edited, planBranch)
	probe.Head, probe.Tree = edited, otherTree
	got, err = Integrate(p.d, probe)
	wantIntegrated(t, got, err, IntegrateStale, edited)
}
