package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// planRemote is a remote whose plan branch holds one commit on main's tip,
// and a branch elsewhere holding a commit the plan branch lacks.
type planRemote struct {
	remoteFixture
	main, older, tip, elsewhere string
}

func newPlanRemote(t *testing.T) planRemote {
	t.Helper()
	f := planRemote{remoteFixture: newRemote(t, "main")}
	f.main = f.commit(t, "main", "base", "base", 0o644)
	mustGit(t, f.work, "checkout", "--quiet", "-b", "plan/demo")
	f.older = f.commit(t, "plan/demo", "first", "first", 0o644)
	f.tip = f.commit(t, "plan/demo", "second", "second", 0o644)
	mustGit(t, f.work, "checkout", "--quiet", "-b", "other", f.main)
	f.elsewhere = f.commit(t, "other", "stray", "stray", 0o644)
	return f
}

func TestNewTaskBranchStartsFromThePlanTip(t *testing.T) {
	t.Parallel()
	f := newPlanRemote(t)
	for name, tip := range map[string]string{"integrated tip": f.tip, "an earlier tip on the branch": f.older} {
		t.Run(name, func(t *testing.T) {
			r := f.repos(t)
			r.TaskBase = TaskBase{Branch: "plan/demo", Tip: tip}
			clone := syncTaskRepo(t, r)
			wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
			if err != nil || wt.Branch != TaskBranchName(12, 34) || !wt.NewBranch || wt.ClaimedTip != tip {
				t.Fatalf("first launch on a plan base: %+v, %v", wt, err)
			}
			if got := mustGit(t, wt.Path, "rev-parse", "HEAD"); got != tip {
				t.Errorf("worktree head %s, want the plan tip %s, not main's %s", got, tip, f.main)
			}
		})
	}
}

func TestATaskBaseOriginCannotVouchForIsRefused(t *testing.T) {
	t.Parallel()
	f := newPlanRemote(t)
	for _, tc := range []struct {
		name string
		base TaskBase
		want string
	}{
		{"missing branch", TaskBase{"plan/gone", f.tip}, "origin has no plan branch plan/gone"},
		{"missing tip", TaskBase{"plan/demo", strings.Repeat("e", 40)}, "the plan tip " + strings.Repeat("e", 40) + " is missing"},
		{"tip off the branch", TaskBase{"plan/demo", f.elsewhere}, "is not on origin's plan/demo"},
		{"default branch", TaskBase{"main", f.main}, "a task base needs a plan branch other than main"},
		{"short tip", TaskBase{"plan/demo", f.tip[:12]}, "its full tip commit"},
		{"branch without tip", TaskBase{Branch: "plan/demo"}, "its full tip commit"},
		{"option as branch", TaskBase{"-plan", f.tip}, "a task base needs"},
		{"malformed branch", TaskBase{"plan..demo", f.tip}, "is not a branch name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.repos(t)
			r.TaskBase = tc.base
			clone := syncTaskRepo(t, r)
			wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
			var refused *TaskBaseError
			if !errors.As(err, &refused) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %+v, %v; want a refusal naming %q", wt, err, tc.want)
			}
			if r.exists(clone.Path, "refs/heads/"+TaskBranchName(12, 34)) {
				t.Error("a refused base still claimed the task branch")
			}
			if out := mustGit(t, clone.Path, "worktree", "list", "--porcelain"); strings.Count(out, "worktree ") != 1 {
				t.Errorf("a refused base opened a worktree:\n%s", out)
			}
		})
	}
}

// A resumed or moved task keeps its recorded branch, whatever the plan's
// tip: its work is never rebased onto the plan, and the base is not checked.
func TestResumedAndMovedTasksKeepTheirRecordedBranch(t *testing.T) {
	t.Parallel()
	f := newPlanRemote(t)
	recorded := TaskBranchName(12, 34)
	mustGit(t, f.work, "checkout", "--quiet", "-b", recorded, f.older)
	work := f.commit(t, recorded, "task", "task", 0o644)
	for name, base := range map[string]TaskBase{"same base": {"plan/demo", f.tip}, "base gone": {"plan/gone", f.tip}} {
		t.Run(name, func(t *testing.T) {
			r := f.repos(t)
			r.TaskBase = base
			clone := syncTaskRepo(t, r)
			wt, err := r.CreateTaskWorktree(clone, 12, 34, recorded, "")
			if err != nil || wt.Branch != recorded || wt.NewBranch {
				t.Fatalf("resume on a fresh host: %+v, %v", wt, err)
			}
			if got := mustGit(t, wt.Path, "rev-parse", "HEAD"); got != work {
				t.Errorf("resumed head %s, want the recorded work %s", got, work)
			}
			again, err := r.CreateTaskWorktree(clone, 12, 34, recorded, "")
			if err != nil || again.Path != wt.Path || !again.Adopted || again.Head != work {
				t.Fatalf("resume on the same host: %+v, %v", again, err)
			}
		})
	}
}

// A plan task's branch that was never pushed resumes on the same host, with
// its worktree kept or removed: origin has the plan tip it started from. Its
// own unpushed commits are still refused, as in task delivery.
func TestAnUnpushedPlanTaskResumesOnTheSameHost(t *testing.T) {
	t.Parallel()
	f := newPlanRemote(t)
	for _, removed := range []bool{false, true} {
		r := f.repos(t)
		r.TaskBase = TaskBase{Branch: "plan/demo", Tip: f.tip}
		clone := syncTaskRepo(t, r)
		wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if removed {
			mustGit(t, clone.Path, "worktree", "remove", wt.Path)
		}
		again, err := r.CreateTaskWorktree(clone, 12, 34, wt.Branch, "")
		if err != nil || again.Branch != wt.Branch {
			t.Fatalf("resume with the worktree removed %v: %+v, %v", removed, again, err)
		}
		if got := mustGit(t, again.Path, "rev-parse", "HEAD"); got != f.tip {
			t.Errorf("resumed head %s, want the plan tip %s", got, f.tip)
		}
		if err := os.WriteFile(filepath.Join(again.Path, "own"), []byte("own"), 0o644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, again.Path, "add", "own")
		mustGit(t, again.Path, "commit", "--quiet", "-m", "own")
		var refusal *BranchTakenError
		if _, err := r.CreateTaskWorktree(clone, 12, 34, wt.Branch, ""); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "commits that origin lacks") {
			t.Errorf("unpushed own commits resumed (worktree removed %v): %v", removed, err)
		}
	}
}
