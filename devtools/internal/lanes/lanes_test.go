package lanes

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const registry = "# comment\n" +
	"format\trequired\t*.go\tgofmt -l .\n" +
	"docs\trequired\t*.md,docs/\tdev check docs\n" +
	"ci\trequired\t.github/workflows/*.yml\tdev check ci\n" +
	"slow\textra\t*\tdev slow\n"

func names(lanes []Lane) string {
	var n []string
	for _, l := range lanes {
		n = append(n, l.Name)
	}
	return strings.Join(n, ",")
}

func TestParse(t *testing.T) {
	lanes, err := Parse(registry)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(lanes); got != "format,docs,ci,slow" {
		t.Errorf("names = %s", got)
	}
	if got := strings.Join(lanes[1].Command, " "); got != "dev check docs" {
		t.Errorf("command = %q", got)
	}
	for _, bad := range []string{"", "a\trequired\tx\n", "a\tsometimes\t*\tcmd\n", "a\trequired\t*\tx\na\trequired\t*\ty\n", "a\trequired\t*\t \n"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q): want an error", bad)
		}
	}
}

func TestLoad(t *testing.T) {
	root := t.TempDir()
	if _, err := Load(root); err == nil {
		t.Error("Load without a registry: want an error")
	}
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, Registry), []byte(registry), 0o644); err != nil {
		t.Fatal(err)
	}
	if lanes, err := Load(root); err != nil || len(lanes) != 4 {
		t.Errorf("Load = %d lanes, %v", len(lanes), err)
	}
}

// TestRepositoryRegistry pins the gate's shape: one test run (unit) in every
// gate, the race detector by name only, and no lane that reruns the tests.
func TestRepositoryRegistry(t *testing.T) {
	lanes, err := Load(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	gates := map[string]string{}
	for _, l := range lanes {
		gates[l.Name] = l.Gate
		if l.Name == "race" && !slices.Contains(l.Command, "-p=1") {
			t.Errorf("race must run one package at a time, got %q", l.Command)
		}
	}
	if gates["unit"] != "required" || gates["race"] != "extra" {
		t.Errorf("unit is %q and race %q; want required and extra", gates["unit"], gates["race"])
	}
	for _, gone := range []string{"coverage", "perf"} {
		if _, ok := gates[gone]; ok {
			t.Errorf("the %s lane reruns the tests the unit lane runs", gone)
		}
	}
}

func TestSelect(t *testing.T) {
	lanes, _ := Parse(registry)
	all, _ := Select(lanes, nil)
	if got := names(all); got != "format,docs,ci" {
		t.Errorf("default selection = %s", got)
	}
	named, err := Select(lanes, []string{"slow", "format"})
	if err != nil || names(named) != "slow,format" {
		t.Errorf("named selection = %s, %v", names(named), err)
	}
	if _, err := Select(lanes, []string{"nope"}); err == nil {
		t.Error("unknown lane: want an error")
	}
}

func TestExcept(t *testing.T) {
	lanes, _ := Parse(registry)
	rest, err := Except(lanes, []string{"docs"})
	if err != nil || names(rest) != "format,ci" {
		t.Errorf("except docs = %s, %v", names(rest), err)
	}
	if rest, _ := Except(lanes, []string{"slow"}); names(rest) != "format,docs,ci" {
		t.Errorf("except an extra lane = %s", names(rest))
	}
	if _, err := Except(lanes, []string{"nope"}); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("unknown lane: err = %v", err)
	}
}

func TestFor(t *testing.T) {
	lanes, _ := Parse(registry)
	tests := []struct {
		paths []string
		want  string
	}{
		{[]string{"internal/x/y.go"}, "format"},
		{[]string{"docs/a.txt"}, "docs"},
		{[]string{"internal/docs/a.txt"}, "docs"},
		{[]string{"notdocs/a.txt"}, ""},
		{[]string{"./README.md"}, "docs"},
		{[]string{".github/workflows/ci.yml"}, "ci"},
		{[]string{".github/dependabot.yml"}, ""},
		{[]string{"a.go", "b.md"}, "format,docs"},
		{[]string{"scripts/lanes.tsv"}, "format,docs,ci"},
	}
	for _, tt := range tests {
		if got := names(For(lanes, tt.paths)); got != tt.want {
			t.Errorf("For(%v) = %q, want %q", tt.paths, got, tt.want)
		}
	}
}

func TestList(t *testing.T) {
	lanes, _ := Parse(registry)
	if got := List(lanes); !strings.Contains(got, "slow         extra    dev slow") {
		t.Errorf("List =\n%s", got)
	}
}

func TestRunWritesEveryLaneWithoutFailFast(t *testing.T) {
	root := t.TempDir()
	lanes := []Lane{
		{Name: "fails", Command: []string{"go", "no-such-subcommand"}},
		{Name: "passes", Command: []string{"go", "env", "GOROOT"}},
		{Name: "self", Command: []string{"dev", "env", "GOOS"}},
		{Name: "missing", Command: []string{"no-such-binary-anywhere"}},
	}
	var out bytes.Buffer
	results, code, summarised := Run(lanes, root, "go", &out, nil)
	if code != 1 || len(results) != len(lanes) || !summarised {
		t.Errorf("exit code %d, want 1; %d results for %d lanes; summary written %v", code, len(results), len(lanes), summarised)
	}
	summary := out.String()
	for _, want := range []string{"- FAIL fails", "- PASS passes", "- PASS self", "- FAIL missing", "Overall: FAIL"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
	missing, err := os.ReadFile(filepath.Join(root, Results, "missing.txt"))
	if err != nil || !strings.Contains(string(missing), "could not start lane") {
		t.Errorf("missing.txt = %q, %v", missing, err)
	}
	if _, err := os.Stat(filepath.Join(root, Results, "summary.md")); err != nil {
		t.Error(err)
	}

	out.Reset()
	if results, code, summarised := Run(lanes[1:2], root, "go", &out, nil); code != 0 || results[0].CPU <= 0 || !summarised {
		t.Errorf("passing run: exit code %d, summary written %v\n%s", code, summarised, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, Results, "fails.txt")); !os.IsNotExist(err) {
		t.Errorf("a lane output from the previous run survived: %v", err)
	}
}

// A lane's own warnings are counted in the summary and leave it passing;
// another program's are not.
func TestRunCountsWarnings(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	lanes := []Lane{{Name: "slow", Command: []string{"printf", `slow: warning: a\nother: warning: b\nslow: warning: c\n`}}}
	if results, code, _ := Run(lanes, t.TempDir(), "go", &out, nil); code != 0 || results[0].Warnings != 2 ||
		!strings.Contains(out.String(), "slow.txt (warnings: 2)\n") {
		t.Errorf("exit code %d, results %+v\n%s", code, results, out.String())
	}
}

// A run that cannot write its summary, or cannot even clear the last run's
// results, says it wrote none, so nothing reads the last run's as its own.
func TestRunWithoutASummary(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	var out bytes.Buffer
	blocker := []Lane{{Name: "blocker", Command: []string{"mkdir", filepath.Join(Results, "summary.md")}}}
	if _, code, summarised := Run(blocker, root, "go", &out, nil); code != 1 || summarised {
		t.Errorf("summary.md a directory: exit code %d, summary written %v\n%s", code, summarised, out.String())
	}

	// A root that is a file: the last results cannot be cleared, by any user.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if results, code, summarised := Run(blocker, file, "go", &out, nil); code != 1 || summarised || results != nil {
		t.Errorf("results not removable: exit code %d, summary written %v, results %v", code, summarised, results)
	}
}

func TestSummary(t *testing.T) {
	got := Summary([]Result{{Lane: Lane{Name: "unit"}, Elapsed: 1500 * time.Millisecond},
		{Lane: Lane{Name: "docs"}, Warnings: 2}}, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	want := "# Quality gate results\n\nRun started: 2026-01-02T03:04:05Z\n\n" +
		"- PASS unit (1.5s) — .test-ai-results/unit.txt\n" +
		"- PASS docs (0.0s) — .test-ai-results/docs.txt (warnings: 2)\n\nOverall: PASS\n"
	if got != want {
		t.Errorf("Summary =\n%s\nwant\n%s", got, want)
	}
}
