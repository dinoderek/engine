package session

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
)

// removeTaskWorktree runs the repo's release only while the checkout and tip
// still match the launch. Otherwise local cleanup is limited to that path
// and the ref the launch claimed.
func (r Repos) removeTaskWorktree(clone Clone, wt Worktree) error {
	unlock, err := lock(clone.Path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	script := filepath.Join(clone.Path, worktreeCommand)
	if !r.provides(clone.Path, script, "worktree release") {
		return r.removeTaskCheckout(clone, wt)
	}
	var kept keptBranch
	if wt.ClaimedTip == "" {
		kept = r.keep(clone, wt.Branch)
	}
	if err := r.checkTaskRelease(clone, wt); err != nil {
		left := fmt.Errorf("skipped the repo's worktree release for %s; resources it provisioned may remain: %w", wt.Branch, err)
		return errors.Join(left, r.removeTaskCheckout(clone, wt))
	}
	releaseErr := r.runWorktreeRelease(clone.Path, script, wt.Branch)
	if err := errors.Join(releaseErr, r.restoreBranch(clone, wt.Branch, kept)); err != nil {
		return err
	}
	return r.removeTaskCheckout(clone, wt)
}

func (r Repos) checkTaskRelease(clone Clone, wt Worktree) error {
	path, err := r.worktreeOf(clone, wt.Branch)
	if err != nil {
		return err
	}
	if path != wt.Path {
		return fmt.Errorf("branch %s no longer has its original worktree at %s", wt.Branch, wt.Path)
	}
	if err := r.checkDirectTaskRef(clone, wt.Branch); err != nil {
		return err
	}
	return r.checkTaskTip(clone, wt, cmp.Or(wt.ClaimedTip, wt.Head))
}

func (r Repos) checkTaskTip(clone Clone, wt Worktree, want string) error {
	tip, err := r.git(clone.Path, "rev-parse", "--verify", "refs/heads/"+wt.Branch)
	if err != nil {
		return fmt.Errorf("check the tip of %s before cleanup: %w", wt.Branch, err)
	}
	if want == "" || tip != want {
		return fmt.Errorf("branch %s moved after engine opened it; kept the checkout at %s", wt.Branch, wt.Path)
	}
	return nil
}

func (r Repos) removeTaskCheckout(clone Clone, wt Worktree) error {
	path, err := r.worktreeOf(clone, wt.Branch)
	if err != nil {
		return err
	}
	if path != "" {
		if path != wt.Path {
			return fmt.Errorf("branch %s is checked out at %s; kept that checkout", wt.Branch, path)
		}
		if wt.ClaimedTip != "" {
			if err := r.checkTaskTip(clone, wt, wt.ClaimedTip); err != nil {
				return err
			}
		}
		if _, err := r.git(clone.Path, "worktree", "remove", path); err != nil {
			return fmt.Errorf("remove the worktree %s: %w", path, err)
		}
	}
	if wt.ClaimedTip == "" || !r.exists(clone.Path, "refs/heads/"+wt.Branch) {
		return nil
	}
	return r.deleteClaim(clone, wt.Branch, wt.ClaimedTip)
}
