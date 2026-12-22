package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskBranchNames(t *testing.T) {
	t.Parallel()
	base := TaskBranchName(12, 34)
	if want := "engine/p12-t34"; base != want {
		t.Fatalf("branch %q, want %q", base, want)
	}
	for _, tt := range []struct {
		taken map[string]bool
		want  string
	}{
		{nil, base},
		{map[string]bool{base: true}, base + "-2"},
		{map[string]bool{base: true, base + "-2": true, base + "-4": true}, base + "-3"},
	} {
		if got := firstFreeBranch(base, tt.taken); got != tt.want {
			t.Errorf("with %v taken, chose %s, want %s", tt.taken, got, tt.want)
		}
	}
}

func TestFirstTaskWorktreeSkipsBranchesMadeByHand(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	base := TaskBranchName(12, 34)
	mustGit(t, remote.work, "branch", base, tip)
	mustGit(t, remote.work, "push", "origin", base)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	mustGit(t, clone.Path, "branch", base, tip)
	mustGit(t, clone.Path, "config", "branch."+base+".engineRun", "r-34-a1")
	for _, suffix := range []string{"-2", "-3"} {
		wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
		if err != nil || wt.Branch != base+suffix || !wt.NewBranch || wt.Adopted {
			t.Fatalf("first launch with collision: %+v, %v", wt, err)
		}
		if got := mustGit(t, wt.Path, "rev-parse", "HEAD"); got != tip {
			t.Errorf("worktree head %s, want default tip %s", got, tip)
		}
		if suffix == "-2" {
			mustGit(t, clone.Path, "worktree", "remove", wt.Path)
			mustGit(t, clone.Path, "branch", "-D", wt.Branch)
			mustGit(t, remote.work, "branch", base+"-2", tip)
			mustGit(t, remote.work, "push", "origin", base+"-2")
			clone = syncTaskRepo(t, r)
		}
	}
	if got := mustGit(t, clone.Path, "rev-parse", "refs/heads/"+base); got != tip {
		t.Errorf("hand-made branch now at %s, want %s", got, tip)
	}
}

func TestTaskResumesOnlyOnTheRecordedBranch(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	base := TaskBranchName(12, 34)
	recorded := base + "-2"
	mustGit(t, remote.work, "branch", base, tip)
	mustGit(t, remote.work, "checkout", "-b", recorded)
	pushed := remote.commit(t, recorded, "work", "work", 0o644)
	mustGit(t, remote.work, "push", "origin", base)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	if r.exists(clone.Path, "refs/heads/"+recorded) {
		t.Fatal("the fresh clone already has a local task branch")
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, recorded, "")
	if err != nil || wt.Branch != recorded || wt.Head != pushed || !wt.Adopted {
		t.Fatalf("resume from origin: %+v, %v", wt, err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "draft"), []byte("local draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := r.CreateTaskWorktree(clone, 12, 34, recorded, "")
	if err != nil || again.Path != wt.Path || !again.Adopted {
		t.Fatalf("resume existing worktree: %+v, %v", again, err)
	}
	if got := mustGit(t, wt.Path, "status", "--porcelain"); got != "?? draft" {
		t.Errorf("resume changed local work: %q", got)
	}
}

func TestFirstTaskWorktreeRetriesWhenALocalBranchAppearsAfterListing(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	base := TaskBranchName(12, 34)
	created := false
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		out, err := realGit(dir, env, name, args...)
		if !created && args[0] == "for-each-ref" {
			mustGit(t, dir, "branch", base, "origin/main")
			created = true
		}
		return out, err
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err != nil || !created || wt.Branch != base+"-2" || !wt.NewBranch || wt.Adopted {
		t.Fatalf("worktree after a concurrent branch creation: %+v, %v", wt, err)
	}
	if err := r.RemoveWorktree(clone, wt); err != nil {
		t.Fatal(err)
	}
	if !r.exists(clone.Path, "refs/heads/"+base) || r.exists(clone.Path, "refs/heads/"+wt.Branch) {
		t.Fatal("failed-launch cleanup must remove only the branch Engine claimed")
	}
}

func TestFirstTaskWorktreeReportsABlockedBranchNamespace(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	mustGit(t, remote.work, "branch", "engine", tip)
	mustGit(t, remote.work, "push", "origin", "engine")
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	if _, err := r.CreateTaskWorktree(clone, 12, 34, "", ""); err == nil || !strings.Contains(err.Error(), "refs/remotes/origin/engine blocks the engine/ branch namespace") {
		t.Errorf("blocked branch namespace: %v", err)
	}
}

func TestFailedTaskWorktreeAddReleasesTheClaim(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if args[0] == "worktree" && args[1] == "add" {
			return "", errors.New("worktree could not be added")
		}
		return realGit(dir, env, name, args...)
	}
	if _, err := r.CreateTaskWorktree(clone, 12, 34, "", ""); err == nil || !strings.Contains(err.Error(), "worktree could not be added") {
		t.Errorf("failed add returned %v", err)
	}
	if r.exists(clone.Path, "refs/heads/"+TaskBranchName(12, 34)) {
		t.Fatal("failed worktree add left the claimed branch behind")
	}
}

func TestFailedTaskWorktreeAddKeepsAnotherCheckoutsDraft(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	branch := TaskBranchName(12, 34)
	external := filepath.Join(t.TempDir(), "hand-made-worktree")
	draft := filepath.Join(external, "draft")
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if args[0] == "worktree" && args[1] == "add" {
			mustGit(t, dir, "worktree", "add", "--quiet", external, branch)
			if err := os.WriteFile(draft, []byte("keep my draft"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return realGit(dir, env, name, args...)
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err == nil || wt.Created || !strings.Contains(err.Error(), external) {
		t.Fatalf("failed worktree creation: %+v, %v", wt, err)
	}
	if err := r.RemoveWorktree(clone, wt); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(draft); err != nil || string(got) != "keep my draft" {
		t.Fatalf("external draft after cleanup: %q, %v", got, err)
	}
}

func TestTaskCheckoutAndCleanupKeepAChangedClaim(t *testing.T) {
	t.Parallel()
	t.Run("during checkout", func(t *testing.T) { raceClaimedRef(t, true) })
	t.Run("after checkout", func(t *testing.T) { raceClaimedRef(t, false) })
}

func raceClaimedRef(t *testing.T, duringCheckout bool) {
	t.Helper()
	remote := newRemote(t, "main")
	base := remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	branch := TaskBranchName(12, 34)
	ref := "refs/heads/" + branch
	tree := mustGit(t, clone.Path, "rev-parse", base+"^{tree}")
	updated := mustGit(t, clone.Path, "commit-tree", tree, "-p", base, "-m", "concurrent work")
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if duringCheckout && args[0] == "worktree" && args[1] == "add" {
			mustGit(t, dir, "update-ref", ref, updated)
		}
		return realGit(dir, env, name, args...)
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if duringCheckout && (err == nil || wt.Created || !strings.Contains(err.Error(), "kept branch")) {
		t.Fatalf("changed ref during checkout: %+v, %v", wt, err)
	}
	if !duringCheckout {
		if err != nil || !wt.Created {
			t.Fatalf("worktree over the original ref: %+v, %v", wt, err)
		}
		mustGit(t, clone.Path, "update-ref", ref, updated)
	}
	if err := r.RemoveWorktree(clone, wt); !duringCheckout && (err == nil || !strings.Contains(err.Error(), "moved after engine opened it")) {
		t.Fatalf("cleanup of changed branch: %v", err)
	}
	if got := mustGit(t, clone.Path, "rev-parse", ref); got != updated {
		t.Errorf("changed branch at %s, want %s", got, updated)
	}
	if path, err := r.worktreeOf(clone, branch); err != nil || path == "" {
		t.Errorf("checkout of changed branch: %q, %v", path, err)
	}
}

func TestRecordedBranchBlockedByLocalRefIsRefused(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	base := remote.commit(t, "main", "base", "base", 0o644)
	branch := TaskBranchName(12, 34)
	mustGit(t, remote.work, "branch", branch, base)
	mustGit(t, remote.work, "push", "origin", branch)
	for _, blocker := range []string{"engine", branch + "/child"} {
		t.Run(blocker, func(t *testing.T) {
			r := remote.repos(t)
			clone := syncTaskRepo(t, r)
			mustGit(t, clone.Path, "branch", blocker, base)
			var refusal *BranchTakenError
			if _, err := r.CreateTaskWorktree(clone, 12, 34, branch, ""); !errors.As(err, &refusal) || !strings.Contains(refusal.Reason, "blocked by local ref refs/heads/"+blocker) {
				t.Errorf("recorded branch blocked by %s: %v", blocker, err)
			}
		})
	}
}

func TestTaskCleanupKeepsARefMovedImmediatelyBeforeDeletion(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	previous := remote.commit(t, "main", "base", "base", 0o644)
	remote.commit(t, "main", "change", "change", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + wt.Branch
	moved := false
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "git" && len(args) >= 2 && args[0] == "update-ref" && args[1] == "-d" {
			mustGit(t, dir, "update-ref", ref, previous)
			moved = true
		}
		return realGit(dir, env, name, args...)
	}
	if err := r.RemoveWorktree(clone, wt); err == nil || !moved {
		t.Fatalf("cleanup should retain the moved ref: %v", err)
	}
	if got := mustGit(t, clone.Path, "rev-parse", ref); got != previous {
		t.Errorf("moved branch at %s, want %s", got, previous)
	}
}

func TestTaskCleanupDoesNotDeleteASymbolicRefsTarget(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	mustGit(t, clone.Path, "branch", "precious", tip)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err != nil {
		t.Fatal(err)
	}
	redirected := false
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "git" && len(args) >= 2 && args[0] == "update-ref" && args[1] == "-d" {
			mustGit(t, dir, "symbolic-ref", "refs/heads/"+wt.Branch, "refs/heads/precious")
			redirected = true
		}
		return realGit(dir, env, name, args...)
	}
	if err := r.RemoveWorktree(clone, wt); !redirected {
		t.Fatalf("did not reach ref deletion: %v", err)
	}
	if got := mustGit(t, clone.Path, "rev-parse", "refs/heads/precious"); got != tip {
		t.Errorf("symbolic ref target at %s, want %s", got, tip)
	}
}

func TestFailedTaskResumeKeepsNewEditsAndTheRecordedRef(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	branch := TaskBranchName(12, 34)
	mustGit(t, remote.work, "branch", branch, tip)
	mustGit(t, remote.work, "push", "origin", branch)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, branch, "")
	if err != nil || !wt.Created || !wt.Adopted {
		t.Fatalf("resume worktree: %+v, %v", wt, err)
	}
	draft := filepath.Join(wt.Path, "draft")
	if err := os.WriteFile(draft, []byte("keep my draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveWorktree(clone, wt); err == nil {
		t.Fatal("cleanup should keep the dirty checkout")
	}
	if got, err := os.ReadFile(draft); err != nil || string(got) != "keep my draft" {
		t.Fatalf("draft after cleanup: %q, %v", got, err)
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveWorktree(clone, wt); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, clone.Path, "rev-parse", "refs/heads/"+branch); got != tip {
		t.Errorf("recorded branch after cleanup at %s, want %s", got, tip)
	}
}

func TestTaskRefusesRecordedBranchWithUnpushedCommits(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "", "")
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt.Path, "commit", "--allow-empty", "-m", "local work")
	for _, checkedOut := range []bool{true, false} {
		if !checkedOut {
			mustGit(t, clone.Path, "worktree", "remove", wt.Path)
		}
		var refusal *BranchTakenError
		if _, err := r.CreateTaskWorktree(clone, 12, 34, wt.Branch, ""); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "commits that origin lacks") ||
			!strings.HasSuffix(err.Error(), "push them first: git -C "+clone.Path+" push origin "+wt.Branch) {
			t.Errorf("checked out %t, error %v", checkedOut, err)
		}
	}
}

func TestTaskFastForwardsARecordedLocalBranch(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	base := remote.commit(t, "main", "base", "base", 0o644)
	branch := TaskBranchName(12, 34)
	mustGit(t, remote.work, "checkout", "-b", branch)
	tip := remote.commit(t, branch, "work", "work", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	mustGit(t, clone.Path, "branch", branch, base)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, branch, "")
	if err != nil || wt.Head != tip || !wt.Adopted || wt.NewBranch {
		t.Fatalf("fast-forwarding resume: %+v, %v", wt, err)
	}
}

func TestTaskResumeKeepsCommitsWrittenConcurrentlyToTheRecordedRef(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		local bool
	}{
		{"local branch appears", false},
		{"local branch advances", true},
	} {
		t.Run(tc.name, func(t *testing.T) { raceRecordedRef(t, tc.local) })
	}
}

func raceRecordedRef(t *testing.T, local bool) {
	t.Helper()
	remote := newRemote(t, "main")
	base := remote.commit(t, "main", "base", "base", 0o644)
	branch := TaskBranchName(12, 34)
	mustGit(t, remote.work, "checkout", "-b", branch)
	tip := remote.commit(t, branch, "work", "work", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	ref := "refs/heads/" + branch
	tree := mustGit(t, clone.Path, "rev-parse", tip+"^{tree}")
	unpushed := mustGit(t, clone.Path, "commit-tree", tree, "-p", tip, "-m", "external work")
	if local {
		mustGit(t, clone.Path, "branch", branch, base)
	}
	raced := false
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if !local && args[0] == "branch" {
			mustGit(t, dir, "update-ref", ref, unpushed)
			raced = true
		}
		out, err := realGit(dir, env, name, args...)
		if local && !raced && args[0] == "merge-base" {
			mustGit(t, dir, "update-ref", ref, unpushed)
			raced = true
		}
		return out, err
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, branch, "")
	if err == nil || !raced {
		t.Fatalf("concurrent update should refuse the resume: %+v, %v", wt, err)
	}
	// Release using real Git after the external writer has finished.
	r.Run = realGit
	if err := r.RemoveWorktree(clone, wt); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, clone.Path, "rev-parse", ref); got != unpushed {
		t.Errorf("recorded branch moved to %s, want unpushed commit %s", got, unpushed)
	}
}

func TestTaskWorktreesRefuseSymbolicBranchRefs(t *testing.T) {
	t.Parallel()
	t.Run("recorded branch", func(t *testing.T) { refuseTaskAlias(t, true) })
	t.Run("new claim", func(t *testing.T) { refuseTaskAlias(t, false) })
}

func refuseTaskAlias(t *testing.T, resume bool) {
	t.Helper()
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	branch := TaskBranchName(12, 34)
	ref, target := "refs/heads/"+branch, "refs/heads/foreign"
	mustGit(t, clone.Path, "branch", "foreign", tip)
	recorded := ""
	if resume {
		mustGit(t, clone.Path, "symbolic-ref", ref, target)
		recorded = branch
	} else {
		if err := writeExec(filepath.Join(clone.Path, "dev"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		r.Probe = func(dir string, _ []string, _ string, _ ...string) (string, error) {
			mustGit(t, dir, "symbolic-ref", ref, target)
			return "worktree create", nil
		}
	}
	var refusal *BranchTakenError
	if _, err := r.CreateTaskWorktree(clone, 12, 34, recorded, ""); !errors.As(err, &refusal) || !strings.Contains(refusal.Reason, target) {
		t.Fatalf("symbolic task branch: %v", err)
	}
	if path, err := r.worktreeOf(clone, "foreign"); err != nil || path != "" {
		t.Errorf("unrecorded branch got a worktree at %q: %v", path, err)
	}
}

func TestTaskRecreatesOnlyItsRecordedNameWhenBranchIsMissing(t *testing.T) {
	t.Parallel()
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	legacy := legacyBranch(clone.Repo, 34)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, legacy, "")
	if err != nil || wt.Branch != "task/r-34" || !wt.NewBranch {
		t.Fatalf("legacy resume: %+v, %v", wt, err)
	}
}

func syncTaskRepo(t *testing.T, r Repos) Clone {
	t.Helper()
	clone, err := r.Sync(mustRepo(t, "o/r"))
	if err != nil {
		t.Fatal(err)
	}
	return clone
}
