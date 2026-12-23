package hostops

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

const mergedAs = "c0a1000000000000000000000000000000000000"

// approvedRequest is the reviewed PR's merge with the operator's approval.
func approvedRequest(method string) MergeRequest {
	return MergeRequest{Repo: "o/r", PR: 42, Head: reviewed, Method: method, Behind: &MergeBehind{Approval: 17}}
}

// landing is a ghFake whose PR, once merged, shows a merge commit on parent.
type landing struct {
	ghFake
	parent string
}

func (l *landing) run(dir string, env []string, name string, args ...string) (string, error) {
	out, err := l.ghFake.run(dir, env, name, args...)
	switch line := strings.Join(args, " "); {
	case err != nil:
		return out, err
	case strings.Contains(line, "state,headRefOid,mergeCommit"):
		return `{"state":"MERGED","headRefOid":"` + reviewed + `","mergeCommit":{"oid":"` + mergedAs + `"}}`, nil
	case strings.Contains(line, "/git/commits/"+mergedAs):
		return `{"tree":"t","parent":"` + l.parent + `"}`, nil
	}
	return out, nil
}

func (l *landing) merged() bool {
	return slices.ContainsFunc(l.calls, func(c string) bool { return strings.HasPrefix(c, "gh pr merge ") })
}

func TestAnApprovedHeadMergesWhileBehindAndNothingElseDoes(t *testing.T) {
	t.Parallel()
	other := strings.Repeat("f", 40)
	open := func(head, mergeable, state, decision, checks string) string {
		return `{"state":"OPEN","headRefOid":"` + head + `","baseRefName":"main","mergeable":"` + mergeable + `","mergeStateStatus":"` + state +
			`","reviewDecision":"` + decision + `","statusCheckRollup":[` + checks + `]}`
	}
	for name, c := range map[string]struct {
		view     string
		approved bool
		code     string
		reason   string
	}{
		"no approval":            {gated("CLEAN", ""), false, CodeBehind, "2 commits behind it; merge it in and gate again"},
		"approved":               {gated("CLEAN", ""), true, CodeMerged, "2 commits behind main at " + judgedBase + ", on the operator's approval (update 17)"},
		"GitHub wants it fresh":  {gated("BEHIND", ""), true, CodeBehind, "GitHub requires an up-to-date branch"},
		"conflict":               {open(reviewed, "CONFLICTING", "DIRTY", "", green), true, CodeConflict, "conflicts"},
		"red check":              {open(reviewed, "MERGEABLE", "UNSTABLE", "", red), true, CodeRed, "not green"},
		"pending check":          {open(reviewed, "MERGEABLE", "UNSTABLE", "", running), true, CodePendingChecks, "still running"},
		"review required":        {gated("BLOCKED", "REVIEW_REQUIRED"), true, CodeBlocked, "REVIEW_REQUIRED"},
		"blocked":                {gated("BLOCKED", ""), true, CodeBlocked, "BLOCKED"},
		"moved head":             {open(other, "MERGEABLE", "CLEAN", "", green), true, CodeHeadMoved, "gate and review it again"},
		"mergeability not known": {open(reviewed, "UNKNOWN", "UNKNOWN", "", green), true, CodePendingMergeable, "mergeable"},
	} {
		t.Run(name, func(t *testing.T) {
			l := &landing{ghFake: ghFake{view: c.view, behind: "2"}, parent: judgedBase}
			r := approvedRequest("squash")
			if !c.approved {
				r.Behind = nil
			}
			m, err := Merge(Deps{Run: l.run}, r)
			if err != nil || m.Code != c.code || !strings.Contains(m.Reason, c.reason) {
				t.Fatalf("merge %+v, %v; want %s with %q", m, err, c.code, c.reason)
			}
			if landed := c.code == CodeMerged; l.merged() != landed || (m.Behind != nil) != landed {
				t.Errorf("calls %v, record %+v", l.calls, m.Behind)
			}
			if c.code != CodeMerged {
				return
			}
			if want := (LandedBehind{Base: judgedBase, Commits: 2, Parent: judgedBase, Approval: 17}); *m.Behind != want {
				t.Errorf("record %+v, want %+v", m.Behind, want)
			}
			if i := slices.Index(l.mergeArgs, "--match-head-commit"); i < 0 || l.mergeArgs[i+1] != reviewed || slices.Contains(l.mergeArgs, "--admin") {
				t.Errorf("merge args %q are not pinned to the reviewed head", l.mergeArgs)
			}
		})
	}
}

func TestAnApprovedMergeOfACurrentHeadRecordsNothing(t *testing.T) {
	t.Parallel()
	l := &landing{ghFake: ghFake{view: gated("CLEAN", ""), behind: "0"}}
	if m, err := Merge(Deps{Run: l.run}, approvedRequest("squash")); err != nil || m.Code != CodeMerged || m.Behind != nil {
		t.Fatalf("merge %+v, %v", m, err)
	}
}

// refusing runs commands with run, a real runner, but for reads of a PR
// titled and described by about, one commit behind its base; gh pr merge is
// a script that prints said and fails.
func refusing(run session.RunFunc, about, said string) session.RunFunc {
	return func(dir string, env []string, name string, args ...string) (string, error) {
		switch args[0] + " " + args[1] {
		case "pr view":
			return `{"state":"OPEN","headRefOid":"` + reviewed + `","baseRefName":"main","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","title":"T","body":"` + about + `"}`, nil
		case "pr merge":
			return run("", env, "sh", append([]string{"-c", `echo "$0" >&2; exit 1`, said}, args...)...)
		}
		return `{"base":"` + judgedBase + `","behind":1}`, nil
	}
}

// A failed merge is read from what gh printed, whichever runner the host
// uses: one reports only an exit status, the other the whole command line
// with the PR's own text in it.
func TestAFailedMergeIsReadFromWhatGhSaid(t *testing.T) {
	t.Parallel()
	const fresh = "X Pull request is not mergeable: the head branch is not up to date with the base branch."
	for runner, run := range map[string]session.RunFunc{"bounded": session.RunCommandWithin(time.Minute), "plain": session.RunCommand} {
		for name, c := range map[string]struct{ about, said, code string }{
			"not up to date":           {"Ship it.", fresh, CodeBehind},
			"out of date":              {"Ship it.", "GraphQL: Head branch is out of date (mergePullRequest)", CodeBehind},
			"a branch rule":            {"The docs were out of date.", "X the base branch policy prohibits the merge.", CodeBlocked},
			"unrelated, body says so":  {"The docs were out of date.", "HTTP 502: Bad Gateway", ""},
			"unrelated, body on rules": {"Edits the protected branch docs.", "HTTP 502: Bad Gateway", ""},
		} {
			t.Run(runner+"/"+name, func(t *testing.T) {
				t.Parallel()
				m, err := Merge(Deps{Run: refusing(run, c.about, c.said)}, approvedRequest("squash"))
				said := m.Reason
				if c.code == "" && err != nil {
					said = err.Error()
				}
				if m.Code != c.code || (err != nil) != (c.code == "") || !strings.Contains(said, c.said) || m.Behind != nil {
					t.Fatalf("merge %+v, %v; want code %q saying %q", m, err, c.code, c.said)
				}
				if c.code != "" && strings.Contains(m.Reason, c.about) {
					t.Errorf("the reason quotes the PR's own text: %s", m.Reason)
				}
			})
		}
	}
}

func TestAnApprovedMergeSaysWhatItLandedOn(t *testing.T) {
	t.Parallel()
	moved := strings.Repeat("d", 40)
	for name, c := range map[string]struct {
		method, parent string
		fail           map[string]error
		want, reason   string
	}{
		"base moved in between": {"squash", moved, nil, moved, "main moved in between: the merge commit's first parent is " + moved},
		"merge commit":          {"merge", judgedBase, nil, judgedBase, "first parent is that base"},
		"rebase":                {"rebase", judgedBase, nil, "", "a rebase merge cannot show"},
		"unread":                {"squash", judgedBase, map[string]error{"/git/commits/": errors.New("rate limited")}, "", "is unknown: read the landed commit"},
		"no parent shown":       {"squash", "", nil, "", "GitHub shows no parent"},
	} {
		t.Run(name, func(t *testing.T) {
			l := &landing{ghFake: ghFake{view: gated("CLEAN", ""), behind: "2", fail: c.fail}, parent: c.parent}
			m, err := Merge(Deps{Run: l.run}, approvedRequest(c.method))
			if err != nil || m.Code != CodeMerged || m.Behind == nil || m.Behind.Base != judgedBase || m.Behind.Parent != c.want || !strings.Contains(m.Reason, c.reason) {
				t.Fatalf("merge %+v (%+v), %v; want parent %q and %q", m, m.Behind, err, c.want, c.reason)
			}
		})
	}
}

// The reply of a merge made while behind was lost: the next call finds the
// PR merged and rebuilds the record from GitHub, merging nothing.
func TestALostApprovedMergeIsRecordedFromGitHub(t *testing.T) {
	t.Parallel()
	found := view("MERGED", reviewed, "UNKNOWN", green)
	run := func(method, behind string, fail map[string]error) (Merged, error) {
		l := &landing{ghFake: ghFake{view: found, behind: behind, fail: fail}, parent: judgedBase}
		m, err := Merge(Deps{Run: l.run}, approvedRequest(method))
		if l.merged() {
			t.Errorf("merged again: %v", l.calls)
		}
		return m, err
	}
	m, err := run("squash", "2", nil)
	if want := (LandedBehind{Base: judgedBase, Commits: 2, Parent: judgedBase, Approval: 17}); err != nil || m.Code != CodeMerged || m.Behind == nil || *m.Behind != want {
		t.Errorf("recovered %+v (%+v), %v; want %+v", m, m.Behind, err, want)
	}
	if m, err := run("squash", "0", nil); err != nil || m.Code != CodeMerged || m.Behind != nil {
		t.Errorf("a head that was current: %+v, %v", m, err)
	}
	if m, err := run("rebase", "2", nil); err != nil || m.Behind == nil || m.Behind.Approval != 17 || m.Behind.Base != "" || !strings.Contains(m.Reason, "rebase") {
		t.Errorf("a rebase: %+v, %v", m, err)
	}
	for _, read := range []string{"/git/commits/", "/compare/", "state,headRefOid,mergeCommit"} {
		if m, err := run("squash", "2", map[string]error{read: errors.New("rate limited")}); err == nil {
			t.Errorf("an unread %s gave %+v, want an error to retry", read, m)
		}
	}
	if m, err := run("squash", "many", nil); err == nil {
		t.Errorf("a garbled count gave %+v", m)
	}
}

func TestAnUnreadableBaseNeverMerges(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"", "null", `{"base":null,"behind":2}`, `{"base":"` + judgedBase + `","behind":null}`, `{"base":"main","behind":0}`} {
		merged := false
		run := func(_ string, _ []string, _ string, args ...string) (string, error) {
			merged = merged || args[1] == "merge"
			if args[0] == "api" {
				return answer, nil
			}
			return gated("CLEAN", ""), nil
		}
		if m, err := Merge(Deps{Run: run}, approvedRequest("squash")); err == nil || isRefusal(err) || merged {
			t.Errorf("%q gave %+v, %v, merged %v; want a failed call", answer, m, err, merged)
		}
	}
}

func TestAnApprovalMustNameItsUpdateAndNeverServesAPlansRebase(t *testing.T) {
	t.Parallel()
	g := &ghFake{}
	unnamed := approvedRequest("squash")
	unnamed.Behind = &MergeBehind{}
	plan := approvedRequest("rebase")
	plan.Plan = &PlanMerge{Branch: "plan/demo", Tip: reviewed, Checks: []string{"gates"}}
	for _, r := range []MergeRequest{unnamed, plan} {
		if m, err := Merge(Deps{Run: g.run}, r); !isRefusal(err) {
			t.Errorf("%+v gave %+v, %v; want a refusal", r, m, err)
		}
	}
	if len(g.calls) != 0 {
		t.Errorf("a refused merge ran %v", g.calls)
	}
	h := newHome(t, "mac")
	args := []string{"merge", "--json", "--repo", "o/r", "--pr", "42", "--head", reviewed, "--method", "squash", "--behind-approval"}
	for _, bad := range []string{"", "0", "-1", "yes"} {
		if code, reply, _ := call(t, Deps{Run: g.run, Home: h.dir}, "", append(slices.Clone(args), bad)...); code == 0 || reply["refused"] != true {
			t.Errorf("--behind-approval %q: exit %d, %v", bad, code, reply)
		}
	}
}
