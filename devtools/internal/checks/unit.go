package checks

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/devtools/internal/timings"
)

// unitFlags are dev check unit's arguments.
type unitFlags struct {
	timings, profile, timeout, base string
	minimum, changedMin             float64
	changedAllow                    int
	cpuBudget                       time.Duration
	skip                            map[string]bool
	packages                        []string
}

// Unit runs the test suite once, with statement coverage across every package
// in the module. From that one run it prints each package's result line and
// the output of every failed test, writes the packages' and tests' timings to
// the -timings file and the cover profile to -coverprofile, and fails when the
// tests fail, when coverage is below -min percent, when the change's
// incremental coverage fails (judgeChanges), or when a full run exceeds
// -cpu-budget. Failing to write the timings never fails the lane.
// The race detector stays off: the race lane runs it.
func Unit(e Env, args []string) int {
	const lane = "unit"
	f, ok := unitArgs(e, args)
	if !ok {
		return 2
	}
	profile := filepath.Join(e.Root, f.profile)
	goArgs := []string{"test", "-count=1", "-json", "-covermode=set", "-coverpkg=./...", "-coverprofile=" + profile}
	if f.timeout != "" {
		goArgs = append(goArgs, "-timeout", f.timeout)
	}
	out, cpu, err := e.RunTest(e.Root, "go", append(goArgs, f.packages...)...)
	rows, text := timings.ParseGoTest(out)
	fmt.Fprint(e.Out, text)
	fmt.Fprintf(e.Out, "%s: go test CPU time %s\n", lane, cpu)
	if werr := os.WriteFile(filepath.Join(e.Root, f.timings), timings.Encode(rows), 0o644); werr != nil {
		fmt.Fprintf(e.Out, "%s: could not write timings: %v\n", lane, werr)
	}
	if err != nil {
		return e.fail(lane, err)
	}
	packages := 0
	for _, r := range rows {
		if r.Kind == timings.KindPackage {
			packages++
		}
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
		if f.cpuBudget > 0 && cpu > f.cpuBudget {
			problems = append(problems, fmt.Sprintf("go test CPU time %s exceeds budget %s", cpu, f.cpuBudget))
		}
	}
	changed, incremental, err := e.judgeChanges(lane, f, blocks)
	if err != nil {
		return e.fail(lane, err)
	}
	return e.report(lane, append(problems, changed...),
		fmt.Sprintf("%d packages, none failed; %s; %s", packages, whole, incremental))
}

// unitArgs parses dev check unit's flags and packages, printing usage when a
// required flag is missing.
func unitArgs(e Env, args []string) (unitFlags, bool) {
	f := unitFlags{skip: map[string]bool{}}
	var fs *flag.FlagSet
	if err := e.flags("unit", args, func(s *flag.FlagSet) {
		fs = s
		s.StringVar(&f.timings, "timings", "", "file for package and test timings, relative to the root (required)")
		s.StringVar(&f.profile, "coverprofile", "", "file for the cover profile, relative to the root (required)")
		s.Float64Var(&f.minimum, "min", -1, "minimum statement coverage, in percent (required)")
		s.StringVar(&f.timeout, "timeout", "", "go test's -timeout")
		s.DurationVar(&f.cpuBudget, "cpu-budget", 0, "maximum CPU time for a full run (0 leaves it unbounded)")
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
	if f.timings == "" || f.profile == "" || f.minimum < 0 || f.changedMin < 0 || f.cpuBudget < 0 {
		fmt.Fprintln(e.Out, "usage: dev check unit [-timeout <duration>] [-cpu-budget <duration>] -timings <file> -coverprofile <file> -min <percent>"+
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
