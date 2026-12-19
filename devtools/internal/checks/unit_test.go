package checks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/timings"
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

// fakeGoTest answers like go test -json -coverprofile: it prints output, writes
// profile to the -coverprofile path and records the command it ran.
func fakeGoTest(ran *string, output, profile string, fail error) func(string, []string) (string, error) {
	return func(name string, args []string) (string, error) {
		*ran = name + " " + strings.Join(args, " ")
		if path := flagValue(args, "-coverprofile="); path != "" && profile != "" {
			if err := os.WriteFile(path, []byte(profile), 0o644); err != nil {
				return "", err
			}
		}
		return output, fail
	}
}

var unitArgsOK = []string{"-timeout", "5m", "-min", "80", "-timings", "t.jsonl", "-coverprofile", "cover.out"}

func TestUnitRunsOnceWithCoverageAndNoRace(t *testing.T) {
	var ran string
	e, out := tree(t, nil, fakeGoTest(&ran, unitJSON, unitProfile, nil))
	expect(t, Run(e, "unit", unitArgsOK), 0, out, "ok  \tm/a\t0.30s",
		"unit: 1 packages, none failed; 80.0% of 5 statements covered (minimum 80%)",
		"unit:  75.0% of 4 statements, m/a.go")
	want := "go test -count=1 -json -covermode=set -coverpkg=./... -coverprofile=" +
		filepath.Join(e.Root, "cover.out") + " -timeout 5m ./..."
	if ran != want {
		t.Errorf("ran %q\nwant %q", ran, want)
	}
	if strings.Contains(ran, "-race") {
		t.Errorf("the unit lane ran the race detector: %q", ran)
	}
	data, err := os.ReadFile(filepath.Join(e.Root, "t.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := timings.Decode(data, "t.jsonl")
	if err != nil || len(rows) != 2 || rows[0].Name != "m/a TestOK" {
		t.Errorf("timings = %+v, %v", rows, err)
	}
	if got, err := os.ReadFile(filepath.Join(e.Root, "cover.out")); err != nil || string(got) != unitProfile {
		t.Errorf("profile = %q, %v", got, err)
	}
}

func TestUnitFailsBelowTheMinimum(t *testing.T) {
	var ran string
	e, out := tree(t, nil, fakeGoTest(&ran, unitJSON, unitProfile, nil))
	args := append([]string{}, unitArgsOK...)
	args[3] = "90"
	expect(t, Unit(e, args), 1, out, "unit: 80.0% of 5 statements covered (minimum 90%); add tests for the files above",
		"unit: 1 problem(s)")
}

func TestUnitFailures(t *testing.T) {
	var ran string
	output := `{"Action":"fail","Package":"m/a","Elapsed":0.3}` + "\n"
	e, out := tree(t, nil, fakeGoTest(&ran, output, unitProfile, errors.New("exit status 1")))
	expect(t, Unit(e, []string{"-min", "80", "-timings", "missing/dir/t.jsonl", "-coverprofile", "c.out", "./a", "./b"}), 1, out,
		"FAIL\tm/a", "could not write timings", "unit: exit status 1")
	if strings.Contains(ran, "-timeout") || !strings.HasSuffix(ran, " ./a ./b") {
		t.Errorf("no -timeout given, packages ./a ./b: ran %q", ran)
	}

	e, out = tree(t, nil, fakeGoTest(&ran, unitJSON, "", nil))
	expect(t, Unit(e, unitArgsOK), 1, out, "cover.out")

	e, out = tree(t, nil, fakeGoTest(&ran, unitJSON, "mode: set\ngarbage\n", nil))
	expect(t, Unit(e, unitArgsOK), 1, out, "cover profile line 2")

	for _, args := range [][]string{nil, {"-timings", "t", "-coverprofile", "c"}, {"-timings", "t", "-min", "80"}, {"-coverprofile", "c", "-min", "80"}} {
		out.Reset()
		expect(t, Unit(e, args), 2, out, "usage: dev check unit")
	}
	expect(t, Unit(e, []string{"-bogus"}), 2, out)
}
