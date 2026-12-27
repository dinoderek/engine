package hostops

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

// droppedRun is task 7's session in real git and tmux, whose worktree has a
// commit origin lacks.
type droppedRun struct {
	d              Deps
	bare           string
	worktree, head string
}

const droppedBranch = "engine/p3-t7"

func newDroppedRun(t *testing.T) droppedRun {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base := bareRemote(t)
	r := droppedRun{d: continuityHome(t, "file://"+base), bare: filepath.Join(base, "o", "r.git")}
	spawned, err := ControlSpawn(r.d, controlRequest("file://"+r.bare, "r-7-20260102T030405Z", false))
	if err != nil {
		t.Fatal(err)
	}
	r.worktree, r.head = spawned.Worktree, commitIn(t, spawned.Worktree, "work.txt")
	return r
}

func (r droppedRun) release(t *testing.T) Released {
	t.Helper()
	got, err := Release(r.d, "r-7", RunDropped, "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// kept reports whether the worktree and the local branch are both there, and
// gone whether neither is.
func (r droppedRun) kept(t *testing.T) (kept, gone bool) {
	t.Helper()
	_, statErr := os.Stat(r.worktree)
	clone, err := session.Repos{Home: r.d.Home, Control: true}.Path(session.Repo{Owner: "o", Name: "r"})
	if err != nil {
		t.Fatal(err)
	}
	_, refErr := realGit(clone, nil, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+droppedBranch)
	return statErr == nil && refErr == nil, statErr != nil && refErr != nil
}

// refusePushes makes the bare origin refuse every push.
func (r droppedRun) refusePushes(t *testing.T) {
	t.Helper()
	write(t, filepath.Join(r.bare, "hooks", "pre-receive"), "#!/bin/sh\necho no pushes >&2\nexit 1\n", 0o755)
}

// Every commit is on origin before the worktree goes, the window is closed,
// and origin keeps the branch. A second release does nothing more, and a
// reopened task's session starts from origin's branch.
func TestRealDroppedReleasePushesThenRemovesTheWorktree(t *testing.T) {
	t.Parallel()
	r := newDroppedRun(t)
	plain, atRemoval := r.d, ""
	r.d.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "git" && len(args) > 1 && args[0] == "worktree" && args[1] == "remove" {
			atRemoval = originTip(t, r.bare, droppedBranch)
		}
		return realGit(dir, env, name, args...)
	}
	got := r.release(t)
	if !got.WindowClosed || !got.Pushed || got.Unpushed != "" || got.WorktreeKept || !got.BranchDeleted || got.Note != "" {
		t.Fatalf("released %+v", got)
	}
	if _, gone := r.kept(t); !gone || atRemoval != r.head || originTip(t, r.bare, droppedBranch) != r.head {
		t.Fatalf("gone %t; origin held %q as the worktree went, want %s", gone, atRemoval, r.head)
	}
	if again := r.release(t); again.WindowClosed || again.WorktreeKept || again.BranchDeleted || again.Unpushed != "" || again.Note != "" {
		t.Errorf("a second release: %+v", again)
	}
	next, err := ControlSpawn(plain, controlRequest("file://"+r.bare, "r-7-20260102T040405Z", true))
	if err != nil {
		t.Fatal(err)
	}
	if head, _ := realGit(next.Worktree, nil, "git", "rev-parse", "HEAD"); strings.TrimSpace(head) != r.head || next.Branch != droppedBranch {
		t.Errorf("the next session opened at %s on %s", head, next.Branch)
	}
}

// Anything origin lacks keeps the worktree and the branch, and is said.
func TestRealDroppedReleaseKeepsWhatOriginLacks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change      func(t *testing.T, r droppedRun)
		says        string
		uncommitted bool
	}{
		"uncommitted changes": {func(t *testing.T, r droppedRun) { write(t, filepath.Join(r.worktree, "notes.txt"), "x", 0o644) },
			"uncommitted changes in ", true},
		"a refused push": {func(t *testing.T, r droppedRun) { r.refusePushes(t) }, "the branch " + droppedBranch + ", as the push failed", false},
		"a branch deleted on origin, and a refused push": {func(t *testing.T, r droppedRun) {
			mustGit(t, r.worktree, "push", "--quiet", "origin", droppedBranch)
			mustGit(t, r.bare, "update-ref", "-d", "refs/heads/"+droppedBranch)
			r.refusePushes(t)
		}, "the branch " + droppedBranch, false},
		"a diverged origin": {func(t *testing.T, r droppedRun) {
			mustGit(t, r.worktree, "push", "--quiet", "origin", droppedBranch)
			mustGit(t, r.worktree, "commit", "--quiet", "--amend", "-m", "again")
		}, "1 commit on " + droppedBranch, false},
		"a detached commit": {func(t *testing.T, r droppedRun) {
			mustGit(t, r.worktree, "checkout", "--quiet", "--detach")
			commitIn(t, r.worktree, "aside.txt")
		}, "1 commit checked out in ", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newDroppedRun(t)
			c.change(t, r)
			got := r.release(t)
			if !strings.Contains(got.Unpushed, c.says) || got.OnlyUncommitted != c.uncommitted || !got.WorktreeKept || got.Worktree != r.worktree || got.BranchDeleted {
				t.Errorf("released %+v, want it to say %q", got, c.says)
			}
			if kept, _ := r.kept(t); !kept {
				t.Error("the worktree or its branch is gone")
			}
		})
	}
}

// An origin that cannot be read proves nothing: the release fails, to be
// tried again, and keeps everything.
func TestRealDroppedReleaseFailsWhileOriginIsUnread(t *testing.T) {
	t.Parallel()
	r := newDroppedRun(t)
	r.d.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if args[0] == "ls-remote" || args[0] == "push" {
			return "", errors.New("could not read from remote")
		}
		return realGit(dir, env, name, args...)
	}
	if got, err := Release(r.d, "r-7", RunDropped, ""); err == nil || !strings.Contains(err.Error(), "could not read from remote") {
		t.Errorf("released %+v, %v", got, err)
	}
	if kept, _ := r.kept(t); !kept {
		t.Error("the worktree or its branch is gone")
	}
}

// The repo's own release runs, but only once origin has everything.
func TestADroppedReleaseRunsTheReposOwnOnlyWhenOriginHasAll(t *testing.T) {
	t.Parallel()
	for _, dirty := range []bool{false, true} {
		m := newMergedRun(t)
		write(t, filepath.Join(m.clone, "dev"), "#!/bin/sh\n", 0o755)
		if dirty {
			write(t, filepath.Join(m.worktree, "notes.txt"), "x", 0o644)
		}
		f := &teardown{usage: releaseUsage, fail: errors.New("no answer")}
		m.d.Probe, m.d.Teardown = f.probe, f.run
		r, err := Release(m.d, "r-7", RunDropped, "")
		if err != nil || r.WorktreeKept != dirty || r.RepoReleased == dirty || (len(f.released) == 1) == dirty || strings.Contains(r.Note, "no answer") == dirty {
			t.Errorf("dirty %t: released %+v, teardown %v, %v", dirty, r, f.released, err)
		}
	}
}

// A repo's own release that removes the worktree itself leaves nothing kept,
// and the local branch still goes.
func TestRealDroppedReleaseWhoseRepoRemovesTheWorktree(t *testing.T) {
	t.Parallel()
	m := newMergedRun(t)
	write(t, filepath.Join(m.clone, "dev"), "#!/bin/sh\n", 0o755)
	m.d.Probe = (&teardown{usage: releaseUsage}).probe
	m.d.Teardown = func(string, []string, string, ...string) (string, error) {
		return realGit(m.clone, nil, "git", "worktree", "remove", m.worktree)
	}
	r, err := Release(m.d, "r-7", RunDropped, "")
	if err != nil || !r.RepoReleased || r.WorktreeKept || !r.BranchDeleted || r.Note != "" || m.branchExists() {
		t.Errorf("released %+v, %v; branch there %t", r, err, m.branchExists())
	}
}

// A second drop saves the session again before it cleans up: with the branch
// and the worktree gone, the host says so. One that keeps either does not.
func TestRealSaveAfterADroppedReleaseFindsNothingThere(t *testing.T) {
	t.Parallel()
	r := newDroppedRun(t)
	save := func() Released {
		t.Helper()
		got, err := Release(r.d, "r-7", RunMoved, "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := save(); got.Gone || !got.Pushed {
		t.Errorf("with both there: %+v", got)
	}
	mustGit(t, r.worktree, "checkout", "--quiet", "--detach")
	mustGit(t, r.worktree, "branch", "-D", droppedBranch)
	if got := save(); got.Gone || got.Unpushed == "" {
		t.Errorf("with only the worktree there: %+v", got)
	}
	r.release(t)
	if got := save(); !got.Gone {
		t.Errorf("with neither there: %+v", got)
	}
}

// A host with no record of the session says so, rather than claim that its
// worktree went.
func TestRealDroppedReleaseWithNoRunRecordedSaysSo(t *testing.T) {
	t.Parallel()
	r := newDroppedRun(t)
	run, ok, err := session.LatestRun(r.d.Home, "r-7")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := os.RemoveAll(run.Dir); err != nil {
		t.Fatal(err)
	}
	if got := r.release(t); !strings.Contains(got.Note, "no run of r-7 is recorded here") {
		t.Errorf("released %+v", got)
	}
	if kept, _ := r.kept(t); !kept {
		t.Error("the worktree or its branch is gone")
	}
}
