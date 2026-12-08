package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TreeLayout is a worktree of engine's clone as git's pointer files name it,
// with no symbolic link in a path.
type TreeLayout struct {
	Clone, Dir string
	// GitDir is the worktree's git folder, under the clone's.
	GitDir string
	// Others are the clone's other worktrees and their git folders.
	Others []string
}

// ReadTree reads the layout of dir, a worktree of clone outside it. It
// refuses one whose .git is not a file naming a git folder under the
// clone's, or whose git folder does not name the clone's as its common one:
// git run there would read config that is not the clone's.
func ReadTree(dir, clone string) (TreeLayout, error) {
	var t TreeLayout
	var err error
	if t.Dir, err = filepath.EvalSymlinks(dir); err != nil {
		return t, err
	}
	if t.Clone, err = filepath.EvalSymlinks(clone); err != nil {
		return t, err
	}
	if within(t.Clone, t.Dir) || within(t.Dir, t.Clone) {
		return t, fmt.Errorf("%s is not a worktree outside engine's clone %s", dir, clone)
	}
	common := filepath.Join(t.Clone, ".git")
	t.GitDir, err = pointer(filepath.Join(t.Dir, ".git"), "gitdir: ")
	if err != nil {
		return t, fmt.Errorf("%s is not a worktree of engine's clone: %w", dir, err)
	}
	if filepath.Dir(t.GitDir) != filepath.Join(common, "worktrees") {
		return t, fmt.Errorf("%s names git folder %s, not one under %s", dir, t.GitDir, common)
	}
	if c, err := pointer(filepath.Join(t.GitDir, "commondir"), ""); err != nil || c != common {
		return t, fmt.Errorf("the git folder %s of %s does not name %s as its common one", t.GitDir, dir, common)
	}
	entries, err := os.ReadDir(filepath.Dir(t.GitDir))
	if err != nil {
		return t, err
	}
	for _, e := range entries {
		other := filepath.Join(filepath.Dir(t.GitDir), e.Name())
		if other == t.GitDir {
			continue
		}
		t.Others = append(t.Others, other)
		if file, err := pointer(filepath.Join(other, "gitdir"), ""); err == nil {
			t.Others = append(t.Others, filepath.Dir(file))
		}
	}
	return t, nil
}

// pointer reads the path a git pointer file holds after prefix, made
// absolute from the file's folder, with no symbolic link in it.
func pointer(file, prefix string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	p, ok := strings.CutPrefix(strings.TrimSpace(string(data)), prefix)
	if !ok || p == "" {
		return "", fmt.Errorf("%s does not name a git folder", file)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(file), p)
	}
	return filepath.EvalSymlinks(p)
}
