package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The tests here run real git, as integration_test.go does, for a task whose
// branch origin already has: the work of an earlier attempt.

// resumeFixture is a synced clone whose origin has main and the task's branch
// engine/r-5, one commit ahead of main. It returns the branch's tip.
func resumeFixture(t *testing.T, dev string) (remoteFixture, Repos, Clone, string) {
	t.Helper()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "a.txt", "a", 0o644)
	if dev != "" {
		remote.commit(t, "main", "dev", dev, 0o755)
	}
	tip := remote.commit(t, "engine/r-5", "work.txt", "work", 0o644)
	r := remote.repos(t)
	clone, err := r.Sync(mustRepo(t, "o/r"))
	if err != nil {
		t.Fatal(err)
	}
	return remote, r, clone, tip
}

func headOf(t *testing.T, wt Worktree) (branch, commit string) {
	t.Helper()
	return mustGit(t, wt.Path, "rev-parse", "--abbrev-ref", "HEAD"), mustGit(t, wt.Path, "rev-parse", "HEAD")
}

func TestCreateWorktreeRefusesOriginsBranchOnAFirstAttempt(t *testing.T) {
	t.Parallel()
	_, r, clone, _ := resumeFixture(t, "")
	_, err := r.CreateWorktree(clone, 5, false, "")
	var takenErr *BranchTakenError
	if !errors.As(err, &takenErr) || !strings.Contains(err.Error(), "origin already has branch engine/r-5") {
		t.Fatalf("a stray branch must never be adopted: err = %v", err)
	}
	if _, err := realGit(clone.Path, nil, "git", "rev-parse", "--verify", "--quiet", "refs/heads/engine/r-5"); err == nil {
		t.Error("the refusal made a local branch")
	}
}

func TestCreateWorktreeResumesFromOriginsBranch(t *testing.T) {
	t.Parallel()
	remote, r, clone, tip := resumeFixture(t, "")
	wt, err := r.CreateWorktree(clone, 5, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(t, wt.Path, clone.Path+"-worktrees/engine-r-5") {
		t.Errorf("worktree = %+v, want git's fallback path", wt)
	}
	if branch, head := headOf(t, wt); branch != "engine/r-5" || head != tip {
		t.Errorf("worktree on %s at %s, want engine/r-5 at origin's tip %s", branch, head, tip)
	}
	// The next attempt finds the local branch behind origin, which has moved
	// on since: it is fast-forwarded to origin's tip.
	mustGit(t, clone.Path, "worktree", "remove", wt.Path)
	newer := remote.commit(t, "engine/r-5", "more.txt", "more", 0o644)
	if _, err := r.Sync(mustRepo(t, "o/r")); err != nil {
		t.Fatal(err)
	}
	wt, err = r.CreateWorktree(clone, 5, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, head := headOf(t, wt); head != newer {
		t.Errorf("worktree at %s, want origin's new tip %s", head, newer)
	}
}

func TestCreateWorktreeRefusesALocalBranchAheadOfOrigin(t *testing.T) {
	t.Parallel()
	_, r, clone, tip := resumeFixture(t, "")
	mustGit(t, clone.Path, "branch", "engine/r-5", "origin/engine/r-5")
	mustGit(t, clone.Path, "worktree", "add", "--quiet", clone.Path+"-wt", "engine/r-5")
	mustGit(t, clone.Path+"-wt", "commit", "--quiet", "--allow-empty", "-m", "unpushed")
	mustGit(t, clone.Path, "worktree", "remove", clone.Path+"-wt")
	local := mustGit(t, clone.Path, "rev-parse", "engine/r-5")
	_, err := r.CreateWorktree(clone, 5, true, "")
	var takenErr *BranchTakenError
	if !errors.As(err, &takenErr) || !strings.Contains(err.Error(), "has commits that origin lacks") {
		t.Fatalf("err = %v", err)
	}
	if got := mustGit(t, clone.Path, "rev-parse", "engine/r-5"); got != local || got == tip {
		t.Errorf("the refusal moved the local branch to %s", got)
	}
}

func TestCreateWorktreeResumesWithTheReposOwnCommand(t *testing.T) {
	t.Parallel()
	// A repo's command that checks out a local branch that exists as it is,
	// and otherwise branches from the default branch.
	script := "#!/bin/sh\nset -e\ncd \"$(dirname \"$0\")\"\n" +
		"if [ $# -eq 0 ]; then echo 'usage: ./dev worktree create <branch>' >&2; exit 2; fi\n" +
		"if git show-ref --verify --quiet \"refs/heads/$3\"; then git worktree add --quiet \"$PWD-custom\" \"$3\"\n" +
		"else git worktree add --quiet --no-track -b \"$3\" \"$PWD-custom\" origin/main; fi\n"
	_, r, clone, tip := resumeFixture(t, script)
	wt, err := r.CreateWorktree(clone, 5, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(t, wt.Path, clone.Path+"-custom") {
		t.Errorf("worktree = %+v, want the repo's own path", wt)
	}
	if branch, head := headOf(t, wt); branch != "engine/r-5" || head != tip {
		t.Errorf("worktree on %s at %s, want engine/r-5 at origin's tip %s", branch, head, tip)
	}
}

func TestCreateWorktreeOnResumeAdoptsTheWorktreeAnEarlierAttemptLeft(t *testing.T) {
	t.Parallel()
	remote, r, clone, _ := resumeFixture(t, "")
	left, err := r.CreateWorktree(clone, 5, true, "")
	if err != nil {
		t.Fatal(err)
	}
	// Origin moves on while the left worktree is clean: the retry adopts it
	// where it is and fast-forwards it to origin's new tip.
	newer := remote.commit(t, "engine/r-5", "more.txt", "more", 0o644)
	if _, err := r.Sync(mustRepo(t, "o/r")); err != nil {
		t.Fatal(err)
	}
	wt, err := r.CreateWorktree(clone, 5, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Path != left.Path || wt.Branch != left.Branch || wt.Created || wt.NewBranch {
		t.Errorf("worktree = %+v, want the left one %+v, adopted", wt, left)
	}
	if branch, head := headOf(t, wt); branch != "engine/r-5" || head != newer {
		t.Errorf("worktree on %s at %s, want engine/r-5 at origin's tip %s", branch, head, newer)
	}
}

func TestCreateWorktreeOnResumeRefusesALeftWorktreeWithWork(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		work    func(t *testing.T, path string)
		wantErr string
	}{
		{"untracked file", func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("draft"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "with uncommitted changes"},
		{"unpushed commit", func(t *testing.T, path string) {
			mustGit(t, path, "commit", "--quiet", "--allow-empty", "-m", "unpushed")
		}, "with commits that origin lacks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, r, clone, _ := resumeFixture(t, "")
			left, err := r.CreateWorktree(clone, 5, true, "")
			if err != nil {
				t.Fatal(err)
			}
			tt.work(t, left.Path)
			before := mustGit(t, left.Path, "rev-parse", "HEAD")
			_, err = r.CreateWorktree(clone, 5, true, "")
			var takenErr *BranchTakenError
			if !errors.As(err, &takenErr) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want a BranchTakenError with %q", err, tt.wantErr)
			}
			if got := mustGit(t, left.Path, "rev-parse", "HEAD"); got != before {
				t.Errorf("the refusal moved the worktree from %s to %s", before, got)
			}
			if tt.name == "untracked file" {
				if _, err := os.Stat(filepath.Join(left.Path, "notes.txt")); err != nil {
					t.Errorf("the refusal discarded the work: %v", err)
				}
			}
		})
	}
}
