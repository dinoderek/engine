package hostops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

// keyedSpawned is a keyed spawn of r-7 on a real tmux server and real git,
// whose session has started.
func keyedSpawned(t *testing.T) (Deps, Spawned, home) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	h := newHome(t, "mac")
	keyedHome(t, h, "hide")
	d := Deps{Run: realGit, Exec: session.Exec, Tmux: privateTmux(t), Home: h.dir, Getenv: os.Getenv, Now: fixedNow,
		BaseURL: "file://" + bareRemote(t), JoinRemote: true}
	if _, err := SyncRepo(d, "o/r"); err != nil {
		t.Fatal(err)
	}
	req := keyedRequest("k")
	got, err := Spawn(d, req)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the session to start", func() bool { _, err := os.Stat(filepath.Join(h.dir, "bin", "session.login")); return err == nil })
	return d, got, h
}

// A done keyed run's worktree is removed only when it is clean, as git's
// own check finds in the run's sandbox, and its .git still names the
// clone's git folder: otherwise it is kept, and the repo's release does not
// run, since git outside the sandbox would read what the session wrote.
func TestReleaseKeyedWorktree(t *testing.T) {
	for _, c := range []struct {
		name   string
		edit   func(t *testing.T, wt string)
		want   []string
		intact bool
	}{
		{"untracked", func(t *testing.T, wt string) { write(t, filepath.Join(wt, "new"), "x", 0o644) },
			[]string{"has changes or untracked files, so it is kept"}, true},
		{"a .git folder", func(t *testing.T, wt string) {
			must(t, os.Remove(filepath.Join(wt, ".git")))
			write(t, filepath.Join(wt, ".git", "config"), "[core]\n\tfsmonitor = /bin/false\n", 0o644)
		}, []string{"the repo's worktree release did not run", "is not a worktree of engine's clone"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, got, h := keyedSpawned(t)
			c.edit(t, got.Worktree)
			rel, err := Release(d, "r-7", RunDone, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range c.want {
				if !strings.Contains(rel.Note, w) {
					t.Errorf("note %q lacks %q", rel.Note, w)
				}
			}
			if _, err := os.Stat(got.Worktree); err != nil || !rel.WorktreeKept || rel.BranchDeleted {
				t.Errorf("release %+v; the worktree: %v", rel, err)
			}
			contained, _ := os.ReadFile(filepath.Join(h.dir, "bin", "contained"))
			if strings.Contains(string(contained), " -- git status") != c.intact {
				t.Errorf("engine's git in the sandbox:\n%s", contained)
			}
		})
	}
}

// A keyed run on a harness that cannot run on a key runs no git.
func TestKeyedRunRefusesAnUnkeyedHarness(t *testing.T) {
	h := newHome(t, "mac")
	d := Deps{Run: noGit(t), Home: h.dir}
	if _, err := keyedRun(d, session.Record{RunID: "r-7-1", Harness: "claude", APIKeyName: "k"}, "/c"); err == nil ||
		!strings.Contains(err.Error(), `harness "claude" cannot run`) {
		t.Errorf("err %v", err)
	}
}

func must(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}
