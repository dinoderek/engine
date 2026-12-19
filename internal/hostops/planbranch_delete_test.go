package hostops

import "testing"

func (p *planRemote) remove(expected string) (Branched, error) {
	return PlanBranch(p.d, PlanBranchRequest{Repo: "o/r", Remote: p.bare, Branch: planBranch, Delete: true, ExpectedTip: expected})
}

// A delivered plan's branch is deleted only from its recorded tip: gone
// already is missing, as after a lost reply, and at any other tip it stays.
func TestPlanBranchDeletesOnlyFromTheExpectedTip(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	tip := p.publish(p.commit("tip", p.main), planBranch)
	other := p.commit("other", tip)
	got, err := p.remove(other)
	wantBranched(t, got, err, BranchKept, tip)
	if p.tip() != tip {
		t.Fatalf("a branch at another tip was deleted: %q", p.tip())
	}
	got, err = p.remove(tip)
	wantBranched(t, got, err, BranchDeleted, tip)
	if p.tip() != "" || p.rev(p.bare, "refs/heads/main") != p.main {
		t.Fatalf("after the deletion the branch is at %q, main at %q", p.tip(), p.rev(p.bare, "refs/heads/main"))
	}
	got, err = p.remove(tip)
	wantBranched(t, got, err, BranchMissing, "")
}

// A failed push is settled by reading the branch again: gone is missing,
// still at the expected tip is unknown, and moved meanwhile is kept.
func TestPlanBranchSettlesAFailedDeletion(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	tip := p.publish(p.commit("tip", p.main), planBranch)
	p.d.Run = failPush(false)
	if got, err := p.remove(tip); err == nil || isRefusal(err) || p.tip() != tip {
		t.Fatalf("a deletion that never landed: %+v, %v, tip %q", got, err, p.tip())
	}
	moved := p.commit("moved", tip)
	p.d.Run = raceThenPush(func() { p.git(p.work, "push", "--quiet", "origin", moved+":refs/heads/"+planBranch) })
	got, err := p.remove(tip)
	wantBranched(t, got, err, BranchKept, moved)
	p.rewind(tip)
	p.d.Run = failPush(true)
	got, err = p.remove(tip)
	wantBranched(t, got, err, BranchMissing, "")
}

func TestPlanBranchRefusesAMalformedDeletion(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	for _, r := range []PlanBranchRequest{
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, Delete: true},
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, Delete: true, ExpectedTip: "abc"},
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, Delete: true, ExpectedTip: p.main, Base: p.main},
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: p.main},
		{Repo: "o/r", Remote: p.bare, Branch: "main", Delete: true, ExpectedTip: p.main},
	} {
		if _, err := PlanBranch(p.d, r); !isRefusal(err) {
			t.Errorf("%+v: %v, want a refusal", r, err)
		}
	}
	if p.rev(p.bare, "refs/heads/main") != p.main {
		t.Fatal("a refused deletion moved main")
	}
}
