package gatewrite

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// A repo whose engine.toml names JUnit XML and lcov reports gets their
// package, test and coverage rows, with lcov source paths under the repo
// root made relative to it, and a lane whose report is malformed stays at
// level lane with the reason.
func TestBuildReadsJUnitXMLAndLCOV(t *testing.T) {
	t.Parallel()
	root := worktree(t, map[string]string{
		".test-ai-results/summary.md": summaryText,
		"reports/junit.xml":           testdata(t, "junit-vitest.xml"),
		"reports/lint.info":           testdata(t, "lcov-malformed.info"),
		ConfigFile: report(`format = "junit-xml"`, `path = "reports/junit.xml"`) +
			report(`kind = "coverage"`, `format = "lcov"`, `path = "reports/lcov.info"`) +
			report(`lane = "lint"`, `kind = "coverage"`, `format = "lcov"`, `path = "reports/lint.info"`),
	})
	abs := filepath.Join(root, "src", "api.ts")
	lcov := "TN:\nSF:" + abs + "\nDA:1,1\nDA:2,0\nLF:2\nLH:1\nBRF:2\nBRH:2\nend_of_record\n"
	if err := os.WriteFile(filepath.Join(root, "reports", "lcov.info"), []byte(lcov), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Build(root, facts())
	if err != nil {
		t.Fatal(err)
	}
	wantLanes := []gate.Lane{{Name: "format", Seconds: 0.4, Result: gate.Pass, Level: gate.LevelLane},
		{Name: "unit", Seconds: 61.5, Result: gate.Fail, Level: gate.LevelCoverage},
		{Name: "lint", Seconds: 3.1, Result: gate.Pass, Level: gate.LevelLane}}
	if !reflect.DeepEqual(got.Record.Lanes, wantLanes) {
		t.Errorf("lanes\n%+v\nwant\n%+v", got.Record.Lanes, wantLanes)
	}
	wantUnread := []gate.Unread{{Lane: "lint", Path: "reports/lint.info", Reason: "line 4: DA is not <line>,<count>"}}
	if !reflect.DeepEqual(got.Record.Run.Unread, wantUnread) {
		t.Errorf("unread %+v", got.Record.Run.Unread)
	}
	if len(got.Record.Packages) != 1 || got.Record.Packages[0].Name != "src/api.test.ts" || len(got.Record.Tests) != 3 {
		t.Errorf("packages %+v\ntests %+v", got.Record.Packages, got.Record.Tests)
	}
	l, b := gate.UnitLines, gate.UnitBranches
	wantCov := []gate.Coverage{
		cov(l, gate.ScopeTotal, "", 1, 2), cov(l, gate.ScopePackage, "src", 1, 2), cov(l, gate.ScopeFile, "src/api.ts", 1, 2),
		cov(b, gate.ScopeTotal, "", 2, 2), cov(b, gate.ScopePackage, "src", 2, 2), cov(b, gate.ScopeFile, "src/api.ts", 2, 2),
	}
	if !reflect.DeepEqual(got.Record.Coverage, wantCov) {
		t.Errorf("coverage\n%+v\nwant\n%+v", got.Record.Coverage, wantCov)
	}
	if _, err := gate.Encode(got.Record); err != nil {
		t.Errorf("encode: %v", err)
	}
}

// engine gate check describes an lcov report by its lines, counting each
// file once though it has branch rows too.
func TestInspectDescribesLCOVByLines(t *testing.T) {
	t.Parallel()
	root := worktree(t, map[string]string{
		".test-ai-results/summary.md": summaryText,
		"lcov.info":                   testdata(t, "lcov-branches.info"),
		ConfigFile:                    report(`kind = "coverage"`, `format = "lcov"`, `path = "lcov.info"`),
	})
	got := Inspect(root)
	want := []string{"lcov.info (lane unit, coverage, lcov): 80.0% of 5 lines in 2 files"}
	if len(got.Problems) > 0 || !reflect.DeepEqual(got.Read, want) {
		t.Errorf("problems %v\nread %q", got.Problems, got.Read)
	}
}

func TestUnderRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	trim := underRoot(link)
	for in, want := range map[string]string{
		filepath.Join(link, "a", "b.js"): filepath.Join("a", "b.js"),
		filepath.Join(real, "c.js"):      "c.js",
		"/elsewhere/d.js":                "/elsewhere/d.js",
		"e.js":                           "e.js",
		link + "x/f.js":                  link + "x/f.js",
	} {
		if got := trim(in); got != want {
			t.Errorf("underRoot(%q) = %q, want %q", in, got, want)
		}
	}
}
