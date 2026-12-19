package session

import (
	"os"
	"path/filepath"
	"testing"
)

// The tests here run real git for the legacy task branch name,
// task/<repo>-<task>, which a target repo may use for its own branches.

func TestCreateWorktreeIgnoresARepoBranchWithTheLegacyName(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "a.txt", "a", 0o644)
	remote.commit(t, "task/r-5", "theirs.txt", "theirs", 0o644)
	r := remote.repos(t)
	clone, err := r.Sync(mustRepo(t, "o/r"))
	if err != nil {
		t.Fatal(err)
	}
	// A resume is the case that would adopt a branch origin has.
	wt, err := r.CreateWorktree(clone, 5, true, "r-5-a2")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Branch != "engine/r-5" || !wt.NewBranch || wt.Adopted {
		t.Errorf("worktree = %+v, want a new engine/r-5", wt)
	}
	if got := mustGit(t, wt.Path, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree is at %s, want origin's default branch tip %s", got, tip)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "theirs.txt")); err == nil {
		t.Error("the worktree holds the repo's own task/r-5 work")
	}
}

func TestCreateWorktreeKeepsTheTasksOwnLegacyBranch(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "a.txt", "a", 0o644)
	r := remote.repos(t)
	clone, err := r.Sync(mustRepo(t, "o/r"))
	if err != nil {
		t.Fatal(err)
	}
	// An earlier attempt of the task left task/r-5, marked as its run's.
	dir := filepath.Join(t.TempDir(), "legacy")
	mustGit(t, clone.Path, "worktree", "add", "--quiet", "-b", "task/r-5", dir, "origin/main")
	mustGit(t, clone.Path, "config", "branch.task/r-5.engineRun", "r-5-a1")
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "work.txt")
	mustGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "work")
	head := mustGit(t, dir, "rev-parse", "HEAD")

	wt, err := r.CreateWorktree(clone, 5, false, "r-5-a2")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Branch != "task/r-5" || !wt.Adopted || wt.Head != head {
		t.Errorf("worktree = %+v, want task/r-5 adopted at %s", wt, head)
	}
	if got := mustGit(t, clone.Path, "branch", "--list", "engine/r-5"); got != "" {
		t.Errorf("a new branch was made beside the task's own: %q", got)
	}
}
