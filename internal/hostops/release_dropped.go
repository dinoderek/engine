package hostops

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// removeDropped removes a dropped run's worktree and local branch once its
// window is closed and origin's branch of that name holds every commit of
// both; the repo's own `worktree release` runs first. Else it keeps them and
// says in r.Unpushed what origin lacks. An origin that cannot be read is an
// error, for the caller to try again. push is why the push before it failed.
func (r *Released) removeDropped(d Deps, rec session.Record, push error) error {
	clone, err := cloneOf(d, rec)
	if err != nil {
		return err
	}
	onDisk := true
	if _, err := os.Stat(rec.Worktree); errors.Is(err, fs.ErrNotExist) {
		onDisk = false
	} else {
		r.Worktree, r.WorktreeKept = rec.Worktree, true
	}
	tip, lacks, err := branchLacks(d, clone, rec.Branch)
	if err != nil {
		return errors.Join(push, err)
	}
	if lacks != "" && push != nil {
		lacks += fmt.Sprintf(", as the push failed: %v", push)
	}
	r.Pushed, r.Head = tip != "" && lacks == "", tip
	left := []string{lacks}
	dirty := false
	if onDisk {
		detached, uncommitted := worktreeLacks(d, rec.Worktree)
		left, dirty = append(left, detached, uncommitted), uncommitted != ""
	}
	r.Unpushed = strings.Join(nonEmpty(left), "; ")
	r.OnlyUncommitted = dirty && len(nonEmpty(left)) == 1
	if r.Unpushed != "" {
		return nil
	}
	ran, err := repoRelease(d, rec)
	r.RepoReleased = ran
	r.note(err)
	r.WorktreeKept = false // the repo's own release may have removed it
	r.releaseWorktree(d, rec, RunDropped)
	if !r.WorktreeKept && tip != "" {
		deleted, err := dropBranch(d, rec, tip)
		r.BranchDeleted = deleted
		r.note(err)
	}
	return nil
}

// branchLacks is the tip of the clone's branch, empty when it has none, and
// what of it origin's branch of that name lacks. It asks origin itself: a
// remote-tracking ref outlives a branch deleted there.
func branchLacks(d Deps, clone, branch string) (tip, lacks string, err error) {
	ref := "refs/heads/" + branch
	git := func(args ...string) (string, error) {
		out, err := d.Run(clone, []string{"GIT_TERMINAL_PROMPT=0"}, "git", args...)
		return strings.TrimSpace(out), err
	}
	if branch == "" {
		return "", "", nil
	}
	if tip, err = git("for-each-ref", "--format=%(objectname)", ref); err != nil || tip == "" {
		return "", "", err
	}
	listed, err := git("ls-remote", "--refs", "origin", ref)
	if err != nil {
		return "", "", fmt.Errorf("read %s on origin: %w", branch, err)
	}
	there, _, _ := strings.Cut(listed, "\t")
	if there == "" {
		return tip, "the branch " + branch, nil
	}
	if _, err = git("fetch", "--quiet", "origin"); err != nil {
		return "", "", fmt.Errorf("fetch origin: %w", err)
	}
	count, err := git("rev-list", "--count", ref, "^"+there)
	if err != nil {
		return "", "", fmt.Errorf("compare %s with origin: %w", branch, err)
	}
	if count != "0" {
		lacks = commits(count) + " on " + branch
	}
	return tip, lacks, nil
}

// gone reports whether clone, which must be readable, has no branch rec
// names, and rec's worktree is not on disk.
func gone(d Deps, clone string, rec session.Record) bool {
	if clone == "" || rec.Branch == "" {
		return false
	}
	if _, err := os.Stat(rec.Worktree); rec.Worktree != "" && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	out, err := d.Run(clone, nil, "git", "for-each-ref", "refs/heads/"+rec.Branch)
	return err == nil && strings.TrimSpace(out) == ""
}

// worktreeLacks is what the worktree at dir alone holds: commits checked out
// there that no branch of origin has, as on a detached head, and uncommitted
// changes.
func worktreeLacks(d Deps, dir string) (detached, uncommitted string) {
	count, err := d.Run(dir, nil, "git", "rev-list", "--count", "HEAD", "--not", "--remotes=origin")
	if err != nil {
		return fmt.Sprintf("whatever %s holds, which could not be checked: %v", dir, err), ""
	}
	if n := strings.TrimSpace(count); n != "0" {
		detached = commits(n) + " checked out in " + dir
	}
	status, err := d.Run(dir, nil, "git", "status", "--porcelain", "--untracked-files=normal")
	if err != nil || strings.TrimSpace(status) != "" {
		uncommitted = "uncommitted changes in " + dir
	}
	return detached, uncommitted
}

func nonEmpty(texts []string) (out []string) {
	for _, t := range texts {
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}
