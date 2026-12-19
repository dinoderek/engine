package dev

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/devtools/internal/affected"
	"github.com/dinoderek/engine/devtools/internal/checks"
	"github.com/dinoderek/engine/devtools/internal/lanes"
)

const diffUsage = "usage: ./dev test for --diff [<base>] [--only <lane>,... | --except <lane>,...]"

// diffArgs are ./dev test for --diff's arguments.
type diffArgs struct {
	base         string
	only, except []string
}

// parseDiffArgs reads what follows --diff: an optional base commit, then at
// most one of --only and --except, each with a comma-separated lane list.
func parseDiffArgs(registry []lanes.Lane, args []string) (diffArgs, error) {
	var d diffArgs
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		d.base, args = args[0], args[1:]
	}
	for len(args) > 0 {
		if len(args) < 2 || (args[0] != "--only" && args[0] != "--except") || d.only != nil || d.except != nil {
			return d, fmt.Errorf("unexpected %q", strings.Join(args, " "))
		}
		names := strings.Split(args[1], ",")
		if _, err := lanes.Select(registry, names); err != nil {
			return d, err
		}
		if args[0] == "--only" {
			d.only = names
		} else {
			d.except = names
		}
		args = args[2:]
	}
	return d, nil
}

// testDiff runs the required lanes and packages a change since the base can
// reach (docs/change-gates.md), plus the race lane off CI when the change
// touches concurrent code: the base is the unit lane's, and the lanes run
// with DEV_UNIT_BASE set to it, so incremental coverage judges the same change.
func (t Tool) testDiff(registry []lanes.Lane, args []string) int {
	d, err := parseDiffArgs(registry, args)
	if err != nil {
		fmt.Fprintf(t.Stderr, "dev: %v\n%s\n", err, diffUsage)
		return 2
	}
	sel, base, err := t.selectByDiff(registry, d.base)
	if err != nil {
		fmt.Fprintln(t.Stderr, "dev:", err)
		return 1
	}
	var selected []lanes.Lane
	for _, l := range sel.Lanes {
		if (d.only == nil || slices.Contains(d.only, l.Name)) && !slices.Contains(d.except, l.Name) {
			if base != "" {
				l.Env = append(l.Env, checks.BaseEnv+"="+base)
			}
			selected = append(selected, l)
		}
	}
	since := "an unknown base"
	if base != "" {
		since = base
	}
	fmt.Fprintf(t.Stdout, "dev: the change since %s selects %s\n", since, sel.Describe())
	if len(selected) == 0 {
		fmt.Fprintln(t.Stdout, "dev: no lane to run")
		return 0
	}
	return t.runTimed(selected, "diff", sel.Packages)
}

// selectByDiff works out the selection and the merge base it is judged from;
// an unknown base selects everything, without the race lane, and returns "".
func (t Tool) selectByDiff(registry []lanes.Lane, flagBase string) (affected.Selection, string, error) {
	env := checks.Env{Root: t.Root, Run: t.Run, Out: t.Stdout, GoVersion: t.GoVersion, LookupEnv: t.LookupEnv}
	base, unknown, err := env.ChangeBase(flagBase)
	if err != nil {
		return affected.Selection{}, "", err
	}
	if unknown != "" {
		return affected.Everything(registry, unknown), "", nil
	}
	files, err := affected.Files(t.Run, t.Root, base)
	if err != nil {
		return affected.Selection{}, "", err
	}
	graph, graphErr := affected.ReadGraph(t.Run, t.Root)
	sel := affected.Select(registry, files, graph, graphErr)
	if !t.onCI() {
		if why := affected.RaceTrigger(t.Root, files); why != "" {
			sel = sel.AddRace(registry, why)
		}
	}
	return sel, base, nil
}

// onCI reports whether CI is set, as on CI's runners, which never run the
// race lane.
func (t Tool) onCI() bool {
	if t.LookupEnv == nil {
		return false
	}
	v, _ := t.LookupEnv("CI")
	return v != ""
}
