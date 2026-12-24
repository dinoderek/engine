package hostops

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// MergeBehind is what lets a PR, a task's or a plan's final one, merge while
// its head is behind its base: Approval is the server's update of the operator's approval of this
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
	case r.Plan != nil && r.Method == "rebase":
		return refuse("a plan's rebase delivery never merges while behind its base: its landed commit cannot show the base it landed on")
	case r.Behind.Readback != nil:
		if r.Behind.Approval != 0 || r.Behind.Rule != nil {
			return refuse("readback cannot grant permission")
		}
	case r.Behind.Rule != nil:
		if r.Behind.Approval != 0 || !r.Behind.Rule.valid() {
			return refuse("invalid merge rule")
		}
	case r.Behind.Approval < 1:
		return refuse("merging while behind needs the update of the operator's approval")
	}
	return nil
}

// judgeBehind compares the head with one reading of the base. A current head
// merges, with nothing to record but, for a plan's, the base it was current
// with, since the base can still move before the merge. A behind one merges only on what r.Behind
// carries, and never while GitHub itself wants the branch up to date;
// anything else hands the PR back, with what the operator's map says a
// refresh must test. A focused final request names the base it tested,
// which a current head must still be on.
func judgeBehind(d Deps, r MergeRequest, p prState) (*LandedBehind, Merged, error) {
	base, err := compareBase(d, r, p)
	if err != nil {
		if r.Behind != nil && r.Behind.Rule.scopes() {
			m := turnBehind("cannot read the comparison with " + p.Base)
			m.Refresh = &Refresh{Scope: RefreshFull}
			return nil, m, nil
		}
		return nil, Merged{}, err
	}
	if *base.Behind == 0 {
		if r.Plan != nil && r.Plan.Base != "" && r.Plan.Base != base.Base {
			return nil, movedBase(p.Base, r.Plan.Base, base.Base), nil
		}
		if r.Plan != nil && r.Behind != nil {
			b := r.Behind.record()
			b.Base = base.Base
			return &b, Merged{}, nil
		}
		return nil, Merged{}, nil
	}
	return decideBehind(d, r, p, base)
}

// comparison is one reading of a base branch: its commit, and how many
// commits of it the head lacks.
type comparison struct {
	Base   string `json:"base"`
	Behind *int   `json:"behind"`
}

func compareBase(d Deps, r MergeRequest, p prState) (comparison, error) {
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, p.Base, r.Head),
		"--jq", "{base: .base_commit.sha, behind: .behind_by}")
	if err != nil {
		return comparison{}, fmt.Errorf("compare %s with %s: %w", r.Head, p.Base, err)
	}
	var base comparison
	if err := json.Unmarshal([]byte(out), &base); err != nil {
		return comparison{}, fmt.Errorf("compare %s with %s: %w", r.Head, p.Base, err)
	}
	if base.Behind == nil || *base.Behind < 0 || !fullSHA.MatchString(base.Base) {
		return comparison{}, fmt.Errorf("compare %s with %s: GitHub's answer lacks the base commit or the commits behind: %s", r.Head, p.Base, strings.TrimSpace(out))
	}
	return base, nil
}

// decideBehind is judgeBehind's answer for a head base says is behind.
func decideBehind(d Deps, r MergeRequest, p prState, base comparison) (*LandedBehind, Merged, error) {
	var b LandedBehind
	var n need
	var rule *MergeRule
	if r.Behind != nil {
		b, rule = r.Behind.record(), r.Behind.Rule
		b.Base, b.Commits = base.Base, *base.Behind
		if rule != nil {
			n = ruleNeed(d, r, p, b)
		}
	}
	turn := func(scope, why string) (*LandedBehind, Merged, error) {
		m := turnBehind(why)
		m.Refresh = rule.refresh(scope, base.Base)
		return nil, m, nil
	}
	switch {
	case p.MergeState == "BEHIND":
		why := fmt.Sprintf("%s moved: the head is %d commits behind it, and GitHub requires an up-to-date branch, which no approval sets aside", p.Base, *base.Behind)
		if rule.scopes() && n.why != "" {
			why += "; " + n.why
		}
		return turn(cmp.Or(n.scope, RefreshFocused), why)
	case r.Behind == nil:
		return turn("", fmt.Sprintf("%s moved: the head is %d commits behind it", p.Base, *base.Behind))
	case n.why != "":
		return turn(n.scope, fmt.Sprintf("%d commits behind %s: %s", b.Commits, p.Base, n.why))
	}
	return &b, Merged{}, nil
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

// commitsBehind is how many commits of parent r's head lacks.
func commitsBehind(d Deps, r MergeRequest, parent string) (int, error) {
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, parent, r.Head), "--jq", ".behind_by")
	n := 0
	if err == nil {
		n, err = strconv.Atoi(strings.TrimSpace(out))
	}
	if err != nil {
		return 0, fmt.Errorf("compare %s with %s: %w", r.Head, parent, err)
	}
	return n, nil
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
	if b.Commits, err = commitsBehind(d, r, parent); err != nil {
		return Merged{}, err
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
