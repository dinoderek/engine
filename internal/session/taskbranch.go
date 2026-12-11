package session

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Branch is the base name for a task's first branch in a server plan.
func Branch(plan, task int) string {
	return fmt.Sprintf("engine/p%d-t%d", plan, task)
}

// BranchNamespaceError reports a ref that blocks every new task branch.
type BranchNamespaceError struct{ Ref string }

func (e *BranchNamespaceError) Error() string {
	return e.Ref + " blocks the engine/ branch namespace"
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
	branch, tip, err := r.claimTaskBranch(clone, Branch(plan, task))
	if err != nil {
		return Worktree{}, err
	}
	return r.openClaimedWorktree(clone, branch, tip)
}

// claimTaskBranch creates the ref before a worktree command can attach to
// it. Git's non-force create catches branches added outside the clone lock.
func (r Repos) claimTaskBranch(clone Clone, base string) (string, string, error) {
	tip, err := r.git(clone.Path, "rev-parse", "--verify", "refs/remotes/origin/"+clone.Default)
	if err != nil {
		return "", "", fmt.Errorf("read the tip of origin/%s: %w", clone.Default, err)
	}
	branch, err := r.freeTaskBranch(clone, base)
	if err != nil {
		return "", "", err
	}
	for {
		_, claimErr := r.git(clone.Path, "branch", "--no-track", branch, tip)
		if claimErr == nil {
			return branch, tip, nil
		}
		next, listErr := r.freeTaskBranch(clone, base)
		if listErr != nil || next == branch {
			return "", "", errors.Join(fmt.Errorf("claim task branch %s: %w", branch, claimErr), listErr)
		}
		branch = next
	}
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
		if name == "engine" {
			return "", &BranchNamespaceError{Ref: ref}
		}
		// A nested ref occupies its parent name too.
		prefix, _, _ := strings.Cut(strings.TrimPrefix(name, "engine/"), "/")
		taken["engine/"+prefix] = true
	}
	return firstFreeBranch(base, taken), nil
}

func (r Repos) openClaimedWorktree(clone Clone, branch, tip string) (Worktree, error) {
	wt, err := r.openWorktree(clone, branch, true, tip)
	wt.Adopted, wt.Head, wt.NewBranch = false, "", true
	if err == nil || wt.Created {
		return wt, err
	}
	// A checkout found after the command fails could belong to another Git
	// process. Keep it and let Git guard deletion when no checkout was found.
	path, pathErr := r.worktreeOf(clone, branch)
	if pathErr != nil {
		return Worktree{}, errors.Join(err, fmt.Errorf("check claimed branch %s before cleanup: %w", branch, pathErr))
	}
	if path != "" {
		return Worktree{}, errors.Join(err, fmt.Errorf("kept branch %s and its checkout at %s after worktree creation failed", branch, path))
	}
	if _, cleanupErr := r.git(clone.Path, "branch", "-d", "--", branch); cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("release claimed branch %s: %w", branch, cleanupErr))
	}
	return Worktree{}, err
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
	if !r.exists(clone.Path, local) {
		return r.reopenMissingBranch(clone, branch)
	}
	return r.openRecordedWorktree(clone, branch)
}

func (r Repos) reopenMissingBranch(clone Clone, branch string) (Worktree, error) {
	start := "refs/remotes/origin/" + branch
	onOrigin := r.exists(clone.Path, start)
	if !onOrigin {
		start = "refs/remotes/origin/" + clone.Default
	}
	tip, err := r.git(clone.Path, "rev-parse", "--verify", start)
	if err != nil {
		return Worktree{}, fmt.Errorf("read the tip of %s: %w", start, err)
	}
	if _, err := r.git(clone.Path, "branch", "--no-track", branch, tip); err != nil {
		if r.exists(clone.Path, "refs/heads/"+branch) {
			return Worktree{}, taken("recorded branch %s appeared while reopening it; retry against the local branch", branch)
		}
		return Worktree{}, fmt.Errorf("reopen branch %s: %w", branch, err)
	}
	if !onOrigin {
		return r.openClaimedWorktree(clone, branch, tip)
	}
	return r.openRecordedWorktree(clone, branch)
}

// openRecordedWorktree checks out the local ref without resetting it. A
// necessary fast-forward runs in the worktree using Git's normal merge
// checks, which preserve concurrent local commits and working changes.
func (r Repos) openRecordedWorktree(clone Clone, branch string) (Worktree, error) {
	tip, err := r.git(clone.Path, "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil {
		return Worktree{}, fmt.Errorf("read the tip of %s: %w", branch, err)
	}
	if !r.pushed(clone, branch, tip) {
		return Worktree{}, taken("branch %s in %s has commits that origin lacks; push them first", branch, clone.Path)
	}
	wt, err := r.openWorktree(clone, branch, true, tip)
	if err != nil {
		return wt, err
	}
	ready, err := r.resumeCheckedOut(clone, branch, wt.Path)
	wt.Head, wt.StaleLock = ready.Head, ready.StaleLock
	return wt, err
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
