package session

import (
	"fmt"
	"strings"
)

// TaskBase is the commit a server task's new branch starts from, and the
// branch on origin that must hold it: a plan's integration branch and its
// integrated tip. The zero value starts from the default branch.
type TaskBase struct {
	Branch string
	Tip    string
}

// TaskBaseError is a task base spawn cannot start from: a branch or tip
// origin lacks, or a tip not on the branch. It changes nothing.
type TaskBaseError struct{ Reason string }

func (e *TaskBaseError) Error() string { return e.Reason }

func baseRefused(format string, args ...any) error {
	return &TaskBaseError{Reason: fmt.Sprintf(format, args...)}
}

// startTip is the commit a new task branch starts from: the task base's tip,
// once it is verified on the base branch as origin has it after the clone's
// last fetch, or else the default branch's tip.
func (r Repos) startTip(clone Clone) (string, error) {
	if r.TaskBase == (TaskBase{}) {
		tip, err := r.git(clone.Path, "rev-parse", "--verify", "refs/remotes/origin/"+clone.Default)
		if err != nil {
			return "", fmt.Errorf("read the tip of origin/%s: %w", clone.Default, err)
		}
		return tip, nil
	}
	b := r.TaskBase
	if b.Branch == "" || b.Branch == clone.Default || strings.HasPrefix(b.Branch, "-") || !fullCommit(b.Tip) {
		return "", baseRefused("a task base needs a plan branch other than %s and its full tip commit", clone.Default)
	}
	if _, err := r.git(clone.Path, "check-ref-format", "refs/heads/"+b.Branch); err != nil {
		return "", baseRefused("%q is not a branch name", b.Branch)
	}
	remote := "refs/remotes/origin/" + b.Branch
	if !r.exists(clone.Path, remote) {
		return "", baseRefused("origin has no plan branch %s", b.Branch)
	}
	if _, err := r.git(clone.Path, "cat-file", "-e", b.Tip+"^{commit}"); err != nil {
		return "", baseRefused("the plan tip %s is missing: origin has no such commit", b.Tip)
	}
	if !r.ancestor(clone.Path, b.Tip, remote) {
		return "", baseRefused("the plan tip %s is not on origin's %s", b.Tip, b.Branch)
	}
	return b.Tip, nil
}

func fullCommit(s string) bool {
	return len(s) == 40 && strings.Trim(s, "0123456789abcdef") == ""
}
