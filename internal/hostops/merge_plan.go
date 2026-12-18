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
		return Merged{MergeRefused, CodeWrongSource, fmt.Sprintf("the PR's head is %s:%s, not the plan's branch %s in %s", source, b.HeadRef, r.Plan.Branch, r.Repo)}, true, nil
	}
	def, err := d.Run(d.Home, nil, "gh", "repo", "view", r.Repo, "--json", "defaultBranchRef", "--jq", ".defaultBranchRef.name")
	if err != nil {
		return Merged{}, false, fmt.Errorf("read the default branch of %s: %w", r.Repo, err)
	}
	if def = strings.TrimSpace(def); def == "" || p.Base != def {
		return Merged{MergeRefused, CodeWrongBase, fmt.Sprintf("the PR targets %s, not the default branch %s", p.Base, def)}, true, nil
	}
	switch {
	case p.State == "MERGED" && p.Head != r.Head:
		return Merged{MergeRefused, CodeMergedOutside, "the plan's PR merged at " + p.Head + ", not its tested tip " + r.Head + "; the plan is not delivered: tell the operator"}, true, nil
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
		return Merged{MergeRefused, CodeOmitted, fmt.Sprintf("the PR's head %s lacks the plan's tip %s: it omits integrated commits", head, r.Plan.Tip)}, true, nil
	}
	return Merged{MergeRefused, CodeHeadMoved, "the PR's head is " + head + ", not the plan's tested tip " + r.Head + "; gate and review it again"}, true, nil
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
		return Merged{MergePending, CodePendingChecks, "no check has reported on " + p.Head + " yet"}, true
	}
	_, running := checks(p)
	for _, name := range names {
		c, ok := newest[name]
		switch {
		case !ok && running != "":
			return Merged{MergePending, CodePendingChecks, "required check " + name + " has not reported while " + running + " runs"}, true
		case !ok:
			return Merged{MergeRefused, CodeMissingCheck, "required check " + name + " has not run on " + p.Head}, true
		}
		switch _, pending := checks(prState{Checks: []prCheck{c}}); {
		case pending != "":
			return Merged{MergePending, CodePendingChecks, "required check " + name + " is still running"}, true
		case !succeeded(c):
			// Skipped or neutral is green for a task, never for the plan's gate.
			return Merged{MergeRefused, CodeRed, "required check " + name + " did not succeed"}, true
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
