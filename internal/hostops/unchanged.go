package hostops

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var countRe = regexp.MustCompile(`^[0-9]+$`)

// Unchanged confirms that a live control run holds no change to land, or says
// what it holds: anything uncommitted, or stashed on its branch, a commit of
// its branch, here or on origin, that neither origin's default branch nor base,
// when given, has, or a pull request, open or merged. Another branch the run
// made is not looked at. It reads both bases as the worktree last
// fetched them, so one behind origin can only refuse. It never fetches or
// writes. Head is the commit the branch is at.
func Unchanged(d Deps, runID, branch, base string) (Work, error) {
	c, err := checkoutOf(d, runID, branch)
	if errors.Is(err, errOffBranch) {
		return Work{Problem: "its worktree is not on its branch " + branch + ": check it out"}, nil
	}
	if err != nil {
		return Work{}, err
	}
	var issues []string
	dirty, err := c.dirty()
	if err != nil {
		return Work{}, err
	}
	if dirty {
		issues = append(issues, IssueDirty)
	}
	stashed, err := c.stashed()
	if err != nil {
		return Work{}, err
	}
	if stashed {
		issues = append(issues, "changes stashed on its branch")
	}
	bases := []string{"refs/remotes/origin/HEAD"}
	if base != "" {
		bases = append(bases, "refs/remotes/origin/"+base)
	}
	own := func(tip string) (string, error) {
		n, err := c.git(append([]string{"rev-list", "--count", tip, "--not"}, bases...)...)
		if err == nil && !countRe.MatchString(n) {
			err = fmt.Errorf("unexpected commit count %q", n)
		}
		return n, err
	}
	n, err := own(c.head)
	if err != nil {
		return Work{}, err
	}
	if n != "0" {
		issues = append(issues, commits(n)+" of its own on its branch")
	}
	switch pushed, err := c.git("ls-remote", "--refs", "origin", c.ref()); {
	case err != nil:
		issues = append(issues, IssueOriginUnread)
	case pushed != "" && !strings.HasPrefix(pushed, c.head+"\t"):
		// A commit this clone lacks is not in the bases it fetched either.
		tip, _, _ := strings.Cut(pushed, "\t")
		held := "unread"
		if fullSHA.MatchString(tip) {
			held, _ = own(tip)
		}
		if held != "0" {
			issues = append(issues, "commits of its own on origin's "+branch)
		}
	}
	if issue := branchPR(d, c.rec, c.head); issue != "" {
		issues = append(issues, issue)
	}
	return Work{Head: c.head, Problem: strings.Join(issues, ", ")}, nil
}

// stashed reports whether the stash, which every worktree of the clone shares,
// has an entry made on c's branch.
func (c checkout) stashed() (bool, error) {
	list, err := c.git("stash", "list", "--format=%gs")
	for line := range strings.Lines(list) {
		if strings.HasPrefix(line, "WIP on "+c.rec.Branch+":") || strings.HasPrefix(line, "On "+c.rec.Branch+":") {
			return true, err
		}
	}
	return false, err
}
