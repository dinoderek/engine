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
}

// A candidate's forms. A task candidate is one commit whose sole parent is
// the expected tip. A sync candidate is a merge commit whose first parent is
// the expected tip and whose second is on origin's default branch.
const (
	FormTask = "task"
	FormSync = "sync"
)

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
	if !fullSHA.MatchString(r.ExpectedTip) || !fullSHA.MatchString(r.Head) || !slices.Contains([]string{FormTask, FormSync}, r.Form) {
		return Integrated{}, refuse("integrate needs the full expected tip and head commits, and the form task or sync")
	}
	if r.Head == r.ExpectedTip {
		return Integrated{}, refuse("the head is the expected tip: there is nothing to integrate")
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
	if verdict, done := p.judgeTip(r, tip); done {
		return verdict, nil
	}
	if verdict, ok, err := p.candidate(r); err != nil || !ok {
		return verdict, err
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
	switch {
	case r.Form == FormTask && !slices.Equal(parents, []string{r.ExpectedTip}):
		return invalid("a task candidate is one commit whose sole parent is %s; %s has parents %v", r.ExpectedTip, r.Head, parents), false, nil
	case r.Form == FormSync && (len(parents) != 2 || parents[0] != r.ExpectedTip):
		return invalid("a sync candidate is a merge whose first parent is %s; %s has parents %v", r.ExpectedTip, r.Head, parents), false, nil
	case r.Form == FormSync:
		return p.syncFromDefault(parents[1])
	}
	return Integrated{}, true, nil
}

// syncFromDefault accepts a sync candidate whose second parent is on
// origin's default branch.
func (p planClone) syncFromDefault(parent string) (Integrated, bool, error) {
	onDefault, err := p.onDefault(parent)
	if err != nil || onDefault {
		return Integrated{}, onDefault, err
	}
	return invalid("a sync candidate's second parent is on origin's %s; %s is not", p.clone.Default, parent), false, nil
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
