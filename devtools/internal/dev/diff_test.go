package dev

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/lanes"
	"github.com/dinoderek/engine/devtools/internal/repo"
)

// diffModule is a Tool on a real git repository of module m, committed: b
// imports a, and c stands alone, each with a test. Its registry runs go test
// on the packages and prints the lanes' environment; its extra race lane
// lists the packages it is given.
func diffModule(t *testing.T) (Tool, *bytes.Buffer) {
	t.Helper()
	for _, tool := range []string{"git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	tool, stdout, _ := fakeTool(t, nil)
	tool.Run = repo.Exec
	files := map[string]string{
		"go.mod": "module m\n\ngo 1.22\n",
		lanes.Registry: "unit\trequired\t*.go\tgo test -count=1 ./...\nenv\trequired\t*.go\tenv\ndocs\trequired\t*.md\tgo version\n" +
			"race\textra\t*.go\tgo list ./...\n",
		"a/a.go":      "package a\n\nfunc A() int { return 1 }\n",
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
		"b/b.go":      "package b\n\nimport \"m/a\"\n\nfunc B() int { return a.A() }\n",
		"b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"c/c.go":      "package c\n",
		"c/c_test.go": "package c\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n",
		"README.md":   "# m\n",
		".gitignore":  lanes.Results + "/\n",
	}
	for name, text := range files {
		writeFile(t, filepath.Join(tool.Root, name), text)
	}
	gitIn(t, tool.Root, "init", "--quiet")
	gitIn(t, tool.Root, "add", "-A")
	gitIn(t, tool.Root, "commit", "--quiet", "-m", "base")
	return tool, stdout
}

func laneOutput(t *testing.T, tool Tool, lane string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(tool.Root, lanes.Results, lane+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A change to one package runs its tests and its importer's, not a third
// package's, and the lanes judge the change from the same base.
func TestTestForDiffRunsTheReachedPackages(t *testing.T) {
	t.Parallel()
	tool, stdout := diffModule(t)
	head := gitIn(t, tool.Root, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(tool.Root, "a", "a.go"), "package a\n\nfunc A() int { return 2 }\n")
	calls := fakeEngine(t, &tool, "0")
	if code := tool.Main([]string{"test", "for", "--diff", "HEAD"}); code != 0 {
		t.Fatalf("exit %d\n%s", code, stdout.String())
	}
	for _, line := range []string{"dev: the change since " + head + " selects lanes: unit, env; packages, 2 of 3: ./a ./b",
		"PASS unit", "PASS env"} {
		if !strings.Contains(stdout.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, stdout.String())
		}
	}
	unit := laneOutput(t, tool, "unit")
	if !strings.Contains(unit, "ok  \tm/a") || !strings.Contains(unit, "ok  \tm/b") || strings.Contains(unit, "m/c") {
		t.Errorf("unit lane ran:\n%s", unit)
	}
	if env := laneOutput(t, tool, "env"); !strings.Contains(env, "DEV_UNIT_BASE="+head+"\n") {
		t.Errorf("the lanes lack the base:\n%s", env)
	}
	// The narrowed run is recorded once, after its summary.
	if got := calls(); len(got) != 1 || got[0].args != "gate record" || !strings.Contains(got[0].summary, "- PASS unit") {
		t.Fatalf("engine calls %+v", got)
	}
}

// Neither concurrency syntax nor the CI split opts in to race.
func TestDiffRaceRequiresExplicitLocalSelection(t *testing.T) {
	t.Parallel()
	tool, stdout := diffModule(t)
	writeFile(t, filepath.Join(tool.Root, "a", "a.go"), "package a\n\nfunc A() int { go A(); return 2 }\n")
	for _, ci := range []bool{false, true} {
		tool.LookupEnv = func(name string) (string, bool) {
			if ci && name == "CI" {
				return "true", true
			}
			return "", false
		}
		stdout.Reset()
		want(t, tool.Main([]string{"test", "for", "--diff", "HEAD"}), 0, stdout,
			"selects lanes: unit, env; packages, 2 of 3: ./a ./b\n", "PASS unit")
		if _, err := os.Stat(filepath.Join(tool.Root, lanes.Results, "race.txt")); !os.IsNotExist(err) {
			t.Errorf("CI=%v: unexpected race result, stat error %v", ci, err)
		}
	}
	stdout.Reset()
	want(t, tool.Main([]string{"test", "for", "--diff", "HEAD", "--only", "race"}), 0, stdout, "no lane to run")
}

// Test-only changes and changes to shared state need no particular syntax.
func TestDiffExplicitRaceUsesAffectedPackages(t *testing.T) {
	t.Parallel()
	tool, stdout := diffModule(t)
	writeFile(t, filepath.Join(tool.Root, "a", "shared_test.go"), "package a\n")
	want(t, tool.Main([]string{"test", "for", "--diff", "HEAD", "--only", "race"}), 0, stdout, "PASS race")
	if strings.Contains(stdout.String(), "PASS unit") || strings.Contains(stdout.String(), "PASS env") {
		t.Errorf("unexpected extra lanes:\n%s", stdout)
	}
	if race := laneOutput(t, tool, "race"); !strings.Contains(race, "m/a\nm/b\n") || strings.Contains(race, "m/c") {
		t.Errorf("race lane ran on:\n%s", race)
	}
}

// A Markdown change runs only its lanes, and a job's --only can leave none.
func TestTestForDiffOnMarkdown(t *testing.T) {
	t.Parallel()
	tool, stdout := diffModule(t)
	writeFile(t, filepath.Join(tool.Root, "README.md"), "# m, changed\n")
	if code := tool.Main([]string{"test", "for", "--diff", "HEAD", "--except", "unit"}); code != 0 ||
		!strings.Contains(stdout.String(), "selects lanes: docs\n") || !strings.Contains(stdout.String(), "PASS docs") {
		t.Fatalf("exit %d\n%s", code, stdout.String())
	}
	if code := tool.Main([]string{"test", "for", "--diff", "HEAD", "--only", "unit,env"}); code != 0 ||
		!strings.Contains(stdout.String(), "dev: no lane to run") {
		t.Fatalf("--only unit,env: exit %d\n%s", code, stdout.String())
	}
}

// An unknown base selects everything and leaves the base to each lane.
func TestTestForDiffWithAnUnknownBase(t *testing.T) {
	t.Parallel()
	tool, stdout := diffModule(t)
	tool.LookupEnv = func(name string) (string, bool) {
		return map[string]string{"DEV_UNIT_BASE": "0000"}[name], name == "DEV_UNIT_BASE"
	}
	if code := tool.Main([]string{"test", "for", "--diff", "--only", "docs"}); code != 0 {
		t.Fatalf("exit %d\n%s", code, stdout.String())
	}
	if want := `the change since an unknown base selects lanes: unit, env, docs; every package, because DEV_UNIT_BASE is "0000"`; !strings.Contains(stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, stdout.String())
	}
}

func TestTestForDiffUsageAndErrors(t *testing.T) {
	t.Parallel()
	tool, stdout, stderr := fakeTool(t, nil)
	writeFile(t, filepath.Join(tool.Root, lanes.Registry), "unit\trequired\t*.go\tgo test ./...\n")
	for _, args := range [][]string{
		{"--only"},
		{"--only", "nope"},
		{"--except", "nope"},
		{"--only", "unit", "--except", "unit"},
		{"HEAD", "extra"},
		{"--list"},
	} {
		stderr.Reset()
		want(t, tool.Main(append([]string{"test", "for", "--diff"}, args...)), 2, stderr, "usage: ./dev test for --diff")
	}
	stderr.Reset()
	// No origin and no base: the base is unknown to git.
	want(t, tool.Main([]string{"test", "for", "--diff"}), 1, stderr, "dev: cannot find origin's default branch")
	stderr.Reset()
	want(t, tool.Main([]string{"help"}), 0, stdout, "test for --diff [<base>]")
}
