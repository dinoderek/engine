package session

import (
	"fmt"
	"strconv"
	"strings"
)

// Branch is the base name for a task's first branch in a server plan.
func Branch(plan, task int) string {
	return fmt.Sprintf("engine/p%d-t%d", plan, task)
}

// CreateTaskWorktree opens a server task on its recorded branch or chooses
// a free name for its first branch. Only the caller's record authorizes reuse.
func (r Repos) CreateTaskWorktree(clone Clone, plan, task int, recorded string) (Worktree, error) {
	unlock, err := lock(clone.Path + ".lock")
	if err != nil {
		return Worktree{}, err
	}
	defer unlock()
	if recorded != "" {
		return r.resumeTaskWorktree(clone, recorded)
	}
	branch, err := r.freeTaskBranch(clone, Branch(plan, task))
	if err != nil {
		return Worktree{}, err
	}
	return r.openWorktree(clone, branch, false, "")
}

func (r Repos) freeTaskBranch(clone Clone, base string) (string, error) {
	const local, remote = "refs/heads/", "refs/remotes/origin/"
	out, err := r.git(clone.Path, "for-each-ref", "--format=%(refname)", local+"engine", remote+"engine")
	if err != nil {
		return "", fmt.Errorf("list task branches: %w", err)
	}
	taken := make(map[string]bool)
	for _, ref := range strings.Fields(out) {
		name := strings.TrimPrefix(strings.TrimPrefix(ref, local), remote)
		// A nested ref occupies its parent name too.
		prefix, _, _ := strings.Cut(strings.TrimPrefix(name, "engine/"), "/")
		taken["engine/"+prefix] = true
	}
	return firstFreeBranch(base, taken), nil
}

func firstFreeBranch(base string, taken map[string]bool) string {
	branch := base
	for suffix := 2; taken[branch]; suffix++ {
		branch = base + "-" + strconv.Itoa(suffix)
	}
	return branch
}

func (r Repos) resumeTaskWorktree(clone Clone, branch string) (Worktree, error) {
	local := "refs/heads/" + branch
	if strings.HasPrefix(branch, "-") {
		return Worktree{}, taken("recorded branch %q is invalid", branch)
	}
	if _, err := r.git(clone.Path, "check-ref-format", local); err != nil {
		return Worktree{}, taken("recorded branch %q is invalid", branch)
	}
	path, err := r.worktreeOf(clone, branch)
	if err != nil {
		return Worktree{}, err
	}
	if path != "" {
		return r.resumeCheckedOut(clone, branch, path)
	}
	if r.exists(clone.Path, "refs/remotes/origin/"+branch) {
		if err := r.followOrigin(clone, branch); err != nil {
			return Worktree{}, err
		}
	}
	if !r.exists(clone.Path, local) {
		return r.openWorktree(clone, branch, false, "")
	}
	if !r.pushed(clone, branch, local) {
		return Worktree{}, taken("branch %s in %s has commits that origin lacks; push them first", branch, clone.Path)
	}
	tip, err := r.git(clone.Path, "rev-parse", local)
	if err != nil {
		return Worktree{}, fmt.Errorf("read the tip of %s: %w", branch, err)
	}
	return r.openWorktree(clone, branch, true, tip)
}

func (r Repos) resumeCheckedOut(clone Clone, branch, path string) (Worktree, error) {
	if err := checkWorktreePath(clone, branch, path); err != nil {
		return Worktree{}, err
	}
	stale, err := r.clearStaleLock(clone, branch, true)
	if err != nil {
		return Worktree{}, err
	}
	if err := r.adoptOwnWorktree(clone, branch, path, true); err != nil {
		return Worktree{}, err
	}
	head, err := r.git(path, "rev-parse", "HEAD")
	if err != nil {
		return Worktree{}, fmt.Errorf("read the head of %s: %w", path, err)
	}
	return Worktree{Path: path, Branch: branch, Adopted: true, Head: head, StaleLock: stale}, nil
}

// pushed reports whether origin holds all the local branch's commits. If
// the task branch has never been pushed, compare against the default branch.
func (r Repos) pushed(clone Clone, branch, local string) bool {
	remote := "refs/remotes/origin/" + branch
	if !r.exists(clone.Path, remote) {
		remote = "refs/remotes/origin/" + clone.Default
	}
	return r.ancestor(clone.Path, local, remote)
}
