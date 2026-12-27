package hostops

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// ClosePRRequest asks for a dropped task's open PR to be closed: Branch is
// the task's own, which the PR's head must be.
type ClosePRRequest struct {
	Repo   string `json:"repo"`
	PR     int    `json:"pr"`
	Branch string `json:"branch"`
}

// Close-pr's outcomes. Only PROtherBranch leaves the PR open.
const (
	PRClosed      = "closed"
	PRSettled     = "settled" // it was closed or merged already
	PRMissing     = "missing"
	PROtherBranch = "other-branch"
)

// ClosedPR is close-pr's reply.
type ClosedPR struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// closeComment is what the closed PR says. Its readers may know nothing of
// engine, so it names neither engine nor the branch, whose name does.
const closeComment = "Closing this, as the work was dropped. Its branch is kept."

// ClosePR closes a PR with this host's gh, while it is open and its head is
// the branch named, in the same repository. The branch stays. A close whose
// reply was lost is settled by reading the PR again.
func ClosePR(d Deps, r ClosePRRequest) (ClosedPR, error) {
	if _, err := session.ParseRepo(r.Repo); err != nil {
		return ClosedPR{}, refuse("%v", err)
	}
	if r.PR < 1 || r.Branch == "" {
		return ClosedPR{}, refuse("close-pr needs a PR number and its branch")
	}
	if got, done, err := closable(d, r); err != nil || done {
		return got, err
	}
	out, err := d.Run(d.Home, nil, "gh", "pr", "close", strconv.Itoa(r.PR), "-R", r.Repo, "--comment", closeComment)
	if err != nil {
		if got, _, rerr := closable(d, r); rerr != nil || got.Code != PRSettled {
			return ClosedPR{}, fmt.Errorf("close PR %s#%d: %w: %s", r.Repo, r.PR, err, strings.TrimSpace(out))
		}
	}
	return ClosedPR{Code: PRClosed, Reason: "closed; its branch " + r.Branch + " is kept"}, nil
}

// closable reads the PR; done is set, with the reply, when it is not to be
// closed.
func closable(d Deps, r ClosePRRequest) (got ClosedPR, done bool, err error) {
	out, err := d.Run(d.Home, nil, "gh", "pr", "view", strconv.Itoa(r.PR), "-R", r.Repo, "--json", "state,headRefName,isCrossRepository")
	if err != nil {
		if strings.Contains(out+err.Error(), "Could not resolve to a PullRequest") {
			return ClosedPR{Code: PRMissing, Reason: "GitHub has no such PR"}, true, nil
		}
		return ClosedPR{}, false, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	var pr struct {
		State string `json:"state"`
		Head  string `json:"headRefName"`
		Fork  bool   `json:"isCrossRepository"`
	}
	if err := json.Unmarshal([]byte(out), &pr); err != nil {
		return ClosedPR{}, false, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	switch {
	case pr.State == "CLOSED" || pr.State == "MERGED":
		return ClosedPR{Code: PRSettled, Reason: "it was " + strings.ToLower(pr.State) + " already"}, true, nil
	case pr.State != "OPEN":
		return ClosedPR{}, false, fmt.Errorf("read PR %s#%d: unknown state %q", r.Repo, r.PR, pr.State)
	case pr.Fork:
		return ClosedPR{Code: PROtherBranch, Reason: "its head " + pr.Head + " is in another repository"}, true, nil
	case pr.Head != r.Branch:
		return ClosedPR{Code: PROtherBranch, Reason: fmt.Sprintf("its head is %s, not the task's own branch %s", pr.Head, r.Branch)}, true, nil
	}
	return ClosedPR{}, false, nil
}
