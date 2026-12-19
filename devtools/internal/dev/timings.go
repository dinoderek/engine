package dev

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dinoderek/engine/devtools/internal/lanes"
	"github.com/dinoderek/engine/devtools/internal/timings"
)

// hostTimings is the real host's timing setup. Runs are recorded everywhere
// but CI, whose runners vary too much to compare.
func hostTimings(getenv func(string) string) (timings.Config, bool) {
	dir, err := timings.DefaultDir(getenv)
	host, _ := os.Hostname()
	cfg := timings.Config{
		Dir:   dir,
		Run:   timings.Row{Host: host, OS: runtime.GOOS, CPUs: runtime.NumCPU()},
		Probe: timings.OSProbe{Run: timings.TimedExec(timings.ProbeTimeout), GOOS: runtime.GOOS, ReadFile: os.ReadFile},
		PID:   os.Getpid(), Alive: timings.ProcessAlive, Now: time.Now,
		Warn: os.Stderr,
	}
	return cfg, err == nil && getenv("CI") == ""
}

// runTimed runs the lanes and, unless recording is off, records the run with
// the packages it narrowed its lanes to: none for every package.
func (t Tool) runTimed(selected []lanes.Lane, set string, packages []string) int {
	var rec *timings.Recorder
	if t.Record {
		rec = timings.Start(t.runConfig(selected, set, packages))
	}
	results, code := lanes.Run(selected, t.Root, t.Self, t.Stdout)
	rec.Finish(code == 0, laneRows(results))
	return code
}

// runConfig completes the host's config with this run's context.
func (t Tool) runConfig(selected []lanes.Lane, set string, packages []string) timings.Config {
	cfg := t.Timings
	cfg.Results = filepath.Join(t.Root, lanes.Results)
	names := make([]string, len(selected))
	for i, l := range selected {
		names[i] = l.Name
	}
	sort.Strings(names)
	cfg.Run.Set, cfg.Run.Lanes, cfg.Run.Packages = set, strings.Join(names, ","), strings.Join(packages, " ")
	cfg.Run.Commit, _ = t.git(t.Root, "rev-parse", "HEAD")
	cfg.Run.Branch, _ = t.git(t.Root, "rev-parse", "--abbrev-ref", "HEAD")
	status, err := t.git(t.Root, "status", "--porcelain")
	cfg.Run.Dirty = err == nil && status != ""
	return cfg
}

func laneRows(results []lanes.Result) []timings.Row {
	rows := make([]timings.Row, len(results))
	for i, r := range results {
		result := "pass"
		if r.Code != 0 {
			result = "fail"
		}
		rows[i] = timings.Row{Kind: timings.KindLane, Name: r.Lane.Name, Result: result,
			Seconds: r.Elapsed.Seconds(), CPUSeconds: r.CPU.Seconds()}
	}
	return rows
}

// TimingsReport prints a report on this host's recorded runs.
func (t Tool) TimingsReport(args []string) int {
	if t.Timings.Dir == "" {
		fmt.Fprintln(t.Stderr, "dev: timings: neither XDG_DATA_HOME nor HOME is set")
		return 1
	}
	runs, warnings, err := timings.LoadRuns(t.Timings.Dir, timings.Default)
	if err != nil {
		fmt.Fprintln(t.Stderr, "dev: timings:", err)
		return 1
	}
	for _, w := range warnings {
		fmt.Fprintln(t.Stderr, "dev: timings:", w)
	}
	return timings.Report(runs, args, timings.Default, t.localRun(), t.Stdout)
}

// localRun is the id of the last run recorded from this checkout, or empty.
func (t Tool) localRun() string {
	data, err := os.ReadFile(filepath.Join(t.Root, lanes.Results, timings.RunFile))
	if err != nil {
		return ""
	}
	rows, err := timings.Decode(data, timings.RunFile)
	if err != nil || len(rows) == 0 {
		return ""
	}
	return rows[0].Run
}
