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

// LegacyBranch is the branch used by standalone runs, planners and task
// attempts recorded without a branch.
func LegacyBranch(repo Repo, task int) string {
	return "task/" + TaskName(repo, task)
}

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

// removeTaskWorktree cleans a failed task launch using local Git. The
// repo's branch-scoped release cannot verify the original checkout or tip.
func (r Repos) removeTaskWorktree(clone Clone, wt Worktree) error {
	unlock, err := lock(clone.Path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.checkTaskCheckout(clone, wt); err != nil {
		return err
	}
	if _, err := r.git(clone.Path, "worktree", "remove", wt.Path); err != nil {
		return fmt.Errorf("remove the worktree %s: %w", wt.Path, err)
	}
	if wt.ClaimedTip == "" {
		return nil
	}
	return r.deleteClaim(clone, wt.Branch, wt.ClaimedTip)
}

// checkTaskCheckout protects failed-spawn cleanup from replacement
// checkouts, and from moved branch tips when the launch claimed the branch.
func (r Repos) checkTaskCheckout(clone Clone, wt Worktree) error {
	if wt.ClaimedTip != "" {
		tip, err := r.git(clone.Path, "rev-parse", "--verify", "refs/heads/"+wt.Branch)
		if err != nil {
			return fmt.Errorf("check the claimed tip of %s before cleanup: %w", wt.Branch, err)
		}
		if tip != wt.ClaimedTip {
			return fmt.Errorf("branch %s moved after engine claimed it; kept the checkout at %s", wt.Branch, wt.Path)
		}
	}
	path, err := r.worktreeOf(clone, wt.Branch)
	if err != nil {
		return err
	}
	if path != wt.Path {
		return fmt.Errorf("branch %s no longer has its original worktree at %s; kept the branch", wt.Branch, wt.Path)
	}
	return nil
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
		return Worktree{}, taken("branch %s in %s has commits that origin lacks; push them first", branch, clone.Path)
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

// pushed reports whether origin holds all the local branch's commits. If
// the task branch has never been pushed, compare against the default branch.
func (r Repos) pushed(clone Clone, branch, local string) bool {
	remote := "refs/remotes/origin/" + branch
	if !r.exists(clone.Path, remote) {
		remote = "refs/remotes/origin/" + clone.Default
	}
	return r.ancestor(clone.Path, local, remote)
}
