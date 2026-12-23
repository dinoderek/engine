package hostops

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// MergeRequest is what the coordinator asks a task's host to merge: the PR,
// the head commit that was reviewed and gated, and the repo's merge method.
type MergeRequest struct {
	Repo   string `json:"repo"`
	PR     int    `json:"pr"`
	Head   string `json:"head"`
	Method string `json:"method"`
	// Plan, for a plan's final PR, binds the merge to the plan's branch,
	// tip and required checks (PlanMerge); nil is a task's PR.
	Plan *PlanMerge `json:"plan,omitempty"`
	// Behind lets the PR merge while behind its base; nil merges only a
	// current head.
	Behind *MergeBehind `json:"behind,omitempty"`
}

// Merge's outcomes. A refusal hands the PR back to its executor; pending
// means nothing is wrong yet, such as checks still running.
const (
	MergeDone    = "merged"
	MergeRefused = "refused"
	MergePending = "pending"
)

// The codes that say why a merge has its outcome, for the merge queue.
const (
	CodeStillOpen        = "still-open"
	CodeMerged           = "merged"
	CodeMergedElsewhere  = "merged-elsewhere"
	CodeClosed           = "closed"
	CodeHeadMoved        = "head-moved"
	CodeRed              = "red"
	CodeBlocked          = "blocked"
	CodeConflict         = "conflict"
	CodeBehind           = "behind"
	CodePendingChecks    = "pending-checks"
	CodePendingMergeable = "pending-mergeable"
	CodeInvalid          = "invalid"
)

// Merged is merge's reply. A plan's final PR's merge also gives the head
// it merged at and, once landed, the merge commit its default branch holds.
type Merged struct {
	Outcome string `json:"outcome"`
	Code    string `json:"code"`
	Reason  string `json:"reason"`
	Head    string `json:"head,omitempty"`
	Commit  string `json:"commit,omitempty"`
	// Behind is set when the merge was made while the head was behind.
	Behind *LandedBehind `json:"behind,omitempty"`
	// Refresh, on a head handed back as behind, is what the operator's map
	// says it must test; nil when no map says.
	Refresh *Refresh `json:"refresh,omitempty"`
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// prState is the part of gh pr view the merge reads.
type prState struct {
	State          string    `json:"state"`
	Head           string    `json:"headRefOid"`
	Base           string    `json:"baseRefName"`
	Mergeable      string    `json:"mergeable"`
	MergeState     string    `json:"mergeStateStatus"`
	ReviewDecision string    `json:"reviewDecision"`
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	Checks         []prCheck `json:"statusCheckRollup"`
}

type prCheck struct {
	Type       string    `json:"__typename"`
	Name       string    `json:"name"`
	Context    string    `json:"context"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	State      string    `json:"state"`
	StartedAt  time.Time `json:"startedAt"`
	CreatedAt  time.Time `json:"createdAt"`
}

func (c prCheck) name() string {
	if c.Type == "StatusContext" {
		return c.Context
	}
	return c.Name
}

func (c prCheck) start() time.Time {
	if c.StartedAt.IsZero() {
		return c.CreatedAt
	}
	return c.StartedAt
}

// Merge merges a PR with this host's gh, pinned to the reviewed head, once
// the PR is open at that head, every check is green, it is mergeable, no
// branch rule blocks it and the base branch is in the head's history, or
// r.Behind lets it merge without (judgeBehind). A PR
// already merged at that head is reported merged, so a merge whose result
// was lost is never retried. A plan's final PR must first pass judgePlan,
// and is reported merged only once landed verifies it.
func Merge(d Deps, r MergeRequest) (Merged, error) {
	if _, err := session.ParseRepo(r.Repo); err != nil {
		return Merged{}, refuse("%v", err)
	}
	if r.PR < 1 || !fullSHA.MatchString(r.Head) || !slices.Contains([]string{"squash", "merge", "rebase"}, r.Method) {
		return Merged{}, refuse("merge needs a PR number, the full head commit and squash, merge or rebase")
	}
	if err := checkBehind(r); err != nil {
		return Merged{}, err
	}
	fields := "state,headRefOid,baseRefName,mergeable,mergeStateStatus,reviewDecision,statusCheckRollup,title,body"
	if r.Plan != nil {
		if err := checkPlanMerge(r); err != nil {
			return Merged{}, err
		}
		fields += planFields
	}
	pr := strconv.Itoa(r.PR)
	out, err := d.Run(d.Home, nil, "gh", "pr", "view", pr, "-R", r.Repo, "--json", fields)
	if err != nil {
		return Merged{}, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	var p prState
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		return Merged{}, fmt.Errorf("read PR %s#%d: %w", r.Repo, r.PR, err)
	}
	if r.Plan != nil {
		if verdict, done, err := judgePlan(d, r, out, p); err != nil || done {
			return verdict, err
		}
	}
	if verdict, done := judge(p, r.Head); done {
		// A fresh rule never authorized a merge we found already made.
		// Numeric approvals also support callers without saved readback.
		permitted := r.Behind != nil && r.Behind.Rule == nil
		switch {
		case verdict.Code != CodeMerged:
		case r.Plan != nil && permitted:
			b := r.Behind.record()
			return landed(d, r, p.Base, &b)
		case r.Plan != nil:
			return landed(d, r, p.Base, nil)
		case permitted:
			return recoverBehind(d, r, verdict)
		}
		return verdict, nil
	}
	if r.Behind != nil && r.Behind.Readback != nil {
		return Merged{Outcome: MergePending, Code: CodeStillOpen, Reason: "the earlier call did not merge the PR"}, nil
	}
	behind, verdict, err := mergeBase(d, r, p)
	if err != nil || verdict.Code != "" {
		return verdict, err
	}
	return mergeNow(d, r, p, behind)
}

// mergeNow merges the judged PR, pinned to its head. behind is set when the
// head may merge while behind its base; with no commits, a plan's head was
// current with the base it names.
func mergeNow(d Deps, r MergeRequest, p prState, behind *LandedBehind) (Merged, error) {
	pr := strconv.Itoa(r.PR)
	if out, err := d.Run(d.Home, nil, "gh", "pr", "merge", pr, "-R", r.Repo, "--"+r.Method, "--match-head-commit", r.Head,
		"--subject", fmt.Sprintf("%s (#%d)", p.Title, r.PR), "--body", p.Body); err != nil {
		// Only what gh printed says why: the error may hold the command
		// line, the PR's title and body with it, or no more than a status.
		said := strings.TrimSpace(out)
		if (r.Plan == nil || behind != nil && behind.Commits > 0) && wantsCurrent(said) {
			m := turnBehind("GitHub requires an up-to-date branch, which no approval sets aside: " + said)
			if behind != nil {
				m.Refresh = r.Behind.Rule.refresh(RefreshFocused, behind.Base)
			}
			return m, nil
		}
		if policy(said) {
			return Merged{Outcome: MergeRefused, Code: CodeBlocked, Reason: "a branch rule blocks the merge: " + said}, nil
		}
		if !strings.Contains(err.Error(), said) {
			err = fmt.Errorf("%w: %s", err, said)
		}
		return Merged{}, fmt.Errorf("merge PR %s#%d: %w", r.Repo, r.PR, err)
	}
	if r.Plan != nil {
		return landed(d, r, p.Base, behind)
	}
	if behind != nil {
		return mergedBehind(d, r, p.Base, *behind), nil
	}
	return Merged{Outcome: MergeDone, Code: CodeMerged, Reason: "merged at " + r.Head}, nil
}

// mergeBase checks a head against its base (judgeBehind). A plan's with no
// permission to be behind must be current, or on the exact default branch
// commit for a focused acceptance sync whose parents have already been
// verified.
func mergeBase(d Deps, r MergeRequest, p prState) (*LandedBehind, Merged, error) {
	if r.Plan == nil || r.Behind != nil {
		return judgeBehind(d, r, p)
	}
	verdict, err := planBase(d, r, p.Base)
	return nil, verdict, err
}

func planBase(d Deps, r MergeRequest, branch string) (Merged, error) {
	query := ".behind_by"
	if r.Plan.Base != "" {
		query = ".base_commit.sha"
	}
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, branch, r.Head), "--jq", query)
	if err != nil {
		return Merged{}, fmt.Errorf("compare %s with %s: %w", r.Head, branch, err)
	}
	got := strings.TrimSpace(out)
	if query == ".base_commit.sha" {
		if got != r.Plan.Base {
			return movedBase(branch, r.Plan.Base, got), nil
		}
	} else if got != "0" {
		return Merged{Outcome: MergeRefused, Code: CodeBehind, Reason: fmt.Sprintf("%s moved: the head is %s commits behind it; merge it in and gate again", branch, got)}, nil
	}
	return Merged{}, nil
}

// movedBase hands back a focused final request whose tested base is not
// branch's commit now.
func movedBase(branch, tested, now string) Merged {
	return Merged{Outcome: MergeRefused, Code: CodeBehind,
		Reason: fmt.Sprintf("%s moved: the focused gate tested base %s, now %s; validate against the current base", branch, tested, now)}
}

// policy reports whether a failed gh pr merge, by what gh said, was refused
// by a branch rule, rather than failing.
func policy(said string) bool {
	msg := strings.ToLower(said)
	return slices.ContainsFunc([]string{"base branch policy", "protected branch", "review is required", "approving review"}, func(s string) bool {
		return strings.Contains(msg, s)
	})
}

// judge decides from the PR alone, and reports false when the base must
// still be compared.
func judge(p prState, head string) (Merged, bool) {
	switch {
	case p.State == "MERGED" && p.Head == head:
		return Merged{Outcome: MergeDone, Code: CodeMerged, Reason: "already merged at " + head}, true
	case p.State == "MERGED":
		return Merged{Outcome: MergeRefused, Code: CodeMergedElsewhere, Reason: "the PR merged at " + p.Head + ", not the reviewed " + head}, true
	case p.State != "OPEN":
		return Merged{Outcome: MergeRefused, Code: CodeClosed, Reason: "the PR is " + strings.ToLower(p.State)}, true
	case p.Head != head:
		return Merged{Outcome: MergeRefused, Code: CodeHeadMoved, Reason: "the PR's head is " + p.Head + ", not the reviewed " + head + "; gate and review it again"}, true
	}
	if failed, pending := checks(p); failed != "" {
		return Merged{Outcome: MergeRefused, Code: CodeRed, Reason: "check " + failed + " is not green"}, true
	} else if pending != "" {
		return Merged{Outcome: MergePending, Code: CodePendingChecks, Reason: "check " + pending + " is still running"}, true
	}
	switch p.Mergeable {
	case "MERGEABLE":
	case "CONFLICTING":
		return Merged{Outcome: MergeRefused, Code: CodeConflict, Reason: "the PR conflicts with " + p.Base + "; merge it in and gate again"}, true
	default:
		return Merged{Outcome: MergePending, Code: CodePendingMergeable, Reason: "GitHub has not worked out whether the PR is mergeable"}, true
	}
	if slices.Contains([]string{"REVIEW_REQUIRED", "CHANGES_REQUESTED"}, p.ReviewDecision) {
		return Merged{Outcome: MergeRefused, Code: CodeBlocked, Reason: "a branch rule blocks the merge: review decision " + p.ReviewDecision}, true
	}
	switch {
	case p.MergeState == "BLOCKED" && len(p.Checks) == 0:
		// Required checks that have not registered yet block it too.
		return Merged{Outcome: MergePending, Code: CodePendingChecks, Reason: "the PR is blocked and no check has reported yet"}, true
	case p.MergeState == "BLOCKED":
		return Merged{Outcome: MergeRefused, Code: CodeBlocked, Reason: "a branch rule blocks the merge (merge state BLOCKED)"}, true
	}
	return Merged{}, false
}

// checks judges only the newest run per name. Ties select the later rollup
// entry; undated runs sort before dated runs.
func checks(p prState) (failed, pending string) {
	newest := make(map[string]prCheck)
	var names []string
	for _, c := range p.Checks {
		name := c.name()
		old, exists := newest[name]
		if !exists {
			names = append(names, name)
		}
		if !exists || !c.start().Before(old.start()) {
			newest[name] = c
		}
	}
	for _, name := range names {
		c := newest[name]
		ok, waiting := false, false
		if c.Type == "StatusContext" {
			name, ok, waiting = c.Context, c.State == "SUCCESS", c.State == "PENDING" || c.State == "EXPECTED"
		} else {
			ok = slices.Contains([]string{"SUCCESS", "NEUTRAL", "SKIPPED"}, c.Conclusion)
			waiting = c.Status != "COMPLETED"
		}
		switch {
		case waiting && pending == "":
			pending = name
		case !waiting && !ok && failed == "":
			failed = name
		}
	}
	return failed, pending
}
