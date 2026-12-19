package timings

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Usage lists the reports.
const Usage = `usage: ./dev timings <report>

  runs [n]            the last n runs (default 20): wall time, result, quiet or contended and why
  slow [n]            median lane times and the n slowest packages and tests (default 15), over quiet runs
  trend <name> [n]    one lane, package or test ("run" for the whole run) over the last n runs (default 20)
  stragglers [n]      measurements far above their baseline in the last n runs (default 1), with load
  drift               this checkout's last run against the baseline: what moved 20% or more beyond its usual spread;
                      exits 1 if the run, a lane or a package did (tests are listed as hints)
`

// Report prints the report args name and returns the exit code. local is
// the id of this checkout's last run, which drift judges; empty judges the
// host's last run.
func Report(runs []*Run, args []string, rules Rules, local string, out io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(out, Usage)
		return 2
	}
	if len(runs) == 0 {
		fmt.Fprintln(out, "timings: no runs recorded on this host yet")
		return 0
	}
	name, rest := args[0], args[1:]
	if name == "trend" {
		if len(rest) == 0 {
			fmt.Fprint(out, Usage)
			return 2
		}
		return reportWithCount(rest[1:], 20, out, func(n int) int { return trend(runs, rest[0], n, out) })
	}
	reports := map[string]struct {
		count int
		run   func(int) int
	}{
		"runs":       {20, func(n int) int { listRuns(runs, n, out); return 0 }},
		"slow":       {15, func(n int) int { slow(runs, n, rules, out); return 0 }},
		"stragglers": {1, func(n int) int { stragglers(runs, n, rules, out); return 0 }},
		"drift":      {0, func(int) int { return drift(runs, rules, local, out) }},
	}
	r, ok := reports[name]
	if !ok || (name == "drift" && len(rest) > 0) {
		fmt.Fprint(out, Usage)
		return 2
	}
	return reportWithCount(rest, r.count, out, r.run)
}

// reportWithCount parses an optional count argument.
func reportWithCount(args []string, def int, out io.Writer, run func(int) int) int {
	n := def
	if len(args) > 1 {
		fmt.Fprint(out, Usage)
		return 2
	}
	if len(args) == 1 {
		v, err := strconv.Atoi(args[0])
		if err != nil || v < 1 {
			fmt.Fprintf(out, "timings: %q is not a positive count\n", args[0])
			return 2
		}
		n = v
	}
	return run(n)
}

func status(r *Run) string {
	if r.Quiet() {
		return "quiet"
	}
	return "contended: " + r.Contended
}

func runLine(r *Run) string {
	return fmt.Sprintf("%s  %-26s %-5s %7.1fs  %-4s  %s", r.Time.Local().Format("2006-01-02 15:04"), r.Run, r.Set, r.Seconds, r.Result, status(r))
}

func listRuns(runs []*Run, n int, out io.Writer) {
	for _, r := range runs[max(0, len(runs)-n):] {
		fmt.Fprintln(out, runLine(r))
	}
}

// slow prints medians over the quiet runs comparable with the last one.
func slow(runs []*Run, n int, rules Rules, out io.Writer) {
	last := runs[len(runs)-1]
	// history looks before an index: put a copy of the last run after the
	// end so the sample includes the last run itself when it is quiet.
	sample := history(append(append([]*Run(nil), runs...), last), len(runs), rules.History)
	if len(sample) == 0 {
		fmt.Fprintf(out, "timings: no quiet run with lanes %s yet\n", last.Lanes)
		return
	}
	values := map[string][]float64{}
	for _, r := range sample {
		for k, v := range r.Measures {
			values[k] = append(values[k], v)
		}
	}
	fmt.Fprintf(out, "Median of %d quiet run(s) on %s, lanes %s\n", len(sample), last.Host, last.Lanes)
	for _, kind := range []string{RunKey, KindLane, KindPackage, KindTest} {
		limit := n
		if kind == RunKey || kind == KindLane {
			limit = len(values)
		}
		printSlowest(values, kind, limit, out)
	}
}

func printSlowest(values map[string][]float64, kind string, n int, out io.Writer) {
	type entry struct {
		key string
		v   float64
	}
	var entries []entry
	for k, vs := range values {
		if k == kind || strings.HasPrefix(k, kind+" ") {
			entries = append(entries, entry{k, median(vs)})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].v != entries[j].v {
			return entries[i].v > entries[j].v
		}
		return entries[i].key < entries[j].key
	})
	if len(entries) > n {
		entries = entries[:n]
	}
	for _, e := range entries {
		fmt.Fprintf(out, "  %8.2fs  %s\n", e.v, e.key)
	}
}

func trend(runs []*Run, name string, n int, out io.Writer) int {
	keys := Match(runs, name)
	switch len(keys) {
	case 0:
		fmt.Fprintf(out, "timings: nothing recorded is named %q\n", name)
		return 1
	case 1:
	default:
		fmt.Fprintf(out, "timings: %q matches %d measurements; name one:\n  %s\n", name, len(keys), strings.Join(keys, "\n  "))
		return 2
	}
	var lines []string
	for i := len(runs) - 1; i >= 0 && len(lines) < n; i-- {
		if v, ok := runs[i].Measures[keys[0]]; ok {
			lines = append(lines, fmt.Sprintf("%s  %-26s %8.2fs  %s", runs[i].Time.Local().Format("2006-01-02 15:04"), runs[i].Run, v, status(runs[i])))
		}
	}
	fmt.Fprintln(out, keys[0])
	for i := len(lines) - 1; i >= 0; i-- {
		fmt.Fprintln(out, "  "+lines[i])
	}
	return 0
}

func stragglers(runs []*Run, n int, rules Rules, out io.Writer) {
	for i := max(0, len(runs)-n); i < len(runs); i++ {
		r := runs[i]
		fmt.Fprintln(out, runLine(r))
		fmt.Fprintf(out, "  peak load %.2f per CPU\n", r.PeakLoad())
		for _, s := range r.Samples {
			if len(s.Top) > 0 {
				fmt.Fprintf(out, "  busiest at %s: %s\n", s.Time.Local().Format("15:04:05"), strings.Join(s.Top, ", "))
			}
		}
		found := Stragglers(runs, i, rules)
		if len(found) == 0 {
			fmt.Fprintln(out, "  no stragglers")
		}
		for _, f := range found {
			fmt.Fprintln(out, "  "+f.String())
		}
	}
}

// drift compares run local, or the last run, with its baseline; 1 when
// something drifted. Other sessions' runs on the host may come after local.
func drift(runs []*Run, rules Rules, local string, out io.Writer) int {
	i := len(runs) - 1
	for local != "" && i >= 0 && runs[i].Run != local {
		i--
	}
	if i < 0 {
		fmt.Fprintf(out, "timings: this checkout's last run %s is not in the host's history\n", local)
		return 0
	}
	last := runs[i]
	fmt.Fprintln(out, runLine(last))
	if last.Result != "pass" {
		fmt.Fprintln(out, "timings: the last run failed; drift compares green runs only")
		return 0
	}
	if !last.Quiet() {
		fmt.Fprintln(out, "timings: the last run was contended, so it says nothing about drift; rerun ./dev test on a quiet host")
		return 0
	}
	if _, ok := Baseline(runs, i, RunKey, rules); !ok {
		fmt.Fprintf(out, "timings: fewer than %d earlier quiet runs with these lanes: no baseline yet\n", rules.MinHistory)
		return 0
	}
	var gating, hints []Finding
	for _, f := range Drift(runs, i, rules) {
		if strings.HasPrefix(f.Key, KindTest+" ") {
			hints = append(hints, f)
		} else {
			gating = append(gating, f)
		}
	}
	if len(hints) > 0 {
		fmt.Fprintln(out, "Tests that moved (hints: one test's time is too noisy to judge alone):")
		for _, f := range hints[:min(len(hints), 10)] {
			fmt.Fprintln(out, "  "+f.String())
		}
	}
	if len(gating) == 0 {
		fmt.Fprintf(out, "timings: no run, lane or package drifted %.0f%% or more\n", 100*rules.Drift)
		return 0
	}
	fmt.Fprintln(out, "Drifted:")
	for _, f := range gating {
		fmt.Fprintln(out, "  "+f.String())
	}
	fmt.Fprintf(out, "timings: %d measurement(s) moved %.0f%% or more: find the cause of each and state it in the PR\n", len(gating), 100*rules.Drift)
	return 1
}
