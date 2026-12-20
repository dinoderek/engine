package hostops

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

// continuityHome is a home on its own private tmux server that runs the
// fake claude, controlling o/r at remote.
func continuityHome(t *testing.T, remote string) Deps {
	t.Helper()
	h := newHome(t, "mac")
	write(t, h.bin, fakeClaude, 0o755)
	return Deps{Run: realGit, Exec: session.Exec, Tmux: privateTmux(t), Home: h.dir, Getenv: func(string) string { return "" },
		Now: fixedNow, BaseURL: remote}
}

// controlRequest is task 7 of plan 3's control dispatch as run runID, from
// remote, resuming when an earlier run worked on it.
func controlRequest(remote, runID string, resume bool) ControlRequest {
	r := ControlRequest{Spawn: request(), URL: "http://127.0.0.1:7331", Credential: strings.Repeat("a", 64), Attempt: "a9",
		Remote: remote, TaskPlan: 3}
	r.Spawn.RunID, r.Spawn.Resume = runID, resume
	if resume {
		r.Branch = "engine/p3-t7"
	}
	return r
}

// commitIn commits a new file named name in dir and returns the head.
func commitIn(t *testing.T, dir, name string) string {
	t.Helper()
	write(t, filepath.Join(dir, name), name+"\n", 0o644)
	mustGit(t, dir, "add", name)
	mustGit(t, dir, "commit", "--quiet", "-m", name)
	head, err := realGit(dir, nil, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(head)
}

// originTip is the tip of branch on the bare remote.
func originTip(t *testing.T, bare, branch string) string {
	t.Helper()
	tip, err := realGit(bare, nil, "git", "rev-parse", "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(tip)
}

// A session restarted in place: its replacement is refused while the old
// window is open; the moved release pushes the branch without force,
// closes the window and reports the head; the replacement then opens on the
// same tmux server, on a head that contains it.
func TestRealRestartClosesTheOldWindowBeforeTheNewOneOpens(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base := bareRemote(t)
	remote := "file://" + filepath.Join(base, "o", "r.git")
	d := continuityHome(t, "file://"+base)
	first, err := ControlSpawn(d, controlRequest(remote, "r-7-20260102T030405Z", false))
	if err != nil {
		t.Fatal(err)
	}
	head := commitIn(t, first.Worktree, "work.txt")
	next := controlRequest(remote, "r-7-20260102T040405Z", true)
	next.Contains = head
	if _, err := ControlSpawn(d, next); err == nil || !strings.Contains(err.Error(), "already has a window r-7") {
		t.Fatalf("the replacement beside the open window: %v", err)
	}
	rel, err := Release(d, "r-7", RunMoved, "")
	if err != nil || !rel.WindowClosed || !rel.Pushed || rel.Unpushed != "" || rel.Head != head || !rel.WorktreeKept {
		t.Fatalf("released %+v, %v", rel, err)
	}
	if got := originTip(t, filepath.Join(base, "o", "r.git"), "engine/p3-t7"); got != head {
		t.Fatalf("origin's branch at %s, want %s", got, head)
	}
	windows, err := d.Tmux.Windows()
	if err != nil || len(windows) != 0 {
		t.Fatalf("windows after the release: %+v, %v", windows, err)
	}
	again, err := ControlSpawn(d, next)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := realGit(again.Worktree, nil, "git", "rev-parse", "HEAD"); strings.TrimSpace(got) != head || again.Branch != "engine/p3-t7" {
		t.Fatalf("the replacement opened at %s on %s", got, again.Branch)
	}
}

// A move whose push origin refuses never forces it: origin keeps the
// commit it has, the release says what it lacks, and a replacement on
// another host, whose head cannot contain the old one's, is refused before
// its window opens.
func TestRealMoveNeverForcesAPushAndRefusesALostHead(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base := bareRemote(t)
	bare := filepath.Join(base, "o", "r.git")
	remote := "file://" + bare
	old := continuityHome(t, "file://"+base)
	first, err := ControlSpawn(old, controlRequest(remote, "r-7-20260102T030405Z", false))
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, first.Worktree, "push", "--quiet", "origin", "engine/p3-t7")
	// Someone else moves origin's branch on; the old session commits apart.
	other := t.TempDir()
	mustGit(t, other, "clone", "--quiet", "--branch", "engine/p3-t7", bare, ".")
	theirs := commitIn(t, other, "theirs.txt")
	mustGit(t, other, "push", "--quiet", "origin", "engine/p3-t7")
	ours := commitIn(t, first.Worktree, "ours.txt")
	rel, err := Release(old, "r-7", RunMoved, "")
	if err != nil || rel.Pushed || rel.Head != ours || !strings.Contains(rel.Unpushed, "1 commit on engine/p3-t7, as the push failed") {
		t.Fatalf("released %+v, %v", rel, err)
	}
	if got := originTip(t, bare, "engine/p3-t7"); got != theirs {
		t.Fatalf("origin's branch at %s, want %s: the push was forced", got, theirs)
	}
	moved := continuityHome(t, "file://"+base)
	next := controlRequest(remote, "r-7-20260102T040405Z", true)
	next.Contains = rel.Head
	_, err = ControlSpawn(moved, next)
	var refused *RefusedError
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "branch continuity") || !strings.Contains(refused.Reason, ours) {
		t.Fatalf("a replacement without the old head: %v", err)
	}
	if windows, err := moved.Tmux.Windows(); err != nil || len(windows) != 0 {
		t.Fatalf("windows after the refusal: %+v, %v", windows, err)
	}
	next.Contains = theirs
	if _, err := ControlSpawn(moved, next); err != nil {
		t.Fatalf("a replacement on origin's head: %v", err)
	}
}
