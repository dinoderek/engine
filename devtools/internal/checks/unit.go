package checks

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dinoderek/engine/devtools/internal/timings"
)

// unitFlags are dev check unit's arguments.
type unitFlags struct {
	timings, profile, timeout string
	minimum                   float64
	packages                  []string
}

// Unit runs the test suite once, with statement coverage across every package
// in the module. From that one run it prints each package's result line and
// the output of every failed test, writes the packages' and tests' timings to
// the -timings file and the cover profile to -coverprofile, and fails when the
// tests fail or coverage is below -min percent. Failing to write the timings
// never fails the lane. The race detector stays off: the race lane runs it.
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
	out, err := e.Run(e.Root, "go", append(goArgs, f.packages...)...)
	rows, text := timings.ParseGoTest(out)
	fmt.Fprint(e.Out, text)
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
	return e.judgeCoverage(lane, profile, f.minimum, fmt.Sprintf("%d packages, none failed", packages))
}

// unitArgs parses dev check unit's flags and packages, printing usage when a
// required flag is missing.
func unitArgs(e Env, args []string) (unitFlags, bool) {
	var f unitFlags
	var fs *flag.FlagSet
	if err := e.flags("unit", args, func(s *flag.FlagSet) {
		fs = s
		s.StringVar(&f.timings, "timings", "", "file for package and test timings, relative to the root (required)")
		s.StringVar(&f.profile, "coverprofile", "", "file for the cover profile, relative to the root (required)")
		s.Float64Var(&f.minimum, "min", -1, "minimum statement coverage, in percent (required)")
		s.StringVar(&f.timeout, "timeout", "", "go test's -timeout")
	}); err != nil {
		return f, false
	}
	if f.timings == "" || f.profile == "" || f.minimum < 0 {
		fmt.Fprintln(e.Out, "usage: dev check unit [-timeout <duration>] -timings <file> -coverprofile <file> -min <percent> [packages]")
		return f, false
	}
	f.packages = fs.Args()
	if len(f.packages) == 0 {
		f.packages = []string{"./..."}
	}
	return f, true
}

// judgeCoverage reads the run's cover profile, lists every file below the
// minimum, and fails when the module's total is below it.
func (e Env) judgeCoverage(lane, profile string, minimum float64, ran string) int {
	data, err := os.ReadFile(profile)
	if err != nil {
		return e.fail(lane, err)
	}
	files, total, err := parseProfile(string(data))
	if err != nil {
		return e.fail(lane, err)
	}
	for _, f := range files {
		if f.percent() < minimum {
			fmt.Fprintf(e.Out, "%s: %5.1f%% of %d statements, %s\n", lane, f.percent(), f.Total, f.File)
		}
	}
	summary := fmt.Sprintf("%.1f%% of %d statements covered (minimum %.0f%%)", total.percent(), total.Total, minimum)
	if total.percent() < minimum {
		return e.report(lane, []string{summary + "; add tests for the files above"}, "")
	}
	return e.report(lane, nil, ran+"; "+summary)
}
