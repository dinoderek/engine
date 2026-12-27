package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A read tree is a detached worktree that a session engine keeps open reads
// code in: plain git, on no branch, with nothing provisioned. Engine moves it
// between commits and never over changes.

// ReadTree is a read tree and the commit it is at.
type ReadTree struct {
	Path string
	Head string
	// Created is true when this call made it.
	Created bool
}

// TreeChangedError is a read tree left as it was, because it holds changes.
type TreeChangedError struct{ Path, Changes string }

func (e *TreeChangedError) Error() string { return e.Path + " holds " + e.Changes }

// readTreeRef marks, in the clone, the commit engine last put the read tree
// called name at, so a commit made in the tree is told from that one even
// once origin no longer has it.
func readTreeRef(name string) string { return "refs/engine/" + name }

// ReadTreePath is where the read tree called name of clone lives, beside the
// clone's other worktrees.
func ReadTreePath(clone Clone, name string) string { return clone.Path + "-worktrees/" + name }

// HasReadTree reports whether the read tree called name of clone is on disk.
func HasReadTree(clone Clone, name string) bool {
	// Git run in a folder that is no worktree would act on a repository
	// around it.
	_, err := os.Stat(filepath.Join(ReadTreePath(clone, name), ".git"))
	return err == nil
}

// OpenReadTree returns the read tree called name of clone as it is, or makes
// it at commit, or at the default branch as last fetched when commit is
// empty.
func (r Repos) OpenReadTree(clone Clone, name, commit string) (ReadTree, error) {
	unlock, err := LockContext(r.Context, clone.Path+".lock")
	if err != nil {
		return ReadTree{}, err
	}
	defer unlock()
	return r.openReadTree(clone, name, commit)
}

func (r Repos) openReadTree(clone Clone, name, commit string) (ReadTree, error) {
	t := ReadTree{Path: ReadTreePath(clone, name)}
	var err error
	if HasReadTree(clone, name) {
		t.Head, err = r.git(t.Path, "rev-parse", "HEAD")
		return t, err
	}
	if t.Head, err = r.commit(clone, commit); err != nil {
		return t, err
	}
	// A tree whose folder was deleted by hand is still in git's list.
	if _, err := r.git(clone.Path, "worktree", "prune"); err != nil {
		return t, fmt.Errorf("prune the worktrees of %s: %w", clone.Path, err)
	}
	if _, err := r.git(clone.Path, "worktree", "add", "--quiet", "--detach", t.Path, t.Head); err != nil {
		return t, fmt.Errorf("make the worktree %s: %w", t.Path, err)
	}
	t.Created = true
	return t, r.markReadTree(clone, name, t.Head)
}

// MoveReadTree puts the read tree called name of clone at commit, or at the
// default branch as last fetched when commit is empty, making it if need be.
// One that holds changes stays as it is: a *TreeChangedError.
func (r Repos) MoveReadTree(clone Clone, name, commit string) (ReadTree, error) {
	unlock, err := LockContext(r.Context, clone.Path+".lock")
	if err != nil {
		return ReadTree{}, err
	}
	defer unlock()
	to, err := r.commit(clone, commit)
	if err != nil {
		return ReadTree{}, err
	}
	t, err := r.openReadTree(clone, name, to)
	if err != nil || t.Created {
		return t, err
	}
	changes, err := r.readTreeChanges(clone, name)
	if err != nil {
		return t, err
	}
	if changes != "" {
		return t, &TreeChangedError{Path: t.Path, Changes: changes}
	}
	if t.Head != to {
		if _, err := r.git(t.Path, "checkout", "--quiet", "--detach", to); err != nil {
			return t, fmt.Errorf("move %s to %s: %w", t.Path, to, err)
		}
		t.Head = to
	}
	return t, r.markReadTree(clone, name, to)
}

// RemoveReadTree removes the read tree called name of clone, and says whether
// there was one. One that holds changes stays: a *TreeChangedError.
func (r Repos) RemoveReadTree(clone Clone, name string) (bool, error) {
	unlock, err := LockContext(r.Context, clone.Path+".lock")
	if err != nil {
		return false, err
	}
	defer unlock()
	if !HasReadTree(clone, name) {
		return false, nil
	}
	path := ReadTreePath(clone, name)
	changes, err := r.readTreeChanges(clone, name)
	if err != nil {
		return false, err
	}
	if changes != "" {
		return false, &TreeChangedError{Path: path, Changes: changes}
	}
	if _, err := r.git(clone.Path, "worktree", "remove", path); err != nil {
		return false, fmt.Errorf("remove the worktree %s: %w", path, err)
	}
	_, err = r.git(clone.Path, "update-ref", "-d", readTreeRef(name))
	return true, err
}

// readTreeChanges says what the read tree called name of clone holds that
// moving it would lose, or "" for nothing: files git does not ignore that are
// changed or new, and commits made in it that origin lacks.
func (r Repos) readTreeChanges(clone Clone, name string) (string, error) {
	path := ReadTreePath(clone, name)
	status, err := r.git(path, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return "", fmt.Errorf("read the changes in %s: %w", path, err)
	}
	var holds []string
	if status != "" {
		holds = append(holds, fmt.Sprintf("uncommitted changes: %d", strings.Count(status, "\n")+1))
	}
	args := []string{"rev-list", "--count", "HEAD", "--not", "--remotes=origin"}
	if _, err := r.git(path, "rev-parse", "--verify", "--quiet", readTreeRef(name)); err == nil {
		args = append(args, readTreeRef(name))
	}
	count, err := r.git(path, args...)
	if err != nil {
		return "", fmt.Errorf("read the commits made in %s: %w", path, err)
	}
	if count != "0" {
		holds = append(holds, "commits origin lacks: "+count)
	}
	return strings.Join(holds, " and "), nil
}

// commit is the full SHA of commit in clone, or of the default branch as
// last fetched when it is empty.
func (r Repos) commit(clone Clone, commit string) (string, error) {
	if commit == "" {
		return r.Head(clone)
	}
	sha, err := r.git(clone.Path, "rev-parse", "--verify", "--quiet", commit+"^{commit}")
	if err != nil || sha == "" {
		return "", errors.Join(fmt.Errorf("%s has no commit %s", clone.Path, commit), err)
	}
	return sha, nil
}

func (r Repos) markReadTree(clone Clone, name, commit string) error {
	if _, err := r.git(clone.Path, "update-ref", readTreeRef(name), commit); err != nil {
		return fmt.Errorf("mark the worktree %s: %w", name, err)
	}
	return nil
}

// ReadTreeAt is the commit the read tree called name of repo's clone is at,
// and what it holds that moving it would lose; both empty when there is none.
func (r Repos) ReadTreeAt(repo Repo, name string) (head, changes string, err error) {
	path, err := r.Path(repo)
	if err != nil {
		return "", "", err
	}
	clone := Clone{Repo: repo, Path: path}
	if !HasReadTree(clone, name) {
		return "", "", nil
	}
	if head, err = r.git(ReadTreePath(clone, name), "rev-parse", "HEAD"); err != nil {
		return "", "", err
	}
	changes, err = r.readTreeChanges(clone, name)
	return head, changes, err
}
