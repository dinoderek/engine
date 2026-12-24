package hostops

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/session"
)

// MaxWorkDiff is the most bytes of a diff WorkDiff returns.
const MaxWorkDiff = 64 << 10

// WorkDiffRequest names a control run's checkout: its run and branch, and
// the branch its work started from, the default branch when empty.
type WorkDiffRequest struct {
	RunID, Branch, Base string
}

// WorkDiffReply is what a run changed: its files, then its patch. Cut says
// the patch went on past MaxWorkDiff.
type WorkDiffReply struct {
	Diff string `json:"diff"`
	Cut  bool   `json:"cut,omitempty"`
}

// WorkDiff reads what a run’s worktree changed in tracked files, committed or not, since it
// left origin's base branch as this host last fetched it. It only reads: no
// fetch, no index update, and no diff program or filter the repo configures.
func WorkDiff(d Deps, r WorkDiffRequest) (WorkDiffReply, error) {
	dir, err := session.RunDir(d.Home, r.RunID)
	if err != nil {
		return WorkDiffReply{}, refuse("%v", err)
	}
	rec, err := session.ReadRecord(dir)
	if err != nil || !rec.Control || rec.RunID != r.RunID || rec.Branch != r.Branch || r.Branch == "" || rec.Worktree == "" {
		return WorkDiffReply{}, refuse("cannot verify run and branch")
	}
	base := "refs/remotes/origin/HEAD"
	if r.Base != "" {
		base = "refs/remotes/origin/" + r.Base
	}
	git := func(args ...string) (string, error) {
		return d.Run(rec.Worktree, []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}, "git", args...)
	}
	out, err := git("merge-base", base, "HEAD")
	if err != nil {
		return WorkDiffReply{}, err
	}
	shared := strings.TrimSpace(out)
	if !fullSHA.MatchString(shared) {
		return WorkDiffReply{}, fmt.Errorf("unexpected merge base %q", shared)
	}
	diff, err := git("diff", "--no-ext-diff", "--no-textconv", "--no-color", "--stat", "--patch", shared, "--")
	if err != nil {
		return WorkDiffReply{}, err
	}
	if len(diff) <= MaxWorkDiff {
		return WorkDiffReply{Diff: diff}, nil
	}
	end := MaxWorkDiff
	for end > 0 && !utf8.RuneStart(diff[end]) {
		end--
	}
	return WorkDiffReply{Diff: diff[:end], Cut: true}, nil
}
