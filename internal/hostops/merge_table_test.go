package hostops

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fullMap is safetyRule's map with every kind of area the operator can name.
func fullMap() *MergeRule {
	return &MergeRule{Version: 3, Checks: []string{"test"}, Leaf: []string{"tests"}, Shareable: []string{"docs"},
		Exclusive: []string{"db"}, Full: []string{"build"}, Paths: map[string][]string{
			"api/": {"api"}, "ui/": {"ui"}, "docs/": {"docs"}, "tests/": {"tests"}, "db/": {"db"}, "go.mod": {"build"}, "api/docs/": {"docs", "api"},
		}}
}

// sides is a GitHub on which pull 42 changes pr and is behind by commits that
// change incoming, both read from one base commit.
type sides struct {
	landing
	t            *testing.T
	pr, incoming []changedFile
	behind       int
	// unread fails the read of the incoming changes.
	unread bool
}

func (s *sides) run(dir string, env []string, name string, args ...string) (string, error) {
	line := strings.Join(args, " ")
	encode := func(base string, behind int, files []changedFile) (string, error) {
		data, err := json.Marshal(comparison{Base: base, Behind: &behind, Files: files})
		return string(data), err
	}
	switch {
	case strings.Contains(line, "compare/main..."+reviewed+" --jq "+ruleQuery):
		return encode(judgedBase, s.behind, s.pr)
	case strings.Contains(line, "compare/"+reviewed+"..."+judgedBase):
		if s.unread {
			return "", errors.New("rate limited")
		}
		return encode(reviewed, 1, s.incoming)
	case strings.Contains(line, "repo view o/r"):
		return "main\n", nil
	case strings.Contains(line, "compare/main..."+mergedAs+" --jq .ahead_by"):
		return "0\n", nil
	}
	return s.landing.run(dir, env, name, args...)
}

func changed(paths ...string) []changedFile {
	out := []changedFile{}
	for _, p := range paths {
		out = append(out, changedFile{Name: p, Status: "modified"})
	}
	return out
}

func newSides(t *testing.T, state string, pr, incoming []changedFile) *sides {
	v := planPRView(t, "OPEN", reviewed, green, func(p map[string]any) { p["mergeStateStatus"] = state })
	return &sides{landing: landing{ghFake: ghFake{view: v}, parent: judgedBase}, t: t, pr: pr, incoming: incoming, behind: 2}
}

// ruled is the merge of pull 42, a task's or a plan's final one, on rule.
func ruled(plan bool, rule *MergeRule) MergeRequest {
	r := approvedRequest("squash")
	r.Behind = &MergeBehind{Rule: rule}
	if plan {
		r.Plan = &PlanMerge{Branch: "plan/demo", Tip: reviewed, Checks: []string{"test"}}
	}
	return r
}

// The operator's table, a case per row, for a task's PR and a plan's final
// one alike.
func TestTheRuleTable(t *testing.T) {
	t.Parallel()
	moved := func(from, to string) []changedFile { return []changedFile{{Name: to, Old: from, Status: "renamed"}} }
	many := make([]changedFile, 300)
	for i := range many {
		many[i] = changedFile{Name: fmt.Sprintf("ui/%d", i), Status: "added"}
	}
	for name, c := range map[string]struct {
		pr, incoming []changedFile
		edit         func(*sides)
		scope, why   string
	}{
		"different areas":                    {pr: changed("api/a"), incoming: changed("ui/b")},
		"one side only leaves":               {pr: changed("tests/a"), incoming: changed("tests/b", "api/x")},
		"a shareable file on both sides":     {pr: changed("api/a", "docs/x.md"), incoming: changed("ui/b", "docs/x.md")},
		"a shareable area on both sides":     {pr: changed("api/a", "docs/x.md"), incoming: changed("ui/b", "docs/y.md")},
		"an exclusive area on one side":      {pr: changed("db/1.sql"), incoming: changed("api/a")},
		"a shared area":                      {pr: changed("api/a"), incoming: changed("api/b"), scope: RefreshFocused, why: `shared area "api"`},
		"a shared file":                      {pr: changed("api/a"), incoming: changed("api/a"), scope: RefreshFocused, why: `shared file "api/a"`},
		"a shared leaf file":                 {pr: changed("tests/a"), incoming: changed("tests/a"), scope: RefreshFocused, why: `shared file "tests/a"`},
		"a file only partly shareable":       {pr: changed("api/docs/a"), incoming: changed("api/docs/a"), scope: RefreshFocused, why: "shared file"},
		"a file renamed away":                {pr: changed("api/a"), incoming: moved("api/a", "ui/a"), scope: RefreshFocused, why: `shared file "api/a"`},
		"an exclusive area on both sides":    {pr: changed("db/1.sql"), incoming: changed("db/2.sql"), scope: RefreshFull, why: `both sides touch exclusive area "db"`},
		"exclusive outranks a shared file":   {pr: changed("api/a", "db/1.sql"), incoming: changed("api/a", "db/2.sql"), scope: RefreshFull, why: "exclusive"},
		"an always-full area incoming":       {pr: changed("tests/a"), incoming: changed("go.mod"), scope: RefreshFull, why: `always-full area "build"`},
		"an always-full area in the PR":      {pr: changed("go.mod"), incoming: changed("ui/a"), scope: RefreshFull, why: `always-full area "build"`},
		"renamed out of an exclusive area":   {pr: moved("db/1.sql", "ui/a"), incoming: changed("db/2.sql"), scope: RefreshFull, why: "exclusive"},
		"an unmapped path":                   {pr: changed("api/a"), incoming: changed("other"), scope: RefreshFull, why: `incoming unmapped path "other"`},
		"a truncated list":                   {pr: many, incoming: changed("api/a"), scope: RefreshFull, why: "PR file list missing or truncated"},
		"a rename without its old name":      {pr: changed("api/a"), incoming: moved("", "ui/a"), scope: RefreshFull, why: "incomplete"},
		"an unreadable comparison":           {pr: changed("api/a"), incoming: changed("ui/b"), edit: func(s *sides) { s.unread = true }, scope: RefreshFull, why: "cannot read"},
		"ten commits behind":                 {pr: changed("api/a"), incoming: changed("ui/b"), edit: func(s *sides) { s.behind = 10 }},
		"more than ten commits behind":       {pr: changed("api/a"), incoming: changed("ui/b"), edit: func(s *sides) { s.behind = 11 }, scope: RefreshFull, why: "limit is 10"},
		"low risk, but GitHub wants current": {pr: changed("api/a"), incoming: changed("ui/b"), edit: wantsFresh, scope: RefreshFocused, why: "GitHub requires"},
		"full, and GitHub wants current":     {pr: changed("go.mod"), incoming: changed("ui/b"), edit: wantsFresh, scope: RefreshFull, why: "always-full"},
	} {
		for _, plan := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/plan %v", name, plan), func(t *testing.T) {
				t.Parallel()
				s := newSides(t, "CLEAN", c.pr, c.incoming)
				if c.edit != nil {
					c.edit(s)
				}
				m, err := Merge(Deps{Run: s.run}, ruled(plan, fullMap()))
				if err != nil {
					t.Fatal(err)
				}
				s.wantAnswer(m, c.scope, c.why)
			})
		}
	}
}

// wantAnswer fails unless m is a merge made while behind, for an empty
// scope, or a refusal that names scope and why and merged nothing.
func (s *sides) wantAnswer(m Merged, scope, why string) {
	s.t.Helper()
	if scope == "" {
		want := LandedBehind{Base: judgedBase, Commits: s.behind, Parent: judgedBase, Rule: 3}
		if m.Code != CodeMerged || !s.merged() || m.Behind == nil || *m.Behind != want || m.Refresh != nil {
			s.t.Fatalf("merge %+v (%+v), want it merged as %+v", m, m.Behind, want)
		}
		return
	}
	if m.Code != CodeBehind || s.merged() || m.Refresh == nil || *m.Refresh != (Refresh{Scope: scope, Base: judgedBase}) || !strings.Contains(m.Reason, why) {
		s.t.Fatalf("merge %+v (%+v), want a %s refresh for %q", m, m.Refresh, scope, why)
	}
}

func wantsFresh(s *sides) {
	s.view = strings.Replace(s.view, `"mergeStateStatus":"CLEAN"`, `"mergeStateStatus":"BEHIND"`, 1)
}

// A map without the new fields decides as it did: the same merges and
// refusals, and no word on what a refresh must test.
func TestAnOldMapSaysNothingNew(t *testing.T) {
	t.Parallel()
	old := fullMap()
	old.Shareable, old.Exclusive, old.Full = nil, nil, nil
	for name, c := range map[string]struct {
		pr, incoming []changedFile
		why          string
	}{
		"different areas":        {changed("api/a"), changed("ui/b"), ""},
		"build beside another":   {changed("go.mod"), changed("ui/b"), ""},
		"a file in both docs":    {changed("docs/x.md"), changed("docs/x.md"), "shared file"},
		"docs on both sides":     {changed("docs/x.md"), changed("docs/y.md"), "shared area"},
		"migrations both sides":  {changed("db/1.sql"), changed("db/2.sql"), "shared area"},
		"an unmapped path":       {changed("other"), changed("ui/b"), "unmapped"},
		"leaves beside anything": {changed("tests/a"), changed("tests/b"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSides(t, "CLEAN", c.pr, c.incoming)
			m, err := Merge(Deps{Run: s.run}, ruled(false, old))
			if err != nil || s.merged() != (c.why == "") || !strings.Contains(m.Reason, c.why) || m.Refresh != nil {
				t.Fatalf("merge %+v (%+v), %v; want %q", m, m.Refresh, err, c.why)
			}
		})
	}
}

// GitHub may refuse at the merge itself: the low-risk head then refreshes
// with its affected tests.
func TestAMergeGitHubRefusesAsOutOfDateNamesItsRefresh(t *testing.T) {
	t.Parallel()
	for _, plan := range []bool{false, true} {
		s := newSides(t, "CLEAN", changed("api/a"), changed("ui/b"))
		run := func(dir string, env []string, name string, args ...string) (string, error) {
			if args[0] == "pr" && args[1] == "merge" {
				return "the head branch is not up to date with the base branch", errors.New("exit status 1")
			}
			return s.run(dir, env, name, args...)
		}
		m, err := Merge(Deps{Run: run}, ruled(plan, fullMap()))
		if err != nil || m.Code != CodeBehind || m.Refresh == nil || m.Refresh.Scope != RefreshFocused {
			t.Errorf("plan %v: merge %+v (%+v), %v", plan, m, m.Refresh, err)
		}
	}
}

// planBehindRequest is a plan's final merge on the operator's approval. A
// focused one is bound to the base and tree it tested.
func planBehindRequest(focused bool) MergeRequest {
	r := ruled(true, nil)
	r.Behind = &MergeBehind{Approval: 17}
	if focused {
		r.Plan.Base, r.Plan.Tree = offTip, reviewed
	}
	return r
}

// behindMain has GitHub count the head's commits behind anything as n.
func behindMain(t *testing.T, state, n, parent string) *sides {
	s := newSides(t, "CLEAN", nil, nil)
	s.view, s.ghFake.behind, s.parent = planPRView(t, state, reviewed, green, nil), n, parent
	return s
}

func TestAPlansFinalPRMergesBehindOnlyWithPermission(t *testing.T) {
	t.Parallel()
	for _, focused := range []bool{false, true} {
		s := behindMain(t, "OPEN", "2", judgedBase)
		m, err := Merge(Deps{Run: s.run}, planBehindRequest(focused))
		want := LandedBehind{Base: judgedBase, Commits: 2, Parent: judgedBase, Approval: 17}
		if err != nil || m.Code != CodeMerged || m.Head != reviewed || m.Commit != mergedAs || m.Behind == nil || *m.Behind != want {
			t.Errorf("focused %v: approved %+v (%+v), %v", focused, m, m.Behind, err)
		}
		strict := planBehindRequest(focused)
		strict.Behind = nil
		s = behindMain(t, "OPEN", "2", judgedBase)
		if m, err := Merge(Deps{Run: s.run}, strict); err != nil || m.Code != CodeBehind || s.merged() {
			t.Errorf("focused %v: without a permission %+v, %v", focused, m, err)
		}
	}
}

// The base can move between the check and the merge: the record names both
// commits, and a head that was current then is recorded as behind.
func TestAPlansBaseThatMovesDuringTheMergeIsRecorded(t *testing.T) {
	t.Parallel()
	later := strings.Repeat("d", 40)
	s := behindMain(t, "OPEN", "2", later)
	m, err := Merge(Deps{Run: s.run}, planBehindRequest(true))
	if err != nil || m.Behind == nil || m.Behind.Base != judgedBase || m.Behind.Parent != later || !strings.Contains(m.Reason, "moved in between") {
		t.Fatalf("merge %+v (%+v), %v", m, m.Behind, err)
	}
	s = behindMain(t, "OPEN", "0", later)
	r := planBehindRequest(true)
	r.Plan.Base = judgedBase
	m, err = Merge(Deps{Run: s.run}, r)
	if want := (LandedBehind{Base: judgedBase, Parent: later, Approval: 17}); err != nil || m.Behind == nil || *m.Behind != want {
		t.Fatalf("a head current when checked: %+v (%+v), %v", m, m.Behind, err)
	}
	// Landing on the base it was current with is no merge while behind.
	s = behindMain(t, "OPEN", "0", judgedBase)
	r = planBehindRequest(false)
	if m, err := Merge(Deps{Run: s.run}, r); err != nil || m.Code != CodeMerged || m.Behind != nil {
		t.Fatalf("a current head: %+v (%+v), %v", m, m.Behind, err)
	}
	r = planBehindRequest(true)
	r.Plan.Base = offTip
	s = behindMain(t, "OPEN", "0", judgedBase)
	if m, err := Merge(Deps{Run: s.run}, r); err != nil || m.Code != CodeBehind || s.merged() || !strings.Contains(m.Reason, "focused gate tested base") {
		t.Fatalf("a current head off its tested base: %+v, %v", m, err)
	}
}

// A lost reply is read back with the saved permission, merging nothing. A
// merge that only a fresh rule could explain is not engine's: a focused
// delivery elsewhere than on its tested base stays outside.
func TestAPlansLostMergeReplyIsReadBack(t *testing.T) {
	t.Parallel()
	read := func(state, behind string, b *MergeBehind) (Merged, *sides, error) {
		s := behindMain(t, state, behind, judgedBase)
		r := planBehindRequest(true)
		r.Behind = b
		m, err := Merge(Deps{Run: s.run}, r)
		if s.merged() {
			t.Errorf("merged again: %v", s.calls)
		}
		return m, s, err
	}
	saved := &MergeBehind{Readback: &LandedBehind{Rule: 3}}
	m, _, err := read("MERGED", "2", saved)
	if want := (LandedBehind{Base: judgedBase, Commits: 2, Parent: judgedBase, Rule: 3}); err != nil || m.Code != CodeMerged || m.Commit != mergedAs || m.Behind == nil || *m.Behind != want {
		t.Errorf("read back %+v (%+v), %v", m, m.Behind, err)
	}
	if m, _, err := read("OPEN", "2", saved); err != nil || m.Code != CodeStillOpen {
		t.Errorf("still open: %+v, %v", m, err)
	}
	if m, _, err := read("MERGED", "2", &MergeBehind{Rule: fullMap()}); err != nil || m.Code != CodeMergedOutside {
		t.Errorf("a fresh rule claimed a merge it found: %+v, %v", m, err)
	}
	if m, _, err := read("MERGED", "many", saved); err == nil {
		t.Errorf("a garbled count gave %+v", m)
	}
	s := behindMain(t, "MERGED", "2", "")
	r := planBehindRequest(true)
	if m, err := Merge(Deps{Run: s.run}, r); err == nil || !strings.Contains(err.Error(), "no parent") {
		t.Errorf("no parent shown: %+v, %v", m, err)
	}
	s.fail = map[string]error{"/git/commits/": errors.New("rate limited")}
	if m, err := Merge(Deps{Run: s.run}, r); err == nil {
		t.Errorf("an unread commit gave %+v", m)
	}
}

// Permission sets aside no check of the plan's contract.
func TestAPermittedPlanStillNeedsItsNamedChecks(t *testing.T) {
	t.Parallel()
	for code, checks := range map[string]string{CodeRed: red, CodeMissingCheck: `{"__typename":"CheckRun","name":"other","status":"COMPLETED","conclusion":"SUCCESS"}`} {
		for _, b := range []*MergeBehind{{Approval: 17}, {Rule: fullMap()}} {
			s := newSides(t, "CLEAN", changed("api/a"), changed("ui/b"))
			s.view = planPRView(t, "OPEN", reviewed, checks, nil)
			r := ruled(true, nil)
			r.Behind = b
			if m, err := Merge(Deps{Run: s.run}, r); err != nil || m.Code != code || s.merged() {
				t.Errorf("%s: %+v, %v", code, m, err)
			}
		}
	}
}

func TestThePermitFlagRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	args := []string{"merge", "--json", "--repo", "o/r", "--pr", "42", "--head", reviewed, "--method", "squash",
		"--plan-branch", "plan/demo", "--plan-tip", reviewed, "--check", "test", "--behind-permit"}
	s := newSides(t, "CLEAN", changed("api/a"), changed("ui/b"))
	data, err := json.Marshal(MergeBehind{Rule: fullMap()})
	if err != nil {
		t.Fatal(err)
	}
	if code, reply, _ := call(t, Deps{Run: s.run, Home: h.dir}, "", append(slices.Clone(args), string(data))...); code != 0 || reply["outcome"] != MergeDone || reply["behind"] == nil {
		t.Errorf("exit %d, %v", code, reply)
	}
	for _, bad := range []string{"17", "{", `{"rule":{"later":true}}`} {
		if code, reply, _ := call(t, Deps{Run: s.run, Home: h.dir}, "", append(slices.Clone(args), bad)...); code == 0 || reply["refused"] != true {
			t.Errorf("%s: exit %d, %v", bad, code, reply)
		}
	}
}

func TestUnreadableBaseComparisonRequiresFullRefresh(t *testing.T) {
	t.Parallel()
	for _, plan := range []bool{false, true} {
		for _, answer := range []string{"", "{", `{"behind":2}`, `{"base":"` + judgedBase + `"}`} {
			t.Run(fmt.Sprintf("plan %v answer %q", plan, answer), func(t *testing.T) {
				t.Parallel()
				s := newSides(t, "BEHIND", nil, nil)
				d := Deps{Run: func(dir string, env []string, name string, args ...string) (string, error) {
					if strings.Contains(strings.Join(args, " "), "compare/main..."+reviewed) {
						if answer == "" {
							return "", errors.New("rate limited")
						}
						return answer, nil
					}
					return s.run(dir, env, name, args...)
				}}
				m, err := Merge(d, ruled(plan, fullMap()))
				if err != nil || s.merged() || m.Code != CodeBehind || m.Refresh == nil || *m.Refresh != (Refresh{Scope: RefreshFull}) || !strings.Contains(m.Reason, "cannot read the comparison") {
					t.Fatalf("got %+v refresh %+v error %v", m, m.Refresh, err)
				}
				old := fullMap()
				old.Full, old.Shareable, old.Exclusive = nil, nil, nil
				if _, err := Merge(d, ruled(plan, old)); err == nil || s.merged() {
					t.Fatal("legacy comparison failure lost")
				}
			})
		}
	}
}
