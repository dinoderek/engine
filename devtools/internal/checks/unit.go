package checks

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dinoderek/engine/devtools/internal/timings"
)

// Unit runs the whole test suite under the race detector, prints each
// package's result line and the output of every failed test, and writes the
// packages' and tests' timings to the -timings file. Failing to write them
// never fails the lane.
func Unit(e Env, args []string) int {
	const lane = "unit"
	var path, timeout string
	if err := e.flags(lane, args, func(fs *flag.FlagSet) {
		fs.StringVar(&path, "timings", "", "file for package and test timings, relative to the root (required)")
		fs.StringVar(&timeout, "timeout", "", "go test's -timeout")
	}); err != nil {
		return 2
	}
	if path == "" {
		fmt.Fprintln(e.Out, "usage: dev check unit [-timeout <duration>] -timings <file>")
		return 2
	}
	goArgs := []string{"test", "-race", "-count=1", "-json"}
	if timeout != "" {
		goArgs = append(goArgs, "-timeout", timeout)
	}
	out, err := e.Run(e.Root, "go", append(goArgs, "./...")...)
	rows, text := timings.ParseGoTest(out)
	fmt.Fprint(e.Out, text)
	if werr := os.WriteFile(filepath.Join(e.Root, path), timings.Encode(rows), 0o644); werr != nil {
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
	return e.report(lane, nil, fmt.Sprintf("%d packages, none failed", packages))
}
