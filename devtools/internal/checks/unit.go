package checks

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// unitFlags are dev check unit's arguments.
type unitFlags struct {
	tests, profile, timeout, base string
	minimum, changedMin           float64
	changedAllow                  int
	cpuWarn                       time.Duration
	skip                          map[string]bool
	packages                      []string
}

// Unit runs the test suite once, with statement coverage across every package
// in the module. From that one run it prints each package's result line and
// the output of every failed test, writes the run's go test -json result
// events to the -tests file and the cover profile to -coverprofile, the two
// reports engine.toml declares, and fails when the tests fail, when coverage
// is below -min percent, or when the change's incremental coverage fails
// (judgeChanges). A full run that uses more CPU time than -cpu-warn prints a
// warning and still passes, as a busy host alone can double that time. Both
// reports are removed first, so a run that writes neither leaves no older one
// behind. Failing to write the -tests file never fails the lane. The race
// detector stays off: the race lane runs it.
func Unit(e Env, args []string) int {
	const lane = "unit"
	f, ok := unitArgs(e, args)
	if !ok {
		return 2
	}
	profile, report := filepath.Join(e.Root, f.profile), filepath.Join(e.Root, f.tests)
	if err := removeReports(profile, report); err != nil {
		return e.fail(lane, err)
	}
	goArgs := []string{"test", "-count=1", "-json", "-covermode=set", "-coverpkg=./...", "-coverprofile=" + profile}
	if f.timeout != "" {
		goArgs = append(goArgs, "-timeout", f.timeout)
	}
	out, cpu, err := e.RunTest(e.Root, "go", append(goArgs, f.packages...)...)
	run := parseGoTest(out)
	fmt.Fprint(e.Out, run.text)
	fmt.Fprintf(e.Out, "%s: go test CPU time %s\n", lane, cpu)
	if werr := os.WriteFile(report, []byte(run.report), 0o644); werr != nil {
		fmt.Fprintf(e.Out, "%s: could not write the test report: %v\n", lane, werr)
	}
	if err != nil {
		return e.fail(lane, err)
	}
	data, err := os.ReadFile(profile)
	if err != nil {
		return e.fail(lane, err)
	}
	blocks, err := parseBlocks(string(data))
	if err != nil {
		return e.fail(lane, err)
	}
	var problems []string
	whole := "whole-module coverage not judged: the run covered only the packages named"
	if slices.Equal(f.packages, []string{"./..."}) {
		problems, whole = e.judgeCoverage(lane, blocks, f.minimum)
		if f.cpuWarn > 0 && cpu > f.cpuWarn {
			fmt.Fprintf(e.Out, "%s: warning: go test CPU time %s is over %s\n", lane, cpu, f.cpuWarn)
		}
	}
	changed, incremental, err := e.judgeChanges(lane, f, blocks)
	if err != nil {
		return e.fail(lane, err)
	}
	return e.report(lane, append(problems, changed...),
		fmt.Sprintf("%d packages, none failed; %s; %s", run.packages, whole, incremental))
}

// removeReports deletes the reports an earlier run left, if any.
func removeReports(paths ...string) error {
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// unitArgs parses dev check unit's flags and packages, printing usage when a
// required flag is missing.
func unitArgs(e Env, args []string) (unitFlags, bool) {
	f := unitFlags{skip: map[string]bool{}}
	var fs *flag.FlagSet
	if err := e.flags("unit", args, func(s *flag.FlagSet) {
		fs = s
		s.StringVar(&f.tests, "tests", "", "file for the run's go test -json result events, relative to the root (required)")
		s.StringVar(&f.profile, "coverprofile", "", "file for the cover profile, relative to the root (required)")
		s.Float64Var(&f.minimum, "min", -1, "minimum statement coverage, in percent (required)")
		s.StringVar(&f.timeout, "timeout", "", "go test's -timeout")
		s.DurationVar(&f.cpuWarn, "cpu-warn", 0, "CPU time above which a full run warns (0 never warns)")
		s.Float64Var(&f.changedMin, "changed-min", -1, "minimum coverage of the change's statements, in percent (required)")
		s.IntVar(&f.changedAllow, "changed-allow", 0, "uncovered changed statements that pass at any percentage")
		s.StringVar(&f.base, "base", "", "commit the change is judged against, through its merge base with HEAD")
		s.Func("changed-skip", "comma-separated files the incremental check skips", func(v string) error {
			for _, file := range strings.Split(v, ",") {
				f.skip[file] = true
			}
			return nil
		})
	}); err != nil {
		return f, false
	}
	if f.tests == "" || f.profile == "" || f.minimum < 0 || f.changedMin < 0 || f.cpuWarn < 0 {
		fmt.Fprintln(e.Out, "usage: dev check unit [-timeout <duration>] [-cpu-warn <duration>] -tests <file> -coverprofile <file> -min <percent>"+
			" -changed-min <percent> [-changed-allow <statements>] [-changed-skip <files>] [-base <commit>] [packages]")
		return f, false
	}
	f.packages = fs.Args()
	if len(f.packages) == 0 {
		f.packages = []string{"./..."}
	}
	return f, true
}

// judgeCoverage lists every file below the minimum and judges the module's
// total, returning the lane's problems and its summary.
func (e Env) judgeCoverage(lane string, blocks []block, minimum float64) ([]string, string) {
	files, total := fileTotals(blocks)
	for _, f := range files {
		if f.percent() < minimum {
			fmt.Fprintf(e.Out, "%s: %5.1f%% of %d statements, %s\n", lane, f.percent(), f.Total, f.File)
		}
	}
	summary := fmt.Sprintf("%.1f%% of %d statements covered (minimum %.0f%%)", total.percent(), total.Total, minimum)
	if total.percent() < minimum {
		return []string{summary + "; add tests for the files above"}, ""
	}
	return nil, summary
}
