package harnesstest

import (
	"os"
	"path/filepath"
	"testing"
)

// Worktree lays out under root, as git leaves them, engine's clone and two
// of its worktrees beside it, task-r-7 and task-r-8, and returns the clone
// and task-r-7. It writes only git's pointer files, so it needs no git.
func Worktree(t *testing.T, root string) (clone, dir string) {
	t.Helper()
	clone = filepath.Join(root, "clone")
	for _, name := range []string{"task-r-7", "task-r-8"} {
		wt := filepath.Join(root, "clone-worktrees", name)
		admin := filepath.Join(clone, ".git", "worktrees", name)
		files := map[string]string{
			filepath.Join(wt, ".git"):         "gitdir: " + admin + "\n",
			filepath.Join(admin, "gitdir"):    filepath.Join(wt, ".git") + "\n",
			filepath.Join(admin, "commondir"): "../..\n",
		}
		for path, content := range files {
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
