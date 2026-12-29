package hostops

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// The problems CheckWork reports, joined by ", ". A merged or open PR on
// the branch is reported as IssueOpenPR or IssueMergedPR and its URL.
const (
	IssueLive         = "window still live"
	IssueDirty        = "dirty worktree"
	IssueOriginUnread = "origin unread"
	IssueUnpublished  = "unpublished or divergent branch"
	IssueOpenPR       = "open PR "
	IssueMergedPR     = "merged PR "
	IssuePRsUnread    = "branch PRs unread"
)

// Work reports the checkout observed for a recorded task run.
type Work struct {
	Head    string `json:"head"`
	Problem string `json:"problem,omitempty"`
}

// checkout is a control run's worktree, once verified to be on its branch.
type checkout struct {
	rec  session.Record
	head string
	git  func(args ...string) (string, error)
}

// errOffBranch is a worktree that is not on its run's branch.
var errOffBranch = errors.New("cannot verify checked out branch")

// checkoutOf verifies the run's record and the branch its worktree is on. It
// only reads. An absent checkout cannot prove anything of the work.
func checkoutOf(d Deps, runID, branch string) (checkout, error) {
	dir, err := session.RunDir(d.Home, runID)
	if err != nil {
		return checkout{}, err
	}
	rec, err := session.ReadRecord(dir)
	if err != nil || !rec.Control || rec.RunID != runID || rec.Branch != branch || branch == "" || rec.Worktree == "" {
		return checkout{}, fmt.Errorf("cannot verify run and branch")
	}
	c := checkout{rec: rec, git: func(args ...string) (string, error) {
		out, err := d.Run(rec.Worktree, []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}, "git", args...)
		return strings.TrimSpace(out), err
	}}
	if current, err := c.git("symbolic-ref", "HEAD"); err != nil || current != c.ref() {
		return checkout{}, errOffBranch
	}
	c.head, err = c.git("rev-parse", "HEAD")
	return c, err
}

func (c checkout) ref() string { return "refs/heads/" + c.rec.Branch }

// dirty reports whether the worktree holds uncommitted changes, untracked
// files included.
func (c checkout) dirty() (bool, error) {
	status, err := c.git("status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	return status != "", err
}

// CheckWork reads the checkout and the actual remote ref without fetching,
// updating the index or pushing.
func CheckWork(d Deps, runID, branch string) (Work, error) {
	c, err := checkoutOf(d, runID, branch)
	if err != nil {
		return Work{}, err
	}
	rec, head, ref := c.rec, c.head, c.ref()
	windows, err := d.Tmux.Windows()
	if err != nil {
		return Work{}, err
	}
	var issues []string
	for _, w := range windows {
		if (w.Name == rec.Name || w.ID == windowID(rec.Tmux)) && !w.Dead {
			issues = append(issues, IssueLive)
		}
	}
	dirty, err := c.dirty()
	if err != nil {
		return Work{}, err
	}
	if dirty {
		issues = append(issues, IssueDirty)
	}
	remote, err := c.git("ls-remote", "--refs", "origin", ref)
	switch {
	case err != nil:
		issues = append(issues, IssueOriginUnread)
	case remote != head+"\t"+ref:
		issues = append(issues, IssueUnpublished)
	}
	if issue := branchPR(d, rec, head); issue != "" {
		issues = append(issues, issue)
	}
	return Work{Head: head, Problem: strings.Join(issues, ", ")}, nil
}

// The session may have stopped after opening a PR but before reporting it.
func branchPR(d Deps, rec session.Record, head string) string {
	const unknown = IssuePRsUnread
	if _, err := session.ParseRepo(rec.Repo); err != nil {
		return unknown
	}
	raw, err := d.Run(d.Home, nil, "gh", "pr", "list", "-R", rec.Repo, "--state", "all", "--head", rec.Branch, "--limit", "100", "--json", "url,state,headRefOid")
	var prs []struct{ URL, State, HeadRefOID string }
	if err != nil || json.Unmarshal([]byte(raw), &prs) != nil || prs == nil || len(prs) >= 100 {
		return unknown
	}
	for _, pr := range prs {
		switch pr.State {
		case "OPEN":
			return IssueOpenPR + pr.URL
		case "MERGED":
			if pr.HeadRefOID == head {
				return IssueMergedPR + pr.URL + " at branch head; verify with engine task complete-external"
			}
			return IssueMergedPR + pr.URL + " on this branch at another head; reconcile before conversion"
		case "CLOSED":
		default:
			return unknown
		}
	}
	return ""
}
