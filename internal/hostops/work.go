package hostops

import (
	"encoding/json"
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

// CheckWork reads the checkout and the actual remote ref without fetching,
// updating the index or pushing. An absent checkout cannot prove safety.
func CheckWork(d Deps, runID, branch string) (Work, error) {
	dir, err := session.RunDir(d.Home, runID)
	if err != nil {
		return Work{}, err
	}
	rec, err := session.ReadRecord(dir)
	if err != nil || !rec.Control || rec.RunID != runID || rec.Branch != branch || branch == "" || rec.Worktree == "" {
		return Work{}, fmt.Errorf("cannot verify run and branch")
	}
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
	git := func(args ...string) (string, error) {
		out, err := d.Run(rec.Worktree, []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}, "git", args...)
		return strings.TrimSpace(out), err
	}
	ref := "refs/heads/" + branch
	if current, err := git("symbolic-ref", "HEAD"); err != nil || current != ref {
		return Work{}, fmt.Errorf("cannot verify checked out branch")
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return Work{}, err
	}
	status, err := git("status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return Work{}, err
	}
	if status != "" {
		issues = append(issues, IssueDirty)
	}
	remote, err := git("ls-remote", "--refs", "origin", ref)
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
