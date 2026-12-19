package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnrecordedResumeUsesTheExistingNamingRules(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	for _, tc := range []struct{ mark, want string }{
		{"", "engine/r-34"},
		{"r-340-a1", "engine/r-34"},
		{"r-34-a1", "task/r-34"},
	} {
		t.Run(tc.mark, func(t *testing.T) {
			r := remote.repos(t)
			clone := syncTaskRepo(t, r)
			mustGit(t, clone.Path, "branch", "task/r-34", tip)
			if tc.mark != "" {
				mustGit(t, clone.Path, "config", "branch.task/r-34.engineRun", tc.mark)
			}
			wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "r-34-a2")
			if err != nil || wt.Branch != tc.want {
				t.Fatalf("compatibility checkout: %+v, %v; want %s", wt, err, tc.want)
			}
		})
	}
}

func TestTaskRollbackRunsReleaseOnlyForTheOriginalCheckoutAndTip(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	previous := remote.commit(t, "main", "base", "base", 0o644)
	remote.commit(t, "main", "change", "change", 0o644)
	for _, tc := range []string{"unchanged", "moved tip", "replacement checkout"} {
		t.Run(tc, func(t *testing.T) { taskRollback(t, remote, previous, tc) })
	}
}

func taskRollback(t *testing.T, remote remoteFixture, previous, tc string) {
	t.Helper()
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	dev := filepath.Join(clone.Path, "dev")
	if err := os.WriteFile(dev, []byte("#!/bin/sh\necho 'worktree release'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if tc == "moved tip" {
		mustGit(t, clone.Path, "update-ref", "refs/heads/"+wt.Branch, previous)
	}
	if tc == "replacement checkout" {
		mustGit(t, clone.Path, "worktree", "move", wt.Path, filepath.Join(t.TempDir(), "replacement"))
	}
	called := false
	r.Teardown = func(dir string, _ []string, name string, args ...string) (string, error) {
		called = true
		if dir != clone.Path || name != dev || strings.Join(args, " ") != "worktree release "+wt.Branch {
			return "", errors.New("unexpected teardown invocation")
		}
		mustGit(t, clone.Path, "worktree", "remove", wt.Path)
		return "", nil
	}
	err = r.RemoveWorktree(clone, wt)
	if tc == "unchanged" {
		if err != nil || !called || r.exists(clone.Path, "refs/heads/"+wt.Branch) {
			t.Fatalf("release called %v, cleanup %v", called, err)
		}
	} else if called || err == nil || !strings.Contains(err.Error(), "resources it provisioned may remain") {
		t.Fatalf("changed checkout triggered repo release %v or omitted leftovers: %v", called, err)
	}
}

func TestTaskRollbackKeepsASecondCheckoutOnTheSameBranch(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	dev := filepath.Join(clone.Path, "dev")
	if err := os.WriteFile(dev, []byte("#!/bin/sh\necho 'worktree release'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "z-second-checkout")
	mustGit(t, clone.Path, "worktree", "add", "--force", other, wt.Branch)
	paths, err := r.worktreesOf(clone, wt.Branch)
	if err != nil || len(paths) != 2 || paths[0] != wt.Path || !samePath(t, paths[1], other) {
		t.Fatalf("want original checkout first and second checkout last: %v, %v", paths, err)
	}
	var refusal *BranchTakenError
	if _, err := r.CreateTaskWorktree(clone, 12, 34, wt.Branch, ""); !errors.As(err, &refusal) {
		t.Fatalf("ambiguous resume: %v", err)
	}
	r.Teardown = func(string, []string, string, ...string) (string, error) {
		t.Fatal("called the repo hook with an ambiguous checkout")
		return "", nil
	}
	if err := r.RemoveWorktree(clone, wt); err == nil || !strings.Contains(err.Error(), "resources it provisioned may remain") {
		t.Fatalf("cleanup should report the retained checkout and skipped teardown: %v", err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatalf("original checkout should be gone: %v", err)
	}
	if tip := mustGit(t, other, "rev-parse", "refs/heads/"+wt.Branch); tip != wt.ClaimedTip {
		t.Errorf("second checkout's branch is at %s, want %s", tip, wt.ClaimedTip)
	}
}
