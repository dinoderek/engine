package checks

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const unitJSON = `{"Action":"pass","Package":"m/a","Test":"TestOK","Elapsed":0.2}` + "\n" +
	`{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t0.30s\n"}` + "\n" +
	`{"Action":"pass","Package":"m/a","Elapsed":0.3}` + "\n"

// unitProfile covers 4 of 5 statements: 80%.
const unitProfile = "mode: set\n" +
	"m/a.go:1.1,2.1 3 1\n" +
	"m/a.go:3.1,4.1 1 0\n" +
	"m/b.go:1.1,2.1 1 0\n" +
	"m/b.go:1.1,2.1 1 1\n" // the same block from a second test binary

// unitDiff edits m/a.go's line 1, inside the covered block, since base0.
const unitDiff = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"

// fakeGoTest answers like go test -json -coverprofile: it prints output, writes
// profile to the -coverprofile path and records the command it ran. To git it
// answers base0 as the merge base and diff as the change.
func fakeGoTest(ran *string, output, profile string, fail error) func(string, []string) (string, error) {
	return fakeUnit(ran, output, profile, fail, unitDiff)
}

func fakeUnit(ran *string, output, profile string, fail error, diff string) func(string, []string) (string, error) {
	return func(name string, args []string) (string, error) {
		if name == "git" {
			switch args[0] {
			case "symbolic-ref":
				return "origin/main\n", nil
			case "merge-base":
				return "base0\n", nil
			case "-c":
				return diff, nil
			}
			return "", errors.New("unexpected git " + strings.Join(args, " "))
		}
		*ran = name + " " + strings.Join(args, " ")
		if path := flagValue(args, "-coverprofile="); path != "" && profile != "" {
			if err := os.WriteFile(path, []byte(profile), 0o644); err != nil {
				return "", err
			}
		}
		return output, fail
	}
}

// unitTree is a tree whose go.mod names module m, with run as its runner.
func unitTree(t *testing.T, run func(string, []string) (string, error)) (Env, *bytes.Buffer) {
	e, out := tree(t, map[string]string{"go.mod": "module m\n"}, run)
	e.RunTest = func(dir, name string, args ...string) (string, time.Duration, error) {
		output, err := e.Run(dir, name, args...)
		return output, 0, err
	}
	return e, out
}

var unitArgsOK = []string{"-timeout", "5m", "-min", "80", "-tests", "t.jsonl", "-coverprofile", "cover.out", "-changed-min", "80", "-changed-allow", "3"}

func TestUnitRunsOnceWithCoverageAndNoRace(t *testing.T) {
	var ran string
	e, out := unitTree(t, fakeGoTest(&ran, unitJSON, unitProfile, nil))
	expect(t, Run(e, "unit", unitArgsOK), 0, out, "ok  \tm/a\t0.30s",
		"unit: 1 packages, none failed; 80.0% of 5 statements covered (minimum 80%); "+
			"100.0% of 3 changed statements since base0 covered (minimum 80%, or at most 3 not covered)",
		"unit:  75.0% of 4 statements, m/a.go")
	want := "go test -count=1 -json -covermode=set -coverpkg=./... -coverprofile=" +
		filepath.Join(e.Root, "cover.out") + " -timeout 5m ./..."
	if ran != want {
		t.Errorf("ran %q\nwant %q", ran, want)
	}
	if strings.Contains(ran, "-race") {
		t.Errorf("the unit lane ran the race detector: %q", ran)
	}
	// The report holds the run's result events as go test wrote them, and
	// not its output.
	wantReport := `{"Action":"pass","Package":"m/a","Test":"TestOK","Elapsed":0.2}` + "\n" +
		`{"Action":"pass","Package":"m/a","Elapsed":0.3}` + "\n"
	if got, err := os.ReadFile(filepath.Join(e.Root, "t.jsonl")); err != nil || string(got) != wantReport {
		t.Errorf("report = %q, %v\nwant %q", got, err, wantReport)
	}
	if got, err := os.ReadFile(filepath.Join(e.Root, "cover.out")); err != nil || string(got) != unitProfile {
		t.Errorf("profile = %q, %v", got, err)
	}
}

func TestUnitFailsBelowTheMinimum(t *testing.T) {
	var ran string
	e, out := unitTree(t, fakeGoTest(&ran, unitJSON, unitProfile, nil))
	args := append([]string{}, unitArgsOK...)
	args[3] = "90"
	expect(t, Unit(e, args), 1, out, "unit: 80.0% of 5 statements covered (minimum 90%); add tests for the files above",
		"unit: 1 problem(s)")
}

func TestUnitFailures(t *testing.T) {
	var ran string
	output := `{"Action":"fail","Package":"m/a","Elapsed":0.3}` + "\n"
	e, out := unitTree(t, fakeGoTest(&ran, output, unitProfile, errors.New("exit status 1")))
	expect(t, Unit(e, []string{"-min", "80", "-changed-min", "80", "-tests", "missing/dir/t.jsonl", "-coverprofile", "c.out", "./a", "./b"}), 1, out,
		"FAIL\tm/a", "could not write the test report", "unit: exit status 1")
	if strings.Contains(ran, "-timeout") || !strings.HasSuffix(ran, " ./a ./b") {
		t.Errorf("no -timeout given, packages ./a ./b: ran %q", ran)
	}

	e, out = unitTree(t, fakeGoTest(&ran, unitJSON, "", nil))
	expect(t, Unit(e, unitArgsOK), 1, out, "cover.out")

	e, out = unitTree(t, fakeGoTest(&ran, unitJSON, "mode: set\ngarbage\n", nil))
	expect(t, Unit(e, unitArgsOK), 1, out, "cover profile line 2")

	for _, args := range [][]string{nil, without("-min"), without("-tests"), without("-coverprofile"), without("-changed-min")} {
		out.Reset()
		expect(t, Unit(e, args), 2, out, "usage: dev check unit")
	}
	expect(t, Unit(e, []string{"-bogus"}), 2, out)
	expect(t, Unit(e, append(unitArgsOK, "-cpu-warn", "-1s")), 2, out, "usage: dev check unit")
}

// A run that writes no cover profile, such as one that does not build,
// leaves no earlier report behind for engine to read as its own, and its
// plain build errors reach the lane's output only.
func TestUnitLeavesNoStaleReports(t *testing.T) {
	t.Parallel()
	var ran string
	e, out := unitTree(t, fakeGoTest(&ran, "# m/a\na.go:1: syntax error\n", "", errors.New("exit status 1")))
	for _, name := range []string{"t.jsonl", "cover.out"} {
		if err := os.WriteFile(filepath.Join(e.Root, name), []byte("stale\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, Unit(e, unitArgsOK), 1, out, "# m/a\na.go:1: syntax error\n", "unit: exit status 1")
	if got, err := os.ReadFile(filepath.Join(e.Root, "t.jsonl")); err != nil || len(got) != 0 {
		t.Errorf("report = %q, %v; want an empty one", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.Root, "cover.out")); !os.IsNotExist(err) {
		t.Errorf("the stale cover profile survived: %v", err)
	}

	// An earlier report that cannot be removed fails the lane before go runs.
	ran = ""
	if err := os.Remove(filepath.Join(e.Root, "t.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.Root, "t.jsonl", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	expect(t, Unit(e, unitArgsOK), 1, out, "unit: remove ")
	if ran != "" {
		t.Errorf("go ran: %q", ran)
	}
}

// Only a full run above the threshold warns, and the warning never fails it.
func TestUnitWarnsAboveItsCPUTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cpu  time.Duration
		pkgs []string
		warn bool
	}{
		{name: "full above", cpu: 3 * time.Second, pkgs: []string{"./..."}, warn: true},
		{name: "full below", cpu: time.Second},
		{name: "full at", cpu: 2 * time.Second},
		{name: "partial above", cpu: 3 * time.Second, pkgs: []string{"./a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ran string
			e, out := unitTree(t, fakeGoTest(&ran, unitJSON, unitProfile, nil))
			e.RunTest = func(dir, name string, args ...string) (string, time.Duration, error) {
				output, err := e.Run(dir, name, args...)
				return output, tc.cpu, err
			}
			args := append(append([]string{}, unitArgsOK...), "-cpu-warn", "2s")
			expect(t, Unit(e, append(args, tc.pkgs...)), 0, out, "go test CPU time "+tc.cpu.String())
			if warned := strings.Contains(out.String(), "unit: warning: go test CPU time 3s is over 2s\n"); warned != tc.warn {
				t.Errorf("warned %v, want %v: %s", warned, tc.warn, out)
			}
		})
	}
}

// without returns unitArgsOK less one flag and its value.
func without(name string) []string {
	var args []string
	for i := 0; i < len(unitArgsOK); i += 2 {
		if unitArgsOK[i] != name {
			args = append(args, unitArgsOK[i], unitArgsOK[i+1])
		}
	}
	return args
}

// uncoveredDiff edits m/a.go's line 1, in the covered block of 3 statements,
// and adds lines 3 and 4, in the uncovered block of 1: 75% of 4.
const uncoveredDiff = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n@@ -2,0 +3,2 @@\n+z\n+w\n"

func TestUnitJudgesTheChange(t *testing.T) {
	var ran string
	e, out := unitTree(t, fakeUnit(&ran, unitJSON, unitProfile, nil, uncoveredDiff))
	strict := append(without("-changed-allow"), "-changed-allow", "0")
	expect(t, Unit(e, strict), 1, out, "unit: changed lines no test ran: a.go:3-4",
		"unit: 75.0% of 4 changed statements since base0 covered (minimum 80%, or at most 0 not covered); add tests for the lines above",
		"unit: 1 problem(s)")

	out.Reset()
	expect(t, Unit(e, unitArgsOK), 0, out, "unit: changed lines no test ran: a.go:3-4",
		"75.0% of 4 changed statements since base0 covered (minimum 80%, or at most 3 not covered)")

	out.Reset()
	expect(t, Unit(e, append(strict, "-changed-skip", "b.go,a.go")), 0, out, "100.0% of 0 changed statements")

	// Whole-module and incremental coverage both fail: both are problems.
	out.Reset()
	expect(t, Unit(e, append(strict, "-min", "90")), 1, out, "minimum 90%); add tests for the files above",
		"add tests for the lines above", "unit: 2 problem(s)")
}

func TestUnitWithoutABase(t *testing.T) {
	var ran string
	e, out := unitTree(t, fakeUnit(&ran, unitJSON, unitProfile, nil, uncoveredDiff))
	e.LookupEnv = func(name string) (string, bool) { return "", name == BaseEnv }
	strict := append(without("-changed-allow"), "-changed-allow", "0")
	expect(t, Unit(e, strict), 0, out,
		`unit: cannot judge incremental coverage: DEV_UNIT_BASE is ""; judging whole-module coverage only`,
		"80.0% of 5 statements covered (minimum 80%); incremental coverage not judged")

	// Git cannot find a base: the lane fails.
	e, out = unitTree(t, func(name string, args []string) (string, error) {
		if name == "git" {
			return "fatal\n", errors.New("exit status 128")
		}
		return fakeGoTest(&ran, unitJSON, unitProfile, nil)(name, args)
	})
	expect(t, Unit(e, unitArgsOK), 1, out, "unit: cannot find origin's default branch")
}

// A run of named packages skips whole-module coverage, which only a run of
// every package can judge, and still judges the change; the same profile on
// a full run fails the minimum.
func TestUnitJudgesTheWholeModuleOnlyOnAFullRun(t *testing.T) {
	var ran string
	e, out := unitTree(t, fakeGoTest(&ran, unitJSON, unitProfile, nil))
	strict := append(without("-min"), "-min", "90")
	expect(t, Unit(e, append(strict, "./a", "./b")), 0, out,
		"unit: 1 packages, none failed; whole-module coverage not judged: the run covered only the packages named; "+
			"100.0% of 3 changed statements since base0 covered")
	if strings.Contains(out.String(), "m/a.go") || !strings.HasSuffix(ran, " ./a ./b") {
		t.Errorf("a partial run judged files or ran %q:\n%s", ran, out)
	}

	out.Reset()
	expect(t, Unit(e, append(strict, "./...")), 1, out, "unit: 80.0% of 5 statements covered (minimum 90%)")
}
