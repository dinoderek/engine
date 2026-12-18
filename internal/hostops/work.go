package hostops

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/session"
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
		if w.Name == rec.Name && !w.Dead {
			issues = append(issues, "window still live")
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
		issues = append(issues, "dirty worktree")
	}
	remote, err := git("ls-remote", "--refs", "origin", ref)
	switch {
	case err != nil:
		issues = append(issues, "origin unread")
	case remote != head+"\t"+ref:
		issues = append(issues, "unpublished or divergent branch")
	}
	if issue := openPR(d, rec); issue != "" {
		issues = append(issues, issue)
	}
	return Work{Head: head, Problem: strings.Join(issues, ", ")}, nil
}

// The session may have stopped after opening a PR but before reporting it.
func openPR(d Deps, rec session.Record) string {
	const unknown = "open PRs unread"
	if _, err := session.ParseRepo(rec.Repo); err != nil {
		return unknown
	}
	raw, err := d.Run(d.Home, nil, "gh", "pr", "list", "-R", rec.Repo, "--state", "open", "--head", rec.Branch, "--json", "url")
	var prs []struct {
		URL string `json:"url"`
	}
	if err != nil || json.Unmarshal([]byte(raw), &prs) != nil || prs == nil {
		return unknown
	}
	if len(prs) > 0 {
		return "open PR " + prs[0].URL
	}
	return ""
}
