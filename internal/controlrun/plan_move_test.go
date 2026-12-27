package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestMovedBranchCarriesOnlyItsOwnCommit(t *testing.T) {
	t.Parallel()
	o := newOrigin(t)
	old := o.change(o.main, "sibling", "other", "integration")
	head := o.change(old, "own", "my work", "task")
	task := control.Item{PreviousBase: control.TaskBase(control.Item{Delivery: control.DeliveryPlan, Integration: &control.Integration{Branch: "integration", Tip: old}})}
	text := planMoveKickoff(task, control.Item{})
	for _, part := range []string{"origin/integration", old, "origin/HEAD", "git rebase --onto", "only this task's own commits", "Retarget"} {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in %s", part, text)
		}
	}
	dir := t.TempDir()
	o.git("", "clone", "--quiet", o.bare, dir)
	o.git(dir, "checkout", "--quiet", "-b", "task", head)
	base := o.git(dir, "merge-base", "HEAD", old)
	o.git(dir, "rebase", "--onto", "origin/HEAD", base)
	o.git(dir, "checkout", "main")
	o.git(dir, "merge", "--ff-only", "task")
	if files := o.git(dir, "ls-tree", "--name-only", "HEAD"); files != "own" {
		t.Fatalf("landed %q", files)
	}
}
