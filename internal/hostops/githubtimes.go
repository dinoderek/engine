package hostops

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// TimesRequest asks for a task's GitHub times: its PR, when it has one, and
// the pushes to and CI runs on its branches.
type TimesRequest struct {
	Repo     string   `json:"repo"`
	PR       int      `json:"pr,omitempty"`
	Branches []string `json:"branches,omitempty"`
}

// Times are a task's GitHub times. PR is nil for a task without one.
type Times struct {
	PR     *PRTimes `json:"pr,omitempty"`
	Pushes []Push   `json:"pushes"`
	Runs   []CIRun  `json:"runs"`
}

// PRTimes are when a PR was opened and merged.
type PRTimes struct {
	Number int       `json:"number"`
	Opened time.Time `json:"opened"`
	Merged time.Time `json:"merged,omitzero"`
}

// Push is one push to a branch, from GitHub's repository activity: its ID
// there, when, the commits it moved the branch between, and whether it was
// forced.
type Push struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Branch string    `json:"branch"`
	Before string    `json:"before"`
	After  string    `json:"after"`
	Forced bool      `json:"forced,omitempty"`
}

// CIRun is one attempt of a GitHub Actions run on a branch: when it was
// created, started and last updated (its end, once completed), and its
// outcome.
type CIRun struct {
	ID         int64     `json:"id"`
	Attempt    int       `json:"attempt"`
	Name       string    `json:"name"`
	Event      string    `json:"event"`
	Head       string    `json:"head"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion,omitempty"`
	Created    time.Time `json:"created"`
	Started    time.Time `json:"started,omitzero"`
	Updated    time.Time `json:"updated,omitzero"`
}

// maxPage is the most entries one GitHub list call returns.
const maxPage = "100"

// GitHubTimes reads a task's GitHub times with this host's gh: the PR's
// opening and merge, then each branch's pushes, from the repository's
// activity, and its Actions runs. The PR's head branch is read with it.
func GitHubTimes(d Deps, r TimesRequest) (Times, error) {
	if _, err := session.ParseRepo(r.Repo); err != nil {
		return Times{}, refuse("%v", err)
	}
	out := Times{Pushes: []Push{}, Runs: []CIRun{}}
	branches := slices.Clone(r.Branches)
	if r.PR > 0 {
		pr, head, err := prTimes(d, r)
		if err != nil {
			return Times{}, err
		}
		out.PR = &pr
		branches = append(branches, head)
	}
	slices.Sort(branches)
	for _, b := range slices.Compact(branches) {
		if b == "" {
			continue
		}
		pushes, err := branchPushes(d, r.Repo, b)
		if err != nil {
			return Times{}, err
		}
		runs, err := branchRuns(d, r.Repo, b)
		if err != nil {
			return Times{}, err
		}
		out.Pushes, out.Runs = append(out.Pushes, pushes...), append(out.Runs, runs...)
	}
	return out, nil
}

// prTimes reads the PR's opening, merge and head branch.
func prTimes(d Deps, r TimesRequest) (PRTimes, string, error) {
	raw, err := d.Run(d.Home, nil, "gh", "pr", "view", strconv.Itoa(r.PR), "-R", r.Repo, "--json", "number,createdAt,mergedAt,headRefName")
	if err != nil {
		return PRTimes{}, "", fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	var pr struct {
		Number   int       `json:"number"`
		Created  time.Time `json:"createdAt"`
		Merged   time.Time `json:"mergedAt"`
		HeadName string    `json:"headRefName"`
	}
	if err := json.Unmarshal([]byte(raw), &pr); err != nil {
		return PRTimes{}, "", fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	return PRTimes{Number: pr.Number, Opened: pr.Created, Merged: pr.Merged}, pr.HeadName, nil
}

// branchPushes are the pushes to branch the repository's activity lists.
func branchPushes(d Deps, repo, branch string) ([]Push, error) {
	raw, err := d.Run(d.Home, nil, "gh", "api", "-X", "GET", "repos/"+repo+"/activity",
		"-f", "ref=refs/heads/"+branch, "-f", "per_page="+maxPage)
	if err != nil {
		return nil, fmt.Errorf("read the pushes to %s in %s: %w", branch, repo, err)
	}
	var acts []struct {
		ID     int64     `json:"id"`
		At     time.Time `json:"timestamp"`
		Type   string    `json:"activity_type"`
		Before string    `json:"before"`
		After  string    `json:"after"`
	}
	if err := json.Unmarshal([]byte(raw), &acts); err != nil {
		return nil, fmt.Errorf("read the pushes to %s in %s: %w", branch, repo, err)
	}
	var out []Push
	for _, a := range acts {
		if a.Type == "push" || a.Type == "force_push" {
			out = append(out, Push{ID: a.ID, At: a.At, Branch: branch, Before: a.Before, After: a.After, Forced: a.Type == "force_push"})
		}
	}
	return out, nil
}

// branchRuns are the Actions runs on branch, each at its latest attempt.
func branchRuns(d Deps, repo, branch string) ([]CIRun, error) {
	raw, err := d.Run(d.Home, nil, "gh", "api", "-X", "GET", "repos/"+repo+"/actions/runs",
		"-f", "branch="+branch, "-f", "per_page="+maxPage)
	if err != nil {
		return nil, fmt.Errorf("read the CI runs on %s in %s: %w", branch, repo, err)
	}
	var page struct {
		Runs []struct {
			ID         int64     `json:"id"`
			Attempt    int       `json:"run_attempt"`
			Name       string    `json:"name"`
			Event      string    `json:"event"`
			Head       string    `json:"head_sha"`
			Status     string    `json:"status"`
			Conclusion string    `json:"conclusion"`
			Created    time.Time `json:"created_at"`
			Started    time.Time `json:"run_started_at"`
			Updated    time.Time `json:"updated_at"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		return nil, fmt.Errorf("read the CI runs on %s in %s: %w", branch, repo, err)
	}
	out := make([]CIRun, 0, len(page.Runs))
	for _, r := range page.Runs {
		out = append(out, CIRun{ID: r.ID, Attempt: r.Attempt, Name: r.Name, Event: r.Event, Head: r.Head, Status: r.Status,
			Conclusion: r.Conclusion, Created: r.Created, Started: r.Started, Updated: r.Updated})
	}
	return out, nil
}
