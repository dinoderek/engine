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
	PRSettled     = "settled" // it was closed already
	PRMerged      = "merged"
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
// reply was lost is settled by reading the PR again. gh comments before it
// closes, so a try that got no further than that is not followed by another
// comment.
func ClosePR(d Deps, r ClosePRRequest) (ClosedPR, error) {
	if _, err := session.ParseRepo(r.Repo); err != nil {
		return ClosedPR{}, refuse("%v", err)
	}
	if r.PR < 1 || r.Branch == "" {
		return ClosedPR{}, refuse("close-pr needs a PR number and its branch")
	}
	got, commented, err := closable(d, r)
	if err != nil || got.Code != "" {
		return got, err
	}
	args := []string{"pr", "close", strconv.Itoa(r.PR), "-R", r.Repo}
	if !commented {
		args = append(args, "--comment", closeComment)
	}
	out, err := d.Run(d.Home, nil, "gh", args...)
	if err != nil {
		got, _, rerr := closable(d, r)
		if rerr == nil && got.Code == PRMerged {
			return got, nil
		}
		if rerr != nil || got.Code != PRSettled && got.Code != PRClosed {
			return ClosedPR{}, fmt.Errorf("close PR %s#%d: %w: %s", r.Repo, r.PR, err, strings.TrimSpace(out))
		}
	}
	return ClosedPR{Code: PRClosed, Reason: "closed; its branch " + r.Branch + " is kept"}, nil
}

// closable reads the PR. The reply is empty when it is to be closed, and
// commented says whether its last comment is closeComment already.
func closable(d Deps, r ClosePRRequest) (got ClosedPR, commented bool, err error) {
	out, err := d.Run(d.Home, nil, "gh", "pr", "view", strconv.Itoa(r.PR), "-R", r.Repo, "--json", "state,headRefName,isCrossRepository,comments")
	if err != nil {
		if strings.Contains(out+err.Error(), "Could not resolve to a PullRequest") {
			return ClosedPR{Code: PRMissing, Reason: "GitHub has no such PR"}, false, nil
		}
		return ClosedPR{}, false, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	var pr struct {
		State string `json:"state"`
		Head  string `json:"headRefName"`
		Fork  bool   `json:"isCrossRepository"`

		Comments []struct {
			Body string `json:"body"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(out), &pr); err != nil {
		return ClosedPR{}, false, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	last := len(pr.Comments) - 1
	commented = last >= 0 && strings.TrimSpace(pr.Comments[last].Body) == closeComment
	own := !pr.Fork && pr.Head == r.Branch
	switch {
	case pr.State == "CLOSED" && own && commented:
		return ClosedPR{Code: PRClosed, Reason: "a try before this one closed it"}, true, nil
	case pr.State == "CLOSED":
		return ClosedPR{Code: PRSettled, Reason: "it was closed already"}, false, nil
	case pr.State == "MERGED":
		return ClosedPR{Code: PRMerged, Reason: "it was merged already"}, false, nil
	case pr.State != "OPEN":
		return ClosedPR{}, false, fmt.Errorf("read PR %s#%d: unknown state %q", r.Repo, r.PR, pr.State)
	case pr.Fork:
		return ClosedPR{Code: PROtherBranch, Reason: "its head " + pr.Head + " is in another repository"}, false, nil
	case pr.Head != r.Branch:
		return ClosedPR{Code: PROtherBranch, Reason: fmt.Sprintf("its head is %s, not the task's own branch %s", pr.Head, r.Branch)}, false, nil
	}
	return ClosedPR{}, commented, nil
}
