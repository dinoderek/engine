package reconcile

import (
	"strings"

	"github.com/dinoderek/engine/internal/hostops"
)

// UniqueWork says what of a done item's run cleaning up could lose, from
// its host's check of its worktree and branch (w) and the commit it landed
// at (head), or is empty when nothing: uncommitted changes, commits origin
// lacks unless the branch tip is the landed commit, an origin that could
// not be read, an open PR on the branch, or a problem it does not know. A
// live window, a merged PR or unread PRs hold no work of their own.
func UniqueWork(w hostops.Work, head string) string {
	var out []string
	for _, issue := range strings.Split(w.Problem, ", ") {
		switch {
		case issue == hostops.IssueDirty:
			out = append(out, "uncommitted changes in its worktree")
		case issue == hostops.IssueOriginUnread:
			out = append(out, "its branch could not be compared with origin")
		case issue == hostops.IssueUnpublished && (head == "" || w.Head != head):
			out = append(out, "commits on its branch that origin lacks, at "+w.Head)
		case strings.HasPrefix(issue, hostops.IssueOpenPR):
			out = append(out, "an "+issue+" on its branch")
		case issue == "", issue == hostops.IssueLive, issue == hostops.IssuePRsUnread, issue == hostops.IssueUnpublished,
			strings.HasPrefix(issue, hostops.IssueMergedPR):
		default:
			out = append(out, "what its host reports as "+issue)
		}
	}
	return strings.Join(out, "; ")
}
