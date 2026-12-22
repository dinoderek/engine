package session

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// TaskName is the session name of a task, <repo>-<task>: the tmux window and
// remote-control name.
func TaskName(repo Repo, task int) string {
	return fmt.Sprintf("%s-%d", repo.Name, task)
}

// Branch is the branch for standalone runs and planners, and the default
// fallback for an older task attempt without a recorded branch.
func Branch(repo Repo, task int) string {
	return "engine/" + TaskName(repo, task)
}

// legacyBranch is selected only when a run of the same task marked it.
func legacyBranch(repo Repo, task int) string {
	return "task/" + TaskName(repo, task)
}

// TaskBranchName is the base name for a task's first branch in a server plan.
func TaskBranchName(plan, task int) string {
	return fmt.Sprintf("engine/p%d-t%d", plan, task)
}

// BranchNamespaceError reports a ref that blocks every new task branch.
type BranchNamespaceError struct{ Ref string }

func (e *BranchNamespaceError) Error() string {
	return e.Ref + " blocks the engine/ branch namespace"
}

// CreateTaskWorktree opens a server task on its recorded branch or chooses
// a free name for its first branch. Only the caller's record authorizes reuse.
func (r Repos) CreateTaskWorktree(clone Clone, plan, task int, recorded, legacyRun string) (Worktree, error) {
	unlock, err := lock(clone.Path + ".lock")
	if err != nil {
		return Worktree{}, err
	}
	defer unlock()
	if recorded == "" && legacyRun != "" {
		recorded = r.compatibilityBranch(clone, task, legacyRun)
	}
	if recorded != "" {
		return r.resumeTaskWorktree(clone, recorded)
	}
	branch, tip, err := r.claimTaskBranch(clone, TaskBranchName(plan, task))
	if err != nil {
		return Worktree{}, err
	}
	return r.openClaimedWorktree(clone, branch, tip)
}

func (r Repos) compatibilityBranch(clone Clone, task int, run string) string {
	if legacy := legacyBranch(clone.Repo, task); r.ownBranch(clone, legacy, TaskName(clone.Repo, task), run) {
		return legacy
	}
	return Branch(clone.Repo, task)
}

// claimTaskBranch creates the ref before a worktree command can attach to
// it. Git's non-force create catches branches added outside the clone lock.
func (r Repos) claimTaskBranch(clone Clone, base string) (string, string, error) {
	tip, err := r.startTip(clone)
	if err != nil {
		return "", "", err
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
	wt, err := r.openWorktree(clone, branch, true, tip, true)
	if err == nil {
		wt.Adopted, wt.Head, wt.NewBranch, wt.ClaimedTip = false, "", true, tip
		wt.TaskBranch = true
		return wt, nil
	}
	if wt.Created {
		return Worktree{}, keepFailedCheckout(err, branch, wt.Path)
	}
	var alias *BranchTakenError
	if errors.As(err, &alias) {
		return Worktree{}, err
	}
	return Worktree{}, errors.Join(err, r.deleteClaim(clone, branch, tip))
}

func keepFailedCheckout(err error, branch, path string) error {
	return errors.Join(err, fmt.Errorf("kept branch %s and its checkout at %s after worktree creation failed", branch, path))
}

// deleteClaim keeps a checkout it did not remove and a ref whose tip moved.
func (r Repos) deleteClaim(clone Clone, branch, tip string) error {
	path, err := r.worktreeOf(clone, branch)
	if err != nil {
		return fmt.Errorf("check claimed branch %s before cleanup: %w", branch, err)
	}
	if path != "" {
		return fmt.Errorf("kept branch %s because it is checked out at %s", branch, path)
	}
	if _, err := r.git(clone.Path, "update-ref", "-d", "--no-deref", "refs/heads/"+branch, tip); err != nil {
		return fmt.Errorf("delete claimed branch %s at %s: %w", branch, tip, err)
	}
	return nil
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
	if err := r.checkDirectTaskRef(clone, branch); err != nil {
		return Worktree{}, err
	}
	path, err := r.taskWorktreeOf(clone, branch)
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

func (r Repos) checkDirectTaskRef(clone Clone, branch string) error {
	if target, err := r.git(clone.Path, "symbolic-ref", "--quiet", "refs/heads/"+branch); err == nil && target != "" {
		return taken("task branch %s is a symbolic ref to %s; keep that branch and restore a direct ref before retrying", branch, target)
	}
	return nil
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
		return Worktree{}, r.reopenBranchError(clone, branch, err)
	}
	if !onOrigin {
		return r.openClaimedWorktree(clone, branch, tip)
	}
	return r.openRecordedWorktree(clone, branch)
}

func (r Repos) reopenBranchError(clone Clone, branch string, cause error) error {
	namespace, _, _ := strings.Cut(branch, "/")
	ref := "refs/heads/" + branch
	out, err := r.git(clone.Path, "for-each-ref", "--format=%(refname)", "refs/heads/"+namespace)
	for _, other := range strings.Fields(out) {
		if other == ref || strings.HasPrefix(other, ref+"/") || strings.HasPrefix(ref, other+"/") {
			return taken("recorded branch %s is blocked by local ref %s", branch, other)
		}
	}
	return errors.Join(fmt.Errorf("reopen branch %s: %w", branch, cause), err)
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
		return Worktree{}, taken("branch %s in %s has commits that origin lacks; push them first: %s", branch, clone.Path, pushCommand(clone, branch))
	}
	wt, err := r.openWorktree(clone, branch, true, tip, true)
	wt.TaskBranch = true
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
	if err := r.checkDirectTaskRef(clone, branch); err != nil {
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

// pushCommand is the command that gives origin the branch's commits, on the
// clone's host. It never forces.
func pushCommand(clone Clone, branch string) string {
	return "git -C " + clone.Path + " push origin " + branch
}

// pushed reports whether origin holds all the local branch's commits. If
// the task branch has never been pushed, origin must have every commit on
// some branch: the default branch, or the plan branch the task started on.
func (r Repos) pushed(clone Clone, branch, local string) bool {
	remote := "refs/remotes/origin/" + branch
	if r.exists(clone.Path, remote) {
		return r.ancestor(clone.Path, local, remote)
	}
	out, err := r.git(clone.Path, "rev-list", "--count", local, "--not", "--remotes=origin")
	return err == nil && strings.TrimSpace(out) == "0"
}
