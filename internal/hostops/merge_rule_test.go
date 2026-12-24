package hostops

import (
	"fmt"
	"strings"
	"testing"
)

func safetyRule() *MergeRule {
	return &MergeRule{Version: 3, Checks: []string{"test"}, Leaf: []string{"docs"}, Paths: map[string][]string{
		"a/": {"api"}, "a/test/": {"docs"}, "b/": {"ui"}, "c/": {"ui", "api"}, "d/": {"docs", "api"},
	}}
}

func TestBehindFileAndAreaRule(t *testing.T) {
	t.Parallel()
	rule := safetyRule()
	many := make([]string, 300)
	for i := range many {
		many[i] = fmt.Sprintf("b/%d", i)
	}
	for _, c := range []struct {
		pr, in []string
		why    string
	}{
		{changed("a/x"), changed("b/y"), ""},
		{changed("a/x"), changed("a/x"), "shared file"},
		{changed("a/x"), moved("a/x", "b/z"), "shared file"},
		{changed("a/x"), changed("a/y"), "shared area"},
		{changed("a/x"), changed("c/y"), "api"},
		{changed("b/x"), changed("c/y"), "ui"},
		{changed("a/test/x"), changed("d/y"), ""},
		{changed("a/test/x", "b/x"), changed("d/y"), "docs"},
		{changed("a/test/x"), changed("a/test/x"), "shared file"},
		{changed("a/x"), changed("other"), "unlisted path"},
		{changed("a/x"), many, "300 or more"},
		{changed("a/x"), many[:299], ""},
		{changed("a/x"), nil, "no file"},
	} {
		for _, pair := range [][2][]string{{c.pr, c.in}, {c.in, c.pr}} {
			if got := rule.overlap(pair[0], pair[1]).why; (c.why == "" && got != "") || !strings.Contains(got, c.why) {
				t.Errorf("got %q want %q", got, c.why)
			}
		}
	}
}

func TestRelaxedMergeUsesOneBaseAndRequiresSuccess(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		checks, state, mergeable string
		behind                   int
		code, why                string
	}{
		"limit":      {green, "CLEAN", "MERGEABLE", 10, CodeMerged, "relaxed rule"},
		"unknown":    {green, "UNKNOWN", "MERGEABLE", 2, CodeBehind, "uncertain"},
		"too far":    {green, "CLEAN", "MERGEABLE", 11, CodeBehind, "10 commits"},
		"missing":    {strings.ReplaceAll(green, "test", "other"), "CLEAN", "MERGEABLE", 2, CodeBehind, "test"},
		"neutral":    {strings.Replace(green, "SUCCESS", "NEUTRAL", 1), "CLEAN", "MERGEABLE", 2, CodeBehind, "test"},
		"skipped":    {strings.Replace(green, "SUCCESS", "SKIPPED", 1), "CLEAN", "MERGEABLE", 2, CodeBehind, "test"},
		"required":   {green, "BEHIND", "MERGEABLE", 2, CodeBehind, "GitHub requires"},
		"red":        {red, "UNSTABLE", "MERGEABLE", 2, CodeRed, "test"},
		"pending":    {running, "UNSTABLE", "MERGEABLE", 2, CodePendingChecks, "test"},
		"conflict":   {green, "DIRTY", "CONFLICTING", 2, CodeConflict, "conflicts"},
		"unreadable": {green, "CLEAN", "MERGEABLE", 2, CodeBehind, "cannot read"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSides(t, c.state, changed("a/x"), changed("b/y"))
			s.view = strings.Replace(view("OPEN", reviewed, c.mergeable, c.checks), "{", `{"mergeStateStatus":"`+c.state+`",`, 1)
			s.behind, s.unread = c.behind, name == "unreadable"
			r := approvedRequest("squash")
			r.Behind = &MergeBehind{Rule: safetyRule()}
			got, err := Merge(s.deps(), r)
			if err != nil || got.Code != c.code || !strings.Contains(got.Reason, c.why) || s.merged() != (c.code == CodeMerged) {
				t.Fatalf("%+v, %v calls %v", got, err, s.calls)
			}
			if s.merged() && (s.compared != 1 || got.Behind.Rule != 3) {
				t.Fatalf("compares %d record %+v", s.compared, got.Behind)
			}
		})
	}
}

func TestFreshRuleDoesNotClaimAnExternalMerge(t *testing.T) {
	t.Parallel()
	l := &landing{ghFake: ghFake{view: view("MERGED", reviewed, "UNKNOWN", green), behind: "11"}, parent: judgedBase}
	r := approvedRequest("squash")
	r.Behind = &MergeBehind{Rule: safetyRule()}
	m, err := Merge(Deps{Run: l.run}, r)
	if err != nil || m.Code != CodeMerged || m.Behind != nil || strings.Contains(m.Reason, "rule") || len(l.calls) != 1 {
		t.Fatalf("already merged: %+v, %v; calls %v", m, err, l.calls)
	}
}
