package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tree lays out a clone and its worktrees task-r-7 and task-r-8, as git
// leaves them, under a folder with no symbolic link in its path.
func tree(t *testing.T) (clone, dir string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clone = filepath.Join(root, "clone")
	for _, name := range []string{"task-r-7", "task-r-8"} {
		wt, admin := filepath.Join(root, "clone-worktrees", name), filepath.Join(clone, ".git", "worktrees", name)
		for path, content := range map[string]string{filepath.Join(wt, ".git"): "gitdir: " + admin + "\n",
			filepath.Join(admin, "gitdir"): wt + "/.git\n", filepath.Join(admin, "commondir"): "../..\n"} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return clone, filepath.Join(root, "clone-worktrees", "task-r-7")
}

// ReadTree reads a worktree's git folder and the clone's other worktrees,
// and refuses a worktree whose git would read config that is not the
// clone's.
func TestReadTree(t *testing.T) {
	clone, dir := tree(t)
	got, err := ReadTree(dir, clone)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(clone, ".git", "worktrees", "task-r-8")
	if got.Dir != dir || got.Clone != clone || got.GitDir != filepath.Join(clone, ".git", "worktrees", "task-r-7") ||
		!slices.Equal(got.Others, []string{other, filepath.Join(filepath.Dir(dir), "task-r-8")}) {
		t.Errorf("layout %+v", got)
	}
	for _, c := range []struct {
		name string
		edit func(t *testing.T, clone, dir string) (string, string)
		want string
	}{
		{"a .git folder", func(t *testing.T, clone, dir string) (string, string) {
			must(t, os.Remove(dir+"/.git"), os.Mkdir(dir+"/.git", 0o755))
			return dir, clone
		}, "is not a worktree of engine's clone"},
		{"no gitdir line", func(t *testing.T, clone, dir string) (string, string) {
			must(t, os.WriteFile(dir+"/.git", []byte("x\n"), 0o644))
			return dir, clone
		}, "does not name a git folder"},
		{"a git folder elsewhere", func(t *testing.T, clone, dir string) (string, string) {
			must(t, os.WriteFile(dir+"/.git", []byte("gitdir: "+clone+"/.git\n"), 0o644))
			return dir, clone
		}, "not one under"},
		{"no commondir", func(t *testing.T, clone, dir string) (string, string) {
			must(t, os.Remove(clone+"/.git/worktrees/task-r-7/commondir"))
			return dir, clone
		}, "/.git as its common one"},
		{"another commondir", func(t *testing.T, clone, dir string) (string, string) {
			must(t, os.WriteFile(clone+"/.git/worktrees/task-r-7/commondir", []byte(".\n"), 0o644))
			return dir, clone
		}, "as its common one"},
		{"no worktree", func(t *testing.T, clone, dir string) (string, string) { return dir + "-gone", clone }, "no such file"},
		{"inside the clone", func(t *testing.T, clone, _ string) (string, string) {
			must(t, os.Mkdir(clone+"/sub", 0o755))
			return clone + "/sub", clone
		}, "is not a worktree outside engine's clone"},
		{"no clone", func(t *testing.T, clone, dir string) (string, string) { return dir, clone + "-gone" }, "no such file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			clone, dir := tree(t)
			d, cl := c.edit(t, clone, dir)
			if _, err := ReadTree(d, cl); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, want %q", err, c.want)
			}
		})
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
