package hostops

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// PlanMerge binds a plan's final PR to what the plan recorded: its
// integration branch, the integrated tip that was gated and reviewed, and
// the names of the checks its gate contract requires on that tip.
type PlanMerge struct {
	Branch string   `json:"branch"`
	Tip    string   `json:"tip"`
	Checks []string `json:"checks"`
	// Base and Tree bind a focused acceptance request to its tested merge.
	Base string `json:"base,omitempty"`
	Tree string `json:"tree,omitempty"`
}

// The codes only a plan's final PR gets. Merged-outside is a final PR merged
// at a head other than the plan's tip: never a delivery, the operator's to
// check.
const (
	CodeWrongSource   = "wrong-source"
	CodeWrongBase     = "wrong-base"
	CodeOmitted       = "omitted-commits"
	CodeMissingCheck  = "missing-check"
	CodeMergedOutside = "merged-outside"
)

// planPR is the part of gh pr view a plan's binding reads.
type planPR struct {
	HeadRef   string `json:"headRefName"`
	CrossRepo bool   `json:"isCrossRepository"`
	HeadRepo  struct {
		Name string `json:"name"`
	} `json:"headRepository"`
	HeadOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
}

const planFields = ",headRefName,isCrossRepository,headRepository,headRepositoryOwner"

func checkPlanMerge(r MergeRequest) error {
	p := r.Plan
	if !validBranch(p.Branch) || !fullSHA.MatchString(p.Tip) {
		return refuse("a plan's merge needs its integration branch and the full integrated tip")
	}
	if (p.Base != "" || p.Tree != "") && (!fullSHA.MatchString(p.Base) || !fullSHA.MatchString(p.Tree)) {
		return refuse("a focused plan merge needs the full default-branch commit and tested tree")
	}
	if p.Base != "" && r.Method == "rebase" {
		return refuse("rebase delivery needs the full gate because its landed base cannot be verified from the merge commit")
	}
	if p.Tip != r.Head {
		return refuse("a plan's final PR merges only at its integrated tip %s, not %s", p.Tip, r.Head)
	}
	if len(p.Checks) == 0 || slices.Contains(p.Checks, "") {
		return refuse("a plan's merge needs the names of the checks its gate contract requires")
	}
	return nil
}

// judgePlan binds the final PR to the plan before the task-mode verdicts
// apply: source and target first, then a merge at another head, then the
// head and its ancestry, then every named check. It reports false when the
// PR passes, for judge and the base comparison to decide.
func judgePlan(d Deps, r MergeRequest, raw string, p prState) (Merged, bool, error) {
	var b planPR
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return Merged{}, false, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	source := b.HeadOwner.Login + "/" + b.HeadRepo.Name
	if b.CrossRepo || !strings.EqualFold(source, r.Repo) || b.HeadRef != r.Plan.Branch {
		return Merged{Outcome: MergeRefused, Code: CodeWrongSource, Reason: fmt.Sprintf("the PR's head is %s:%s, not the plan's branch %s in %s", source, b.HeadRef, r.Plan.Branch, r.Repo)}, true, nil
	}
	def, err := d.Run(d.Home, nil, "gh", "repo", "view", r.Repo, "--json", "defaultBranchRef", "--jq", ".defaultBranchRef.name")
	if err != nil {
		return Merged{}, false, fmt.Errorf("read the default branch of %s: %w", r.Repo, err)
	}
	if def = strings.TrimSpace(def); def == "" || p.Base != def {
		return Merged{Outcome: MergeRefused, Code: CodeWrongBase, Reason: fmt.Sprintf("the PR targets %s, not the default branch %s", p.Base, def)}, true, nil
	}
	switch {
	case p.State == "MERGED" && p.Head != r.Head:
		return Merged{Outcome: MergeRefused, Code: CodeMergedOutside, Head: p.Head,
			Reason: "the plan's PR merged at " + p.Head + ", not its tested tip " + r.Head + "; the plan is not delivered: tell the operator"}, true, nil
	case p.State == "OPEN" && p.Head != r.Head:
		return headOffTip(d, r, p.Head)
	case p.State != "OPEN":
		return Merged{}, false, nil
	}
	if m, done := namedChecks(p, r.Plan.Checks); done {
		return m, true, nil
	}
	return Merged{}, false, nil
}

// headOffTip judges an open PR whose head is not the plan's tip: one that
// lacks the tip omits integrated commits; one that holds it has moved on.
func headOffTip(d Deps, r MergeRequest, head string) (Merged, bool, error) {
	behind, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, r.Plan.Tip, head), "--jq", ".behind_by")
	if err != nil {
		return Merged{}, false, fmt.Errorf("compare %s with the plan's tip %s: %w", head, r.Plan.Tip, err)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(behind)); err != nil || n != 0 {
		return Merged{Outcome: MergeRefused, Code: CodeOmitted, Reason: fmt.Sprintf("the PR's head %s lacks the plan's tip %s: it omits integrated commits", head, r.Plan.Tip)}, true, nil
	}
	return Merged{Outcome: MergeRefused, Code: CodeHeadMoved, Reason: "the PR's head is " + head + ", not the plan's tested tip " + r.Head + "; gate and review it again"}, true, nil
}

// namedChecks requires every named check's newest run to be present and
// successful: no checks at all, or a skipped or neutral one, is not green.
// A missing check waits while other checks run, or while none has reported,
// since it may not have registered yet.
func namedChecks(p prState, names []string) (Merged, bool) {
	newest := make(map[string]prCheck)
	for _, c := range p.Checks {
		if old, ok := newest[c.name()]; !ok || !c.start().Before(old.start()) {
			newest[c.name()] = c
		}
	}
	if len(p.Checks) == 0 {
		// Nothing has reported yet: never green, but not yet refused either.
		return Merged{Outcome: MergePending, Code: CodePendingChecks, Reason: "no check has reported on " + p.Head + " yet"}, true
	}
	_, running := checks(p)
	for _, name := range names {
		c, ok := newest[name]
		switch {
		case !ok && running != "":
			return Merged{Outcome: MergePending, Code: CodePendingChecks, Reason: "required check " + name + " has not reported while " + running + " runs"}, true
		case !ok:
			return Merged{Outcome: MergeRefused, Code: CodeMissingCheck, Reason: "required check " + name + " has not run on " + p.Head}, true
		}
		switch _, pending := checks(prState{Checks: []prCheck{c}}); {
		case pending != "":
			return Merged{Outcome: MergePending, Code: CodePendingChecks, Reason: "required check " + name + " is still running"}, true
		case !succeeded(c):
			// Skipped or neutral is green for a task, never for the plan's gate.
			return Merged{Outcome: MergeRefused, Code: CodeRed, Reason: "required check " + name + " did not succeed"}, true
		}
	}
	return Merged{}, false
}

// succeeded reports whether a check's run succeeded outright.
func succeeded(c prCheck) bool {
	if c.Type == "StatusContext" {
		return c.State == "SUCCESS"
	}
	return c.Conclusion == "SUCCESS"
}

// landedPR is the part of gh pr view that landed reads back.
type landedPR struct {
	State       string `json:"state"`
	Head        string `json:"headRefOid"`
	MergeCommit struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

// readLanded reads r's PR back after its merge.
func readLanded(d Deps, r MergeRequest) (landedPR, error) {
	var p landedPR
	out, err := d.Run(d.Home, nil, "gh", "pr", "view", strconv.Itoa(r.PR), "-R", r.Repo, "--json", "state,headRefOid,mergeCommit")
	if err == nil {
		err = json.Unmarshal([]byte(out), &p)
	}
	if err != nil {
		return p, fmt.Errorf("read back merged PR %s#%d: %w", r.Repo, r.PR, err)
	}
	return p, nil
}

// commitShape is a landed commit's tree and first parent.
type commitShape struct{ Tree, Parent string }

func landedCommit(d Deps, repo, commit string) (commitShape, error) {
	var c commitShape
	out, err := d.Run(d.Home, nil, "gh", "api", "repos/"+repo+"/git/commits/"+commit,
		"--jq", "{tree: .tree.sha, parent: .parents[0].sha}")
	if err == nil {
		err = json.Unmarshal([]byte(out), &c)
	}
	if err != nil {
		return c, fmt.Errorf("read the landed commit %s: %w", commit, err)
	}
	return c, nil
}

// landed reads back a plan's final PR that merged, or reads as merged, at
// its tip: GitHub must show it merged at that head, with a merge commit that
// base, the default branch, holds, whatever the merge method. Only then is it
// merged, with the head and the commit for the coordinator to record. A read
// that does not show all of that is an error: an unknown outcome, read back
// again by the next call, never a verdict. behind is what allowed the merge
// to be made while behind its base, with the base judged when one was; nil
// allows none.
func landed(d Deps, r MergeRequest, base string, behind *LandedBehind) (Merged, error) {
	p, err := readLanded(d, r)
	if err != nil {
		return Merged{}, err
	}
	commit := p.MergeCommit.Oid
	if p.State != "MERGED" || p.Head != r.Head || !fullSHA.MatchString(commit) {
		return Merged{}, fmt.Errorf("read back merged PR %s#%d: GitHub shows it %s at %s with merge commit %q, not merged at %s",
			r.Repo, r.PR, strings.ToLower(p.State), p.Head, commit, r.Head)
	}
	ahead, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, base, commit), "--jq", ".ahead_by")
	if err != nil {
		return Merged{}, fmt.Errorf("check %s holds the merge commit %s: %w", base, commit, err)
	}
	if n := strings.TrimSpace(ahead); n != "0" {
		return Merged{}, fmt.Errorf("the merge commit %s is not on %s yet: %s commits of it are not", commit, base, n)
	}
	m := Merged{Outcome: MergeDone, Code: CodeMerged, Head: r.Head, Commit: commit,
		Reason: fmt.Sprintf("merged at %s as %s, which %s holds", r.Head, commit, base)}
	if behind != nil {
		if m.Behind, err = planBehind(d, r, commit, *behind); err != nil {
			return Merged{}, err
		}
	}
	if m.Behind != nil {
		m.Reason += "; " + m.Behind.landing(base)
		return m, nil
	}
	if r.Plan.Base != "" {
		why, err := verifyLandedRefresh(d, r, commit)
		if err != nil {
			return Merged{}, err
		}
		if why != "" {
			return Merged{Outcome: MergeRefused, Code: CodeMergedOutside, Head: r.Head, Commit: commit, Reason: why}, nil
		}
	}
	return m, nil
}

// planBehind completes b from the landed commit's first parent, or is nil
// when the merge was not behind: judged current, it landed on that very
// base, or, with its judgement lost with its reply, on a commit the head
// holds. Such a lost judgement records the base it landed on as the one
// judged.
func planBehind(d Deps, r MergeRequest, commit string, b LandedBehind) (*LandedBehind, error) {
	c, err := landedCommit(d, r.Repo, commit)
	if err != nil {
		return nil, err
	}
	if !fullSHA.MatchString(c.Parent) {
		return nil, fmt.Errorf("read the landed commit %s: GitHub shows no parent", commit)
	}
	b.Parent = c.Parent
	if b.Base != "" {
		if b.Commits == 0 && b.Parent == b.Base {
			return nil, nil
		}
		return &b, nil
	}
	if b.Commits, err = commitsBehind(d, r, c.Parent); err != nil || b.Commits == 0 {
		return nil, err
	}
	b.Base = c.Parent
	return &b, nil
}

// landing says how b, a plan's final PR, merged while behind branch.
func (b LandedBehind) landing(branch string) string {
	text := fmt.Sprintf("%d commits behind %s at %s, on %s", b.Commits, branch, b.Base, b.permission())
	if b.Parent != b.Base {
		text += fmt.Sprintf("; %s moved in between, and it landed on %s", branch, b.Parent)
	}
	return text
}

// verifyLandedRefresh checks the landed tree and first parent against the
// tested tree and exact base of a focused squash or merge delivery.
func verifyLandedRefresh(d Deps, r MergeRequest, commit string) (string, error) {
	landed, err := landedCommit(d, r.Repo, commit)
	if err != nil {
		return "", err
	}
	if landed.Tree != r.Plan.Tree || landed.Parent != r.Plan.Base {
		return fmt.Sprintf("the PR merged as %s outside its focused gate's tested base or tree; tell the operator", commit), nil
	}
	return "", nil
}
