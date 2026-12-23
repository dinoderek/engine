package hostops

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// MergeBehind is what lets a task's PR merge while its head is behind its
// base: Approval is the server's update of the operator's approval of this
// PR at this head. Rule is the alternative in relaxed mode.
type MergeBehind struct {
	Approval int        `json:"approval,omitempty"`
	Rule     *MergeRule `json:"rule,omitempty"`
	// Readback only reconstructs an earlier result. It never permits a merge.
	Readback *LandedBehind `json:"readback,omitempty"`
}

// LandedBehind is how a PR merged while its head was behind: the base commit
// judged, how many commits the head lacked of it, and what allowed it.
// Parent is the merge commit's first parent, empty when GitHub could not
// show it.
type LandedBehind struct {
	Base     string `json:"base,omitempty"`
	Commits  int    `json:"commits,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Approval int    `json:"approval,omitempty"`
	Rule     int    `json:"rule,omitempty"`
}

func checkBehind(r MergeRequest) error {
	switch {
	case r.Behind == nil:
		return nil
	case r.Plan != nil:
		return refuse("a plan's final PR never merges while behind its base")
	case r.Behind.Readback != nil:
		if r.Behind.Approval != 0 || r.Behind.Rule != nil {
			return refuse("readback cannot grant permission")
		}
	case r.Behind.Rule != nil:
		rule := r.Behind.Rule
		if r.Behind.Approval != 0 || rule.Version < 1 || len(rule.Paths) == 0 || len(rule.Checks) == 0 {
			return refuse("invalid merge rule")
		}
	case r.Behind.Approval < 1:
		return refuse("merging while behind needs the update of the operator's approval")
	}
	return nil
}

// judgeBehind compares the head with one reading of the base. A current head
// merges, with nothing to record. A behind one merges only on what r.Behind
// carries, and never while GitHub itself wants the branch up to date;
// anything else hands the PR back.
func judgeBehind(d Deps, r MergeRequest, p prState) (*LandedBehind, Merged, error) {
	query := "{base: .base_commit.sha, behind: .behind_by}"
	if r.Behind != nil && r.Behind.Rule != nil {
		query = ruleQuery
	}
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, p.Base, r.Head), "--jq", query)
	if err != nil {
		return nil, Merged{}, fmt.Errorf("compare %s with %s: %w", r.Head, p.Base, err)
	}
	var base comparison
	if err := json.Unmarshal([]byte(out), &base); err != nil {
		return nil, Merged{}, fmt.Errorf("compare %s with %s: %w", r.Head, p.Base, err)
	}
	if base.Behind == nil || *base.Behind < 0 || !fullSHA.MatchString(base.Base) {
		return nil, Merged{}, fmt.Errorf("compare %s with %s: GitHub's answer lacks the base commit or the commits behind: %s", r.Head, p.Base, strings.TrimSpace(out))
	}
	switch {
	case *base.Behind == 0:
		return nil, Merged{}, nil
	case p.MergeState == "BEHIND":
		return nil, turnBehind(fmt.Sprintf("%s moved: the head is %d commits behind it, and GitHub requires an up-to-date branch, which no approval sets aside", p.Base, *base.Behind)), nil
	case r.Behind != nil:
		b := r.Behind.record()
		b.Base, b.Commits = base.Base, *base.Behind
		if b.Rule != 0 {
			if why := ruleFailure(d, r, p, b, base.Files); why != "" {
				return nil, turnBehind(fmt.Sprintf("%d commits behind %s: %s", b.Commits, p.Base, why)), nil
			}
		}
		return &b, Merged{}, nil
	}
	return nil, turnBehind(fmt.Sprintf("%s moved: the head is %d commits behind it", p.Base, *base.Behind)), nil
}

func (m MergeBehind) record() LandedBehind {
	if m.Readback != nil {
		return *m.Readback
	}
	if m.Rule != nil {
		return LandedBehind{Rule: m.Rule.Version}
	}
	return LandedBehind{Approval: m.Approval}
}

func (b LandedBehind) permission() string {
	if b.Rule != 0 {
		return fmt.Sprintf("the relaxed rule (repository version %d)", b.Rule)
	}
	return fmt.Sprintf("the operator's approval (update %d)", b.Approval)
}

func turnBehind(why string) Merged {
	return Merged{Outcome: MergeRefused, Code: CodeBehind, Reason: why + "; merge it in and gate again"}
}

// wantsCurrent reports whether a failed gh pr merge, by what gh said, was
// refused because GitHub requires the branch to be up to date with its base.
func wantsCurrent(said string) bool {
	msg := strings.ToLower(said)
	return slices.ContainsFunc([]string{"not up to date", "not up-to-date", "out of date", "out-of-date", "must be up to date", "must be up-to-date"},
		func(s string) bool { return strings.Contains(msg, s) })
}

// mergedBehind is the reply for the merge just made of a head that b says
// was behind: it reads the merge commit's first parent, to say whether the
// base moved after it was judged. The merge stands whatever that read says.
func mergedBehind(d Deps, r MergeRequest, branch string, b LandedBehind) Merged {
	after := "a rebase merge cannot show whether " + branch + " moved in between"
	if r.Method != "rebase" {
		parent, err := landedParent(d, r)
		b.Parent = parent
		switch {
		case err != nil:
			after = "whether " + branch + " moved in between is unknown: " + err.Error()
		case parent == b.Base:
			after = "the merge commit's first parent is that base"
		default:
			after = branch + " moved in between: the merge commit's first parent is " + parent
		}
	}
	return Merged{Outcome: MergeDone, Code: CodeMerged, Behind: &b, Reason: fmt.Sprintf("merged at %s, %d commits behind %s at %s, on %s; %s",
		r.Head, b.Commits, branch, b.Base, b.permission(), after)}
}

// recoverBehind is the reply for a PR found merged at the approved head,
// whose merge's own reply was lost: the base it landed on, its merge
// commit's first parent, stands for the one judged. An unread one is an
// error, so the next call reads it again; nothing is merged twice.
func recoverBehind(d Deps, r MergeRequest, m Merged) (Merged, error) {
	b := r.Behind.record()
	if r.Method == "rebase" {
		m.Reason += fmt.Sprintf(", with %s to merge while behind; a rebase merge cannot show the base it landed on", b.permission())
		m.Behind = &b
		return m, nil
	}
	parent, err := landedParent(d, r)
	if err != nil {
		return Merged{}, err
	}
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, parent, r.Head), "--jq", ".behind_by")
	if err != nil {
		return Merged{}, fmt.Errorf("compare %s with %s: %w", r.Head, parent, err)
	}
	if b.Commits, err = strconv.Atoi(strings.TrimSpace(out)); err != nil {
		return Merged{}, fmt.Errorf("compare %s with %s: %w", r.Head, parent, err)
	}
	if b.Commits == 0 {
		return m, nil
	}
	b.Base, b.Parent = parent, parent
	m.Reason += fmt.Sprintf(", %d commits behind the base it landed on, %s, on %s", b.Commits, parent, b.permission())
	m.Behind = &b
	return m, nil
}

// landedParent is the first parent of r's merge commit, as GitHub shows it.
func landedParent(d Deps, r MergeRequest) (string, error) {
	p, err := readLanded(d, r)
	if err != nil {
		return "", err
	}
	if !fullSHA.MatchString(p.MergeCommit.Oid) {
		return "", fmt.Errorf("read back merged PR %s#%d: GitHub shows no merge commit", r.Repo, r.PR)
	}
	c, err := landedCommit(d, r.Repo, p.MergeCommit.Oid)
	if err == nil && !fullSHA.MatchString(c.Parent) {
		err = fmt.Errorf("read the merge commit %s: GitHub shows no parent", p.MergeCommit.Oid)
	}
	return c.Parent, err
}
