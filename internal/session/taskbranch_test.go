package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskBranchNames(t *testing.T) {
	base := Branch(12, 34)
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
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	base := Branch(12, 34)
	mustGit(t, remote.work, "branch", base, tip)
	mustGit(t, remote.work, "push", "origin", base)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	mustGit(t, clone.Path, "branch", base, tip)
	mustGit(t, clone.Path, "config", "branch."+base+".engineRun", "r-34-a1")
	for _, suffix := range []string{"-2", "-3"} {
		wt, err := r.CreateTaskWorktree(clone, 12, 34, "")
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
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	base := Branch(12, 34)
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
	wt, err := r.CreateTaskWorktree(clone, 12, 34, recorded)
	if err != nil || wt.Branch != recorded || wt.Head != pushed || !wt.Adopted {
		t.Fatalf("resume from origin: %+v, %v", wt, err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "draft"), []byte("local draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := r.CreateTaskWorktree(clone, 12, 34, recorded)
	if err != nil || again.Path != wt.Path || !again.Adopted {
		t.Fatalf("resume existing worktree: %+v, %v", again, err)
	}
	if got := mustGit(t, wt.Path, "status", "--porcelain"); got != "?? draft" {
		t.Errorf("resume changed local work: %q", got)
	}
}

func TestFirstTaskWorktreeRetriesWhenALocalBranchAppearsAfterListing(t *testing.T) {
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	base := Branch(12, 34)
	created := false
	r.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		out, err := realGit(dir, env, name, args...)
		if !created && args[0] == "for-each-ref" {
			mustGit(t, dir, "branch", base, "origin/main")
			created = true
		}
		return out, err
	}
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "")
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
	remote := newRemote(t, "main")
	tip := remote.commit(t, "main", "base", "base", 0o644)
	mustGit(t, remote.work, "branch", "engine", tip)
	mustGit(t, remote.work, "push", "origin", "engine")
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	if _, err := r.CreateTaskWorktree(clone, 12, 34, ""); err == nil || !strings.Contains(err.Error(), "refs/remotes/origin/engine blocks the engine/ branch namespace") {
		t.Errorf("blocked branch namespace: %v", err)
	}
}

func TestFailedTaskWorktreeAddReleasesTheClaim(t *testing.T) {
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
	if _, err := r.CreateTaskWorktree(clone, 12, 34, ""); err == nil || !strings.Contains(err.Error(), "worktree could not be added") {
		t.Errorf("failed add returned %v", err)
	}
	if r.exists(clone.Path, "refs/heads/"+Branch(12, 34)) {
		t.Fatal("failed worktree add left the claimed branch behind")
	}
}

func TestFailedTaskWorktreeAddKeepsAnotherCheckoutsDraft(t *testing.T) {
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	branch := Branch(12, 34)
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
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "")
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

func TestTaskRefusesRecordedBranchWithUnpushedCommits(t *testing.T) {
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, "")
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt.Path, "commit", "--allow-empty", "-m", "local work")
	for _, checkedOut := range []bool{true, false} {
		if !checkedOut {
			mustGit(t, clone.Path, "worktree", "remove", wt.Path)
		}
		var refusal *BranchTakenError
		if _, err := r.CreateTaskWorktree(clone, 12, 34, wt.Branch); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "commits that origin lacks") {
			t.Errorf("checked out %t, error %v", checkedOut, err)
		}
	}
}

func TestTaskFastForwardsARecordedLocalBranch(t *testing.T) {
	remote := newRemote(t, "main")
	base := remote.commit(t, "main", "base", "base", 0o644)
	branch := Branch(12, 34)
	mustGit(t, remote.work, "checkout", "-b", branch)
	tip := remote.commit(t, branch, "work", "work", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	mustGit(t, clone.Path, "branch", branch, base)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, branch)
	if err != nil || wt.Head != tip || !wt.Adopted || wt.NewBranch {
		t.Fatalf("fast-forwarding resume: %+v, %v", wt, err)
	}
}

func TestTaskResumeKeepsCommitsWrittenConcurrentlyToTheRecordedRef(t *testing.T) {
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
	branch := Branch(12, 34)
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
	wt, err := r.CreateTaskWorktree(clone, 12, 34, branch)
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

func TestTaskRecreatesOnlyItsRecordedNameWhenBranchIsMissing(t *testing.T) {
	remote := newRemote(t, "main")
	remote.commit(t, "main", "base", "base", 0o644)
	r := remote.repos(t)
	clone := syncTaskRepo(t, r)
	legacy := LegacyBranch(clone.Repo, 34)
	wt, err := r.CreateTaskWorktree(clone, 12, 34, legacy)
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
