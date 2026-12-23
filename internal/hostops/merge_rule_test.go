package hostops

import (
	"encoding/json"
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
	files := func(paths ...string) []changedFile {
		var out []changedFile
		for _, p := range paths {
			out = append(out, changedFile{Name: p, Status: "modified"})
		}
		return out
	}
	many := make([]changedFile, 300)
	for i := range many {
		many[i] = changedFile{Name: fmt.Sprintf("b/%d", i), Status: "added"}
	}
	for _, c := range []struct {
		pr, in []changedFile
		why    string
	}{
		{files("a/x"), files("b/y"), ""},
		{files("a/x"), files("a/x"), "shared file"},
		{files("a/x"), []changedFile{{Name: "b/z", Old: "a/x", Status: "renamed"}}, "shared file"},
		{files("a/x"), []changedFile{{Name: "b/z", Status: "renamed"}}, "incomplete"},
		{files("a/x"), files("a/y"), "shared area"},
		{files("a/x"), files("c/y"), "api"},
		{files("b/x"), files("c/y"), "ui"},
		{files("a/test/x"), files("d/y"), ""},
		{files("a/test/x", "b/x"), files("d/y"), "docs"},
		{files("a/test/x"), files("a/test/x"), "shared file"},
		{files("a/x"), files("other"), "unmapped path"},
		{files("a/x"), many, "truncated"},
		{files("a/x"), many[:299], ""},
		{files("a/x"), nil, "missing"},
	} {
		for _, pair := range [][2][]changedFile{{c.pr, c.in}, {c.in, c.pr}} {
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
		"truncated":  {green, "CLEAN", "MERGEABLE", 2, CodeBehind, "truncated"},
	} {
		t.Run(name, func(t *testing.T) {
			l := &landing{ghFake: ghFake{view: strings.Replace(view("OPEN", reviewed, c.mergeable, c.checks), "{", `{"mergeStateStatus":"`+c.state+`",`, 1)}, parent: judgedBase}
			compared := 0
			run := func(dir string, env []string, cmd string, args ...string) (string, error) {
				if args[0] != "api" || !strings.Contains(args[1], "/compare/") {
					return l.run(dir, env, cmd, args...)
				}
				compared++
				return compareReply(t, name, compared, c.behind, args)
			}
			r := approvedRequest("squash")
			r.Behind = &MergeBehind{Rule: safetyRule()}
			got, err := Merge(Deps{Run: run}, r)
			if err != nil || got.Code != c.code || !strings.Contains(got.Reason, c.why) || l.merged() != (c.code == CodeMerged) {
				t.Fatalf("%+v, %v calls %v", got, err, l.calls)
			}
			if l.merged() && (compared != 2 || got.Behind.Rule != 3) {
				t.Fatalf("compares %d record %+v", compared, got.Behind)
			}
		})
	}
}

func compareReply(t *testing.T, name string, compared, behind int, args []string) (string, error) {
	t.Helper()
	base, path, span := judgedBase, "a/x", "main..."+reviewed
	if compared == 2 {
		base, path, span = reviewed, "b/y", reviewed+"..."+judgedBase
		if name == "unreadable" {
			return "{", nil
		}
	}
	if args[1] != "repos/o/r/compare/"+span || args[3] != ruleQuery {
		t.Fatal(args)
	}
	files := []changedFile{{Name: path, Status: "added"}}
	if name == "truncated" {
		files = make([]changedFile, 300)
	}
	data, err := json.Marshal(comparison{Base: base, Behind: &behind, Files: files})
	return string(data), err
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
