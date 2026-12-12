package session

import (
	"fmt"
	"strings"
)

// worktreeOf returns the first checkout of branch, or an empty path.
func (r Repos) worktreeOf(clone Clone, branch string) (string, error) {
	paths, err := r.worktreesOf(clone, branch)
	if len(paths) > 0 {
		return paths[0], err
	}
	return "", err
}

func (r Repos) taskWorktreeOf(clone Clone, branch string) (string, error) {
	paths, err := r.worktreesOf(clone, branch)
	switch len(paths) {
	case 0:
		return "", err
	case 1:
		return paths[0], nil
	default:
		return "", taken("branch %s is checked out in multiple worktrees: %s", branch, strings.Join(paths, ", "))
	}
}

func (r Repos) worktreesOf(clone Clone, branch string) ([]string, error) {
	out, err := r.git(clone.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	var paths []string
	path := ""
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			path = p
		}
		if line == "branch refs/heads/"+branch {
			paths = append(paths, path)
		}
	}
	return paths, nil
}
