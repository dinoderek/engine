package gatewrite

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

const summaryText = "# Quality gate results\n\nRun started: 2026-12-19T20:15:00Z\n\n" +
	"- PASS format (0.4s) — .test-ai-results/format.txt\n- FAIL unit (61.5s) — .test-ai-results/unit.txt\n- PASS lint (3.1s) — .test-ai-results/lint.txt\n\nOverall: FAIL\n"

// worktree is a repo root in a temporary directory holding files, by path
// from the root.
func worktree(t testing.TB, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func testdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// adopted is a worktree whose unit lane declares a tests and a coverage
// report, and whose lint lane declares one it does not write.
func adopted(t *testing.T) string {
	return worktree(t, map[string]string{
		"go.mod":                        "module example.com/m\n\ngo 1.27\n",
		".test-ai-results/summary.md":   summaryText,
		".test-ai-results/go-test.json": testdata(t, "go-test.jsonl"),
		".test-ai-results/cover.out":    testdata(t, "cover.out"),
		ConfigFile: report(`path = ".test-ai-results/go-test.json"`) +
			report(`kind = "coverage"`, `format = "go-cover"`, `path = ".test-ai-results/cover.out"`) +
			report(`lane = "lint"`, `path = ".test-ai-results/lint.json"`) +
			"[gate.rules]\ndrift_percent = 15\n",
	})
}

// facts is what a caller knows of a run.
func facts() gate.Run {
	return gate.Run{Run: "20261219T201500Z-4f2a", Repo: "o/r", Host: "mac", OS: "darwin", CPUs: 12, Commit: "abc", Branch: "feat/x", Writer: "test"}
}

func TestBuild(t *testing.T) {
	t.Parallel()
	in := facts()
	in.Seconds = 999 // Build sets the run's seconds from its lanes.
	got, err := Build(adopted(t), in)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Configured || len(got.Problems) > 0 {
		t.Fatalf("configured %v, problems %v", got.Configured, got.Problems)
	}
	run := facts()
	run.Lanes, run.Started, run.Seconds, run.Result = "format,lint,unit", time.Date(2026, 12, 19, 20, 15, 0, 0, time.UTC), 61.5, gate.Fail
	run.Rules = gate.Rules{DriftPercent: ptr(15.0)}
	run.Unread = []gate.Unread{{Lane: "lint", Path: ".test-ai-results/lint.json", Reason: "no such file or directory"}}
	tests, cov := wantTests(), wantCoverage()
	want := gate.Record{Run: run,
		Lanes: []gate.Lane{{Name: "format", Seconds: 0.4, Result: gate.Pass, Level: gate.LevelLane},
			{Name: "unit", Seconds: 61.5, Result: gate.Fail, Level: gate.LevelCoverage},
			{Name: "lint", Seconds: 3.1, Result: gate.Pass, Level: gate.LevelLane}},
		Packages: tests.packages, Tests: tests.tests, Coverage: cov.coverage}
	if !reflect.DeepEqual(got.Record, want) {
		t.Errorf("record\n%+v\nwant\n%+v", got.Record, want)
	}
}

func TestBuildKeepsEveryLaneAtLaneLevelWithoutEngineToml(t *testing.T) {
	t.Parallel()
	got, err := Build(worktree(t, map[string]string{".test-ai-results/summary.md": summaryText}), facts())
	if err != nil {
		t.Fatal(err)
	}
	if got.Configured || len(got.Problems) > 0 || len(got.Record.Run.Unread) > 0 || len(got.Record.Lanes) != 3 {
		t.Fatalf("built %+v", got)
	}
	for _, l := range got.Record.Lanes {
		if l.Level != gate.LevelLane {
			t.Errorf("lane %+v", l)
		}
	}
}

func TestBuildNamesEachReportItCouldNotUse(t *testing.T) {
	t.Parallel()
	root := worktree(t, map[string]string{
		".test-ai-results/summary.md": summaryText,
		".test-ai-results/bad.json":   "FAIL\n",
		".test-ai-results/empty.out":  "mode: set\n",
		".test-ai-results/dir.json/x": "",
		ConfigFile: report(`path = ".test-ai-results/bad.json"`) +
			report(`kind = "coverage"`, `format = "lcov"`, `path = "lcov.info"`) +
			report(`lane = "lint"`, `path = ".test-ai-results/dir.json"`) +
			report(`lane = "lint"`, `kind = "coverage"`, `format = "go-cover"`, `path = ".test-ai-results/empty.out"`) +
			report(`lane = "format"`, `path = ".test-ai-results/none-*.json"`) +
			"[gate.rules]\nmystery = 1\n",
	})
	got, err := Build(root, facts())
	if err != nil {
		t.Fatal(err)
	}
	want := []gate.Unread{
		{Lane: "format", Path: ".test-ai-results/none-*.json", Reason: "no file matches"},
		{Lane: "unit", Path: ".test-ai-results/bad.json", Reason: "line 1: not a go test -json event"},
		{Lane: "unit", Path: "lcov.info", Reason: "no such file or directory"},
		{Lane: "lint", Path: ".test-ai-results/dir.json", Reason: "not a regular file"},
		{Lane: "lint", Path: ".test-ai-results/empty.out", Reason: "empty report"},
	}
	if !reflect.DeepEqual(got.Record.Run.Unread, want) {
		t.Errorf("unread\n%+v\nwant\n%+v", got.Record.Run.Unread, want)
	}
	if len(got.Problems) != 1 || !got.Problems[0].Ignored {
		t.Errorf("problems %+v", got.Problems)
	}
	for _, l := range got.Record.Lanes {
		if l.Level != gate.LevelLane {
			t.Errorf("lane %+v", l)
		}
	}
}

func TestBuildReadsEveryMatchingFileAsOneReport(t *testing.T) {
	t.Parallel()
	lines := strings.SplitAfter(testdata(t, "go-test.jsonl"), "\n")
	root := worktree(t, map[string]string{
		"go.mod":                      "module example.com/m\n",
		".test-ai-results/summary.md": summaryText,
		"out/unit-1.jsonl":            strings.Join(lines[:7], ""),
		"out/unit-2.jsonl":            strings.Join(lines[7:], ""),
		"out/other.jsonl":             "not json\n",
		ConfigFile:                    report(`path = "out/unit-*.jsonl"`),
	})
	got, err := Build(root, facts())
	if err != nil {
		t.Fatal(err)
	}
	if want := wantTests(); !reflect.DeepEqual(got.Record.Tests, want.tests) || !reflect.DeepEqual(got.Record.Packages, want.packages) {
		t.Errorf("tests %+v\npackages %+v", got.Record.Tests, got.Record.Packages)
	}
	if got.Record.Lanes[1].Level != gate.LevelTests {
		t.Errorf("unit lane %+v", got.Record.Lanes[1])
	}
}

func TestBuildRefusesAReportOutsideTheRepo(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(outside, []byte(`{"Action":"pass","Package":"p","Elapsed":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	root := worktree(t, map[string]string{".test-ai-results/summary.md": summaryText, ConfigFile: report(`path = "link.json"`)})
	if err := os.Symlink(outside, filepath.Join(root, "link.json")); err != nil {
		t.Fatal(err)
	}
	got, err := Build(root, facts())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Record.Run.Unread) != 1 || !strings.Contains(got.Record.Run.Unread[0].Reason, "escapes") {
		t.Errorf("unread %+v", got.Record.Run.Unread)
	}
}

func TestBuildKeepsTheLastLineOfALaneRunAgain(t *testing.T) {
	t.Parallel()
	again := strings.Replace(summaryText, "\nOverall", "- PASS unit (70.0s) — .test-ai-results/unit.txt\n\nOverall", 1)
	got, err := Build(worktree(t, map[string]string{".test-ai-results/summary.md": again}), facts())
	if err != nil {
		t.Fatal(err)
	}
	want := []gate.Lane{{Name: "format", Seconds: 0.4, Result: gate.Pass, Level: gate.LevelLane},
		{Name: "unit", Seconds: 70, Result: gate.Pass, Level: gate.LevelLane},
		{Name: "lint", Seconds: 3.1, Result: gate.Pass, Level: gate.LevelLane}}
	if !reflect.DeepEqual(got.Record.Lanes, want) || got.Record.Run.Result != gate.Pass || got.Record.Run.Seconds != 70 {
		t.Errorf("lanes %+v, run %+v", got.Record.Lanes, got.Record.Run)
	}
}

// A mixed gate, lanes a and b in parallel then c alone, takes its
// measured wall time when the summary states it, else its longest lane's;
// its own FAIL fails it though every lane passed.
func TestBuildTakesTheRunsElapsedTimeAndResult(t *testing.T) {
	t.Parallel()
	lanes := "Run started: 2026-12-19T20:15:00Z\n\n- PASS a (8.0s)\n- PASS b (5.0s)\n- PASS c (4.0s)\n"
	for name, c := range map[string]struct {
		extra   string
		seconds float64
		result  string
	}{
		"measured": {"Run elapsed: 12.0s\nRun result: PASS\n", 12, gate.Pass},
		"legacy":   {"", 8, gate.Pass},
		"outer":    {"Run elapsed: 12.0s\nRun result: FAIL\n", 12, gate.Fail},
	} {
		got, err := Build(worktree(t, map[string]string{".test-ai-results/summary.md": lanes + c.extra}), facts())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if run := got.Record.Run; run.Seconds != c.seconds || run.Result != c.result || run.Lanes != "a,b,c" {
			t.Errorf("%s: run %+v, want %vs %s", name, run, c.seconds, c.result)
		}
		for _, l := range got.Record.Lanes {
			if l.Result != gate.Pass {
				t.Errorf("%s: lane %+v", name, l)
			}
		}
	}
}

func TestBuildNeedsASummary(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]map[string]string{
		"none":        {},
		"unparseable": {".test-ai-results/summary.md": "# Quality gate results\n"},
		"impossible":  {".test-ai-results/summary.md": summaryText + "Run elapsed: 61.4s\n"},
	} {
		if _, err := Build(worktree(t, files), facts()); err == nil || !strings.Contains(err.Error(), ".test-ai-results/summary.md") {
			t.Errorf("%s: err %v", name, err)
		}
	}
}

func TestBuildRefusesFactsThatMakeAnInvalidRecord(t *testing.T) {
	t.Parallel()
	bad := facts()
	bad.Run = ""
	if _, err := Build(worktree(t, map[string]string{".test-ai-results/summary.md": summaryText}), bad); err == nil || !strings.Contains(err.Error(), `field "run": missing`) {
		t.Errorf("err %v", err)
	}
}
