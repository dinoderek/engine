package hostops

import (
	"cmp"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const offTip = "fedcba9876543210fedcba9876543210fedcba98"

// planPRView is a final PR from o/r's plan/demo into main at head, with the
// given state and checks; edit changes its fields before it is encoded.
func planPRView(t *testing.T, state, head, checks string, edit func(map[string]any)) string {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal([]byte(view(state, head, "MERGEABLE", checks)), &p); err != nil {
		t.Fatal(err)
	}
	p["headRefName"], p["isCrossRepository"] = "plan/demo", false
	p["headRepository"] = map[string]any{"name": "r"}
	p["headRepositoryOwner"] = map[string]any{"login": "o"}
	if edit != nil {
		edit(p)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// mergeCommit is the commit a final PR's merge made on main.
const mergeCommit = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

// planGH is ghFake with the repo's default branch and a comparison of the
// plan's tip with the PR's head of its own. A merged PR reads back as
// landedState (MERGED unless set) at landedHead (the reviewed head unless
// set) with the merge commit, which main is ahead of by unlanded commits
// (none unless set).
type planGH struct {
	ghFake
	tipBehind                         string
	landedState, landedHead, unlanded string
}

func (g *planGH) run(dir string, env []string, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	for key := range g.fail {
		if strings.Contains(line, key) {
			return g.ghFake.run(dir, env, name, args...)
		}
	}
	switch {
	case strings.Contains(line, "--json state,headRefOid,mergeCommit"):
		g.calls = append(g.calls, line)
		return `{"state":"` + cmp.Or(g.landedState, "MERGED") + `","headRefOid":"` + cmp.Or(g.landedHead, reviewed) +
			`","mergeCommit":{"oid":"` + mergeCommit + `"}}`, nil
	case strings.Contains(line, "compare/main..."+mergeCommit+" --jq .ahead_by"):
		g.calls = append(g.calls, line)
		return cmp.Or(g.unlanded, "0") + "\n", nil
	case strings.Contains(line, "repo view o/r --json defaultBranchRef"):
		g.calls = append(g.calls, line)
		return "main\n", nil
	case strings.Contains(line, "compare/"+reviewed+"..."):
		g.calls = append(g.calls, line)
		return g.tipBehind + "\n", nil
	}
	return g.ghFake.run(dir, env, name, args...)
}

func planRequest() MergeRequest {
	return MergeRequest{Repo: "o/r", PR: 42, Head: reviewed, Method: "squash",
		Plan: &PlanMerge{Branch: "plan/demo", Tip: reviewed, Checks: []string{"test", "ci/legacy"}}}
}

func TestPlanMergeBindsTheFinalPR(t *testing.T) {
	t.Parallel()
	onlyTest := `{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS"}`
	lint := `{"__typename":"CheckRun","name":"lint","status":"IN_PROGRESS","conclusion":""}`
	legacy := `{"__typename":"StatusContext","context":"ci/legacy","state":"SUCCESS"}`
	skipped := `{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SKIPPED"},` + legacy
	neutral := `{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"NEUTRAL"},` + legacy
	redLegacy := onlyTest + `,{"__typename":"StatusContext","context":"ci/legacy","state":"FAILURE"}`
	set := func(k string, v any) func(map[string]any) { return func(p map[string]any) { p[k] = v } }
	for name, c := range map[string]struct {
		state, head, checks string
		edit                func(map[string]any)
		tipBehind, behind   string
		outcome, code, why  string
	}{
		"happy pinned merge":      {"OPEN", reviewed, green, nil, "", "0", MergeDone, CodeMerged, "merged at " + reviewed + " as " + mergeCommit + ", which main holds"},
		"already merged at tip":   {"MERGED", reviewed, green, nil, "", "", MergeDone, CodeMerged, "as " + mergeCommit},
		"wrong head repository":   {"OPEN", reviewed, green, set("headRepositoryOwner", map[string]any{"login": "fork"}), "", "0", MergeRefused, CodeWrongSource, "fork/r:plan/demo"},
		"cross-repository head":   {"OPEN", reviewed, green, set("isCrossRepository", true), "", "0", MergeRefused, CodeWrongSource, "not the plan's branch"},
		"wrong ref":               {"OPEN", reviewed, green, set("headRefName", "plan/other"), "", "0", MergeRefused, CodeWrongSource, "o/r:plan/other"},
		"wrong base":              {"OPEN", reviewed, green, set("baseRefName", "release"), "", "0", MergeRefused, CodeWrongBase, "targets release"},
		"head not the tip":        {"OPEN", offTip, green, nil, "0", "0", MergeRefused, CodeHeadMoved, "not the plan's tested tip"},
		"omitted commits":         {"OPEN", offTip, green, nil, "2", "0", MergeRefused, CodeOmitted, "omits integrated commits"},
		"behind base":             {"OPEN", reviewed, green, nil, "", "3", MergeRefused, CodeBehind, "main moved"},
		"missing named check":     {"OPEN", reviewed, onlyTest, nil, "", "0", MergeRefused, CodeMissingCheck, "ci/legacy has not run"},
		"no checks is not green":  {"OPEN", reviewed, "", nil, "", "0", MergePending, CodePendingChecks, "no check has reported"},
		"missing while running":   {"OPEN", reviewed, lint, nil, "", "0", MergePending, CodePendingChecks, "has not reported while lint runs"},
		"red named check":         {"OPEN", reviewed, redLegacy, nil, "", "0", MergeRefused, CodeRed, "required check ci/legacy did not succeed"},
		"skipped named check":     {"OPEN", reviewed, skipped, nil, "", "0", MergeRefused, CodeRed, "required check test did not succeed"},
		"neutral named check":     {"OPEN", reviewed, neutral, nil, "", "0", MergeRefused, CodeRed, "required check test did not succeed"},
		"named check running":     {"OPEN", reviewed, onlyTest + "," + waiting, nil, "", "0", MergePending, CodePendingChecks, "ci/legacy is still running"},
		"merged elsewhere":        {"MERGED", offTip, green, nil, "", "", MergeRefused, CodeMergedOutside, "the plan is not delivered"},
		"merged from wrong place": {"MERGED", reviewed, green, set("headRefName", "plan/other"), "", "", MergeRefused, CodeWrongSource, "plan/other"},
		"closed":                  {"CLOSED", reviewed, green, nil, "", "", MergeRefused, CodeClosed, "closed"},
	} {
		t.Run(name, func(t *testing.T) {
			g := &planGH{ghFake: ghFake{view: planPRView(t, c.state, c.head, c.checks, c.edit), behind: c.behind}, tipBehind: c.tipBehind}
			m, err := Merge(Deps{Run: g.run, Home: "/home"}, planRequest())
			if err != nil || m.Outcome != c.outcome || m.Code != c.code || !strings.Contains(m.Reason, c.why) {
				t.Fatalf("merge %+v, %v; want %s (%s) with %q", m, err, c.outcome, c.code, c.why)
			}
			merged := strings.Contains(strings.Join(g.calls, "\n"), "pr merge")
			if merged != (name == "happy pinned merge") {
				t.Errorf("merge ran %v: %v", merged, g.calls)
			}
			if landed := m.Code == CodeMerged; landed != (m.Commit == mergeCommit && m.Head == reviewed) {
				t.Errorf("merged %v, but replied head %q and commit %q", landed, m.Head, m.Commit)
			}
			if !strings.Contains(g.calls[0], "headRefName,isCrossRepository,headRepository,headRepositoryOwner") {
				t.Errorf("view did not read the PR's source: %s", g.calls[0])
			}
		})
	}
}

// A final PR is merged only once it reads back merged at its tip with a
// merge commit main holds; anything else is an unknown outcome, so a lost
// merge result is read back on the next call, never recorded unverified.
func TestPlanMergeReadsTheLandedResultBack(t *testing.T) {
	t.Parallel()
	lost := errors.New("connection reset by peer")
	for name, c := range map[string]struct {
		state string
		g     planGH
		why   string
	}{
		"merge reply lost":       {"OPEN", planGH{ghFake: ghFake{fail: map[string]error{"pr merge": lost}}}, "connection reset"},
		"read back fails":        {"OPEN", planGH{ghFake: ghFake{fail: map[string]error{"mergeCommit": lost}}}, "read back merged PR"},
		"not merged yet":         {"OPEN", planGH{landedState: "OPEN"}, "not merged at"},
		"merged at another head": {"MERGED", planGH{landedHead: offTip}, "not merged at " + reviewed},
		"commit not on main":     {"MERGED", planGH{unlanded: "1"}, "is not on main yet"},
		"main unreadable":        {"MERGED", planGH{ghFake: ghFake{fail: map[string]error{"compare/main..." + mergeCommit: lost}}}, "holds the merge commit"},
	} {
		t.Run(name, func(t *testing.T) {
			g := c.g
			g.view, g.behind = planPRView(t, c.state, reviewed, green, nil), "0"
			m, err := Merge(Deps{Run: g.run, Home: "/home"}, planRequest())
			if err == nil || isRefusal(err) || !strings.Contains(err.Error(), c.why) || m.Commit != "" {
				t.Fatalf("merge %+v, %v; want an unknown outcome naming %q", m, err, c.why)
			}
		})
	}
}

func TestPlanMergeRefusesAnUnboundRequest(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*PlanMerge){
		"head not the tip": func(p *PlanMerge) { p.Tip = offTip },
		"short tip":        func(p *PlanMerge) { p.Tip = "abc" },
		"bad branch":       func(p *PlanMerge) { p.Branch = "plan..demo" },
		"no checks":        func(p *PlanMerge) { p.Checks = nil },
		"empty check":      func(p *PlanMerge) { p.Checks = []string{"test", ""} },
	} {
		g := &planGH{}
		r := planRequest()
		edit(r.Plan)
		if _, err := Merge(Deps{Run: g.run}, r); !isRefusal(err) || len(g.calls) != 0 {
			t.Errorf("%s: %v after %v, want a refusal that reads nothing", name, err, g.calls)
		}
	}
}

func TestPlanMergeFailuresAreErrors(t *testing.T) {
	t.Parallel()
	auth := errors.New("gh: authentication required")
	for name, g := range map[string]*planGH{
		"default branch": {ghFake: ghFake{view: planPRView(t, "OPEN", reviewed, green, nil), fail: map[string]error{"repo view": auth}}},
		"tip compare":    {ghFake: ghFake{view: planPRView(t, "OPEN", offTip, green, nil), fail: map[string]error{"compare/" + reviewed: auth}}},
		"garbled source": {ghFake: ghFake{view: `{"state":"OPEN","headRepository":"x"}`}},
	} {
		if m, err := Merge(Deps{Run: g.run}, planRequest()); err == nil || isRefusal(err) {
			t.Errorf("%s: merge %+v, %v; want a failure that is not a refusal", name, m, err)
		}
	}
}

func TestMergeOpParsesAPlanBinding(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	g := &planGH{ghFake: ghFake{view: planPRView(t, "OPEN", reviewed, green, nil), behind: "0"}}
	base := []string{"merge", "--json", "--repo", "o/r", "--pr", "42", "--head", reviewed, "--method", "squash"}
	code, reply, _ := call(t, Deps{Run: g.run, Home: h.dir}, "", append(base, "--plan-branch", "plan/demo", "--plan-tip", reviewed, "--check", "test", "--check", "ci/legacy")...)
	if code != 0 || reply["outcome"] != MergeDone || !strings.Contains(strings.Join(g.calls, "\n"), "repo view o/r") {
		t.Errorf("exit %d, reply %v, calls %v", code, reply, g.calls)
	}
	g = &planGH{ghFake: ghFake{view: planPRView(t, "OPEN", reviewed, green, nil), behind: "0"}}
	code, reply, _ = call(t, Deps{Run: g.run, Home: h.dir}, "", append(base, "--plan-branch", "plan/demo", "--plan-tip", reviewed)...)
	if code != 1 || reply["refused"] != true || !strings.Contains(reply["error"].(string), "names of the checks") {
		t.Errorf("a binding without checks: exit %d, reply %v", code, reply)
	}
	for _, flags := range [][]string{{"--plan-branch", "", "--plan-tip", ""}, {"--check", "test"}} {
		g = &planGH{ghFake: ghFake{view: planPRView(t, "OPEN", reviewed, green, nil), behind: "0"}}
		code, reply, _ = call(t, Deps{Run: g.run, Home: h.dir}, "", append(base, flags...)...)
		if code != 1 || reply["refused"] != true || strings.Contains(strings.Join(g.calls, "\n"), "pr merge") {
			t.Errorf("an incomplete binding %q merged as a task's PR: exit %d, reply %v", flags, code, reply)
		}
	}
}

func TestFocusedDeliveryVerifiesTheLandedParentAndTree(t *testing.T) {
	t.Parallel()
	for name, proof := range map[string]struct {
		tree, parent, code string
	}{
		"matches":                         {reviewed, offTip, CodeMerged},
		"wrong parent with the same tree": {reviewed, mergeCommit, CodeMergedOutside},
		"wrong tree on the same parent":   {mergeCommit, offTip, CodeMergedOutside},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := planGH{ghFake: ghFake{view: planPRView(t, "MERGED", reviewed, green, nil)}}
			request := planRequest()
			request.Plan.Base, request.Plan.Tree = offTip, reviewed
			run := func(dir string, env []string, cmd string, args ...string) (string, error) {
				if strings.Contains(strings.Join(args, " "), "/git/commits/"+mergeCommit) {
					return `{"tree":"` + proof.tree + `","parent":"` + proof.parent + `"}`, nil
				}
				return g.run(dir, env, cmd, args...)
			}
			got, err := Merge(Deps{Home: t.TempDir(), Run: run}, request)
			if err != nil || got.Code != proof.code {
				t.Fatalf("landed response %+v, %v; want %s", got, err, proof.code)
			}
			request.Method = "rebase"
			if _, err := Merge(Deps{Home: t.TempDir(), Run: run}, request); !isRefusal(err) {
				t.Fatalf("focused rebase was not refused: %v", err)
			}
		})
	}
}
