package hostops

import (
	"fmt"
	"slices"
	"strings"
)

// IntegrateRequest asks to advance a plan's integration branch on origin
// from ExpectedTip to Head, a candidate of Form. Remote is as in
// PlanBranchRequest.
type IntegrateRequest struct {
	Repo        string `json:"repo"`
	Remote      string `json:"remote,omitempty"`
	Branch      string `json:"branch"`
	ExpectedTip string `json:"expected_tip"`
	Head        string `json:"head"`
	Form        string `json:"form"`
	RefreshBase string `json:"refresh_base,omitempty"`
	Tree        string `json:"tree,omitempty"`
	PriorTree   string `json:"prior_tree,omitempty"`
	// DocsOnly asks for proof that the candidate changes only Markdown.
	DocsOnly   bool `json:"docs_only,omitempty"`
	VerifyOnly bool `json:"verify_only,omitempty"`
}

// A candidate's forms. A task candidate is one commit whose sole parent is
// the expected tip. A sync candidate is a merge commit whose first parent is
// the expected tip and whose second is on origin's default branch.
const (
	FormTask = "task"
	FormSync = "sync"
	// FormRefresh requires a clean default-branch merge and the tested tree.
	// A host that only supports task and sync refuses this form before push.
	FormRefresh = "acceptance-refresh"
	// FormEdit is a task candidate on a tested tip, and requires the tested
	// tree. An older host refuses it as it does FormRefresh.
	FormEdit = "acceptance-edit"
)

// step reports whether the candidate carries evidence narrower than the full
// gate, so its trees, and what else it claims, are verified here.
func (r IntegrateRequest) step() bool { return r.Form == FormRefresh || r.Form == FormEdit }

// malformed is why the request cannot be judged, or "".
func (r IntegrateRequest) malformed() string {
	switch {
	case !fullSHA.MatchString(r.ExpectedTip) || !fullSHA.MatchString(r.Head) || !slices.Contains([]string{FormTask, FormSync, FormRefresh, FormEdit}, r.Form):
		return "integrate needs the full expected tip and head commits, and the form task, sync, acceptance-refresh or acceptance-edit"
	case r.Form == FormRefresh && !fullSHA.MatchString(r.RefreshBase):
		return "acceptance-refresh needs the full default-branch commit"
	case r.step() && (!fullSHA.MatchString(r.Tree) || !fullSHA.MatchString(r.PriorTree)):
		return r.Form + " needs both tested trees"
	case (r.VerifyOnly || r.DocsOnly) && !r.step():
		return "verify-only and docs-only need an acceptance refresh or edit"
	case r.Head == r.ExpectedTip:
		return "the head is the expected tip: there is nothing to integrate"
	}
	return ""
}

// Integrated is integrate's reply: its code, the branch's tip on origin when
// it has one, and why.
type Integrated struct {
	Code   string `json:"code"`
	Tip    string `json:"tip,omitempty"`
	Reason string `json:"reason"`
}

// integrate's codes. Already-integrated is a branch already at the head,
// such as a push whose reply was lost; stale is a branch at another tip.
const (
	IntegrateDone    = "integrated"
	IntegrateAlready = "already-integrated"
	IntegrateStale   = "stale"
	IntegrateMissing = "missing-branch"
	IntegrateInvalid = "invalid-candidate"
)

// Integrate fast-forwards the plan's branch on origin from the expected tip
// to the head. It reads the branch first: one already at the head was
// integrated, one at another tip is stale. Then it fetches the head from
// origin by its commit, checks its shape against its form, and pushes with a
// lease from the expected tip, so it never overwrites another tip. A failure
// whose effect it cannot read back is an error: the outcome is unknown.
func Integrate(d Deps, r IntegrateRequest) (Integrated, error) {
	if why := r.malformed(); why != "" {
		return Integrated{}, refuse("%s", why)
	}
	p, unlock, err := openPlanClone(d, r.Repo, r.Remote, r.Branch)
	if err != nil {
		return Integrated{}, err
	}
	defer unlock()
	tip, err := p.tip()
	if err != nil {
		return Integrated{}, err
	}
	landed := r.step() && tip == r.Head
	if !landed {
		if verdict, done := p.judgeTip(r, tip); done {
			return verdict, nil
		}
		if r.VerifyOnly {
			return Integrated{Code: IntegrateStale, Tip: tip, Reason: "the candidate is not on the plan branch"}, nil
		}
	}
	if verdict, ok, err := p.candidate(r); err != nil || !ok {
		if landed && verdict.Code == IntegrateInvalid {
			verdict.Code, verdict.Tip = IntegrateStale, tip
		}
		return verdict, err
	}
	if landed {
		verdict, _ := p.judgeTip(r, tip)
		return verdict, nil
	}
	if err := p.push(r.ExpectedTip, r.Head); err != nil {
		return p.settleIntegrate(r, err)
	}
	return Integrated{Code: IntegrateDone, Tip: r.Head, Reason: fmt.Sprintf("%s moved from %s to %s", p.branch, r.ExpectedTip, r.Head)}, nil
}

// judgeTip decides from the branch's tip on origin alone, and reports false
// when the candidate is still to be checked and pushed.
func (p planClone) judgeTip(r IntegrateRequest, tip string) (Integrated, bool) {
	switch tip {
	case r.Head:
		return Integrated{Code: IntegrateAlready, Tip: tip, Reason: p.branch + " is already at " + r.Head}, true
	case "":
		return Integrated{Code: IntegrateMissing, Reason: "origin has no branch " + p.branch}, true
	case r.ExpectedTip:
		return Integrated{}, false
	}
	return Integrated{Code: IntegrateStale, Tip: tip,
		Reason: fmt.Sprintf("%s is at %s, not the expected %s", p.branch, tip, r.ExpectedTip)}, true
}

// candidate fetches the head from origin and checks its shape. It reports
// false, with the verdict, for a candidate the contract refuses.
func (p planClone) candidate(r IntegrateRequest) (Integrated, bool, error) {
	if _, err := p.git("fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "origin", r.Head); err != nil {
		if !notOnOrigin(err) {
			return Integrated{}, false, fmt.Errorf("fetch %s from origin: %w", r.Head, err)
		}
		return invalid("neither origin nor the clone has the head %s: push the task's branch", r.Head), false, nil
	}
	if ok, err := p.isCommit(r.Head); err != nil {
		return Integrated{}, false, err
	} else if !ok {
		return invalid("%s is not a commit", r.Head), false, nil
	}
	out, err := p.git("show", "--no-patch", "--format=%P", r.Head)
	if err != nil {
		return Integrated{}, false, fmt.Errorf("read the parents of %s: %w", r.Head, err)
	}
	parents := strings.Fields(out)
	if r.Form == FormSync || r.Form == FormRefresh {
		if verdict, ok, err := p.syncCandidate(r, parents); err != nil || !ok {
			return verdict, ok, err
		}
	} else if !slices.Equal(parents, []string{r.ExpectedTip}) {
		return invalid("a task candidate is one commit whose sole parent is %s; %s has parents %v", r.ExpectedTip, r.Head, parents), false, nil
	}
	if r.step() {
		return p.testedStep(r)
	}
	return Integrated{}, true, nil
}

// testedStep proves that a step's evidence is of the tip and head it names,
// and that a documentation-only one changes only Markdown.
func (p planClone) testedStep(r IntegrateRequest) (Integrated, bool, error) {
	trees, err := p.git("rev-parse", r.ExpectedTip+"^{tree}", r.Head+"^{tree}")
	if err != nil {
		return Integrated{}, false, err
	}
	if !slices.Equal(strings.Fields(trees), []string{r.PriorTree, r.Tree}) {
		return invalid("the evidence must match the trees of the prior tip and the candidate; run the full gate"), false, nil
	}
	if !r.DocsOnly {
		return Integrated{}, true, nil
	}
	paths, err := changedPaths(func(args ...string) (string, error) { return p.d.Run(p.clone.Path, nil, "git", args...) }, r.ExpectedTip, r.Head)
	if err != nil {
		return Integrated{}, false, fmt.Errorf("read what %s changes: %w", r.Head, err)
	}
	if other := notMarkdown(paths); other != "" {
		return invalid("a documentation-only candidate changes only Markdown, not %.160q; run the focused gate", other), false, nil
	}
	return Integrated{}, true, nil
}

// syncCandidate checks the sync parents. A narrower gate than the full one
// also needs exactly Git's clean merge, without added changes.
func (p planClone) syncCandidate(r IntegrateRequest, parents []string) (Integrated, bool, error) {
	if len(parents) != 2 || parents[0] != r.ExpectedTip {
		return invalid("a sync candidate is a merge whose first parent is %s; %s has parents %v", r.ExpectedTip, r.Head, parents), false, nil
	}
	parent := parents[1]
	onDefault, err := p.onDefault(parent)
	if err != nil {
		return Integrated{}, false, err
	}
	if !onDefault {
		return invalid("a sync candidate's second parent is on origin's %s; %s is not", p.clone.Default, parent), false, nil
	}
	if r.Form == FormRefresh {
		return p.cleanRefresh(r, parent)
	}
	return Integrated{}, true, nil
}

func (p planClone) cleanRefresh(r IntegrateRequest, parent string) (Integrated, bool, error) {
	if r.RefreshBase != parent {
		return invalid("the focused gate names default-branch commit %s; the sync's second parent is %s", r.RefreshBase, parent), false, nil
	}
	tree, err := p.git("merge-tree", "--write-tree", r.ExpectedTip, parent)
	if err != nil || tree != r.Tree {
		return invalid("the tested tree is not the clean automatic merge; run the full gate for this sync"), false, nil
	}
	return Integrated{}, true, nil
}

func invalid(format string, args ...any) Integrated {
	return Integrated{Code: IntegrateInvalid, Reason: fmt.Sprintf(format, args...)}
}

// notOnOrigin reports whether a fetch failed because origin lacks the
// commit, rather than failing to reach it.
func notOnOrigin(err error) bool {
	msg := strings.ToLower(err.Error())
	return slices.ContainsFunc([]string{"not our ref", "couldn't find remote ref", "no such remote ref"}, func(s string) bool {
		return strings.Contains(msg, s)
	})
}

// settleIntegrate reads the branch again after a failed push: at the head it
// was integrated, even if the push's reply was lost; gone or at another tip
// it is judged as before the push. Still at the expected tip, or unread, the
// outcome is unknown.
func (p planClone) settleIntegrate(r IntegrateRequest, pushErr error) (Integrated, error) {
	tip, err := p.tip()
	if err != nil || tip == r.ExpectedTip {
		return Integrated{}, pushErr
	}
	if tip == r.Head {
		return Integrated{Code: IntegrateDone, Tip: tip, Reason: fmt.Sprintf("%s moved from %s to %s", p.branch, r.ExpectedTip, r.Head)}, nil
	}
	verdict, _ := p.judgeTip(r, tip)
	return verdict, nil
}
