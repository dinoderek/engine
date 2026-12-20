package timings

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// render writes reply as text: a header naming the selection, one line per
// entry in the server's order (or a line saying there are none), then the
// scopes the entries cite, limited detail, omitted entries and the command
// for the next page.
func render(w io.Writer, reply Reply, opts options) error {
	rep := reply.GateReport
	var b bytes.Buffer
	fmt.Fprintln(&b, header(reply))
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	switch rep.View {
	case control.ReportSlow:
		slowTable(tw, rep.Slow)
	case control.ReportTrend:
		trendTable(tw, rep.Trend)
	case control.ReportStragglers:
		stragglerTable(tw, rep.Stragglers)
	case control.ReportCoverage:
		coverageTables(tw, rep.Coverage)
	case control.ReportAdoption:
		adoptionLines(tw, rep.Adoption)
	default:
		runsTable(tw, rep.Runs)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	footer(&b, rep, opts)
	for line := range strings.Lines(b.String()) {
		if _, err := io.WriteString(w, strings.TrimRight(line, " \n")+"\n"); err != nil {
			return err
		}
	}
	return nil
}

// header names the repository, view, window and selection, and for
// coverage the default branch and where it came from.
func header(reply Reply) string {
	rep := reply.GateReport
	if rep.View == control.ReportAdoption && rep.Repo != "" {
		return fmt.Sprintf("%s adoption: %s", rep.Repo, plural(rep.Window, "repository"))
	}
	if rep.View == control.ReportAdoption {
		return fmt.Sprintf("adoption: %s (limit %d)", plural(rep.Window, "repository"), rep.Limit)
	}
	what := "runs selected"
	if rep.View == control.ReportCoverage {
		what = "default-branch runs"
	}
	h := fmt.Sprintf("%s %s", rep.Repo, rep.View)
	if rep.Key != "" {
		h += " " + rep.Key
	}
	h += fmt.Sprintf(": %d %s (limit %d", rep.Window, what, rep.Limit)
	if rep.Host != "" {
		h += ", host " + rep.Host
	}
	h += ")"
	if rep.View == control.ReportCoverage {
		if rep.DefaultBranch != "" {
			h += fmt.Sprintf("; default branch %s from %s", rep.DefaultBranch, reply.DefaultBranchSource)
		} else {
			h += "; default branch unknown"
		}
	}
	if rep.Detail != "" {
		h += "; " + rep.Detail
	}
	return h
}

// footer writes the scopes, limited detail, omitted entries and the next
// page's command.
func footer(w io.Writer, rep *control.GateReport, opts options) {
	for _, s := range rep.Scopes {
		fmt.Fprintf(w, "scope %s: %s\n", s.ID, scopeText(s))
	}
	if len(rep.Limited) > 0 {
		parts := make([]string, len(rep.Limited))
		for i, l := range rep.Limited {
			parts[i] = fmt.Sprintf("%s %s", l.Reason, plural(l.Runs, "run"))
		}
		fmt.Fprintf(w, "limited detail: %s\n", strings.Join(parts, ", "))
	}
	if rep.Omitted > 0 {
		fmt.Fprintf(w, "omitted: %s too large for any page\n", plural(rep.Omitted, "entry"))
	}
	if rep.Next != "" {
		fmt.Fprintf(w, "next page: %s\n", nextCommand(rep, opts))
	}
}

// scopeText is a scope's lanes and, per lane, its package count or that
// its package set is unknown.
func scopeText(s control.ReportScope) string {
	lanes := strings.Split(s.Lanes, ",")
	parts := make([]string, 0, len(lanes))
	for _, l := range lanes {
		if n, ok := s.Packages[l]; ok {
			parts = append(parts, fmt.Sprintf("%s %s", l, plural(n, "package")))
		} else {
			parts = append(parts, l+" packages unknown")
		}
	}
	return "lanes " + s.Lanes + "; " + strings.Join(parts, ", ")
}

// nextCommand is the command that reads the page after rep: the same
// selection, coverage's branch named, and rep's cursor.
func nextCommand(rep *control.GateReport, opts options) string {
	args := []string{"engine", "timings"}
	if opts.all {
		args = append(args, "--adoption")
	} else {
		args = append(args, opts.repo, rep.View)
	}
	if rep.Key != "" {
		args = append(args, rep.Key)
	}
	args = append(args, "--limit", fmt.Sprint(rep.Limit))
	if rep.Host != "" {
		args = append(args, "--host", rep.Host)
	}
	if rep.DefaultBranch != "" {
		args = append(args, "--default-branch", rep.DefaultBranch)
	}
	if opts.asJSON {
		args = append(args, "--json")
	}
	args = append(args, "--cursor", rep.Next)
	for i, a := range args {
		args[i] = quote(a)
	}
	return strings.Join(args, " ")
}

var plain = regexp.MustCompile(`^[A-Za-z0-9_./:=@,+-]+$`)

// quote is a for a POSIX shell: as it is when every byte is plain, else
// in single quotes.
func quote(a string) string {
	if plain.MatchString(a) {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	if strings.HasSuffix(noun, "y") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(noun, "y"))
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// row writes cells as one tab-separated line.
func row(w io.Writer, cells ...string) {
	fmt.Fprintln(w, strings.Join(cells, "\t"))
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func seconds(s float64) string { return fmt.Sprintf("%.1fs", s) }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// load is a load per CPU, or "unknown": never zero for a missing sample.
func load(l *float64) string {
	if l == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.2f", *l)
}

// runsTable is the runs view: a run a line.
func runsTable(w io.Writer, runs []control.ReportRun) {
	if len(runs) == 0 {
		row(w, "no runs are stored in this selection")
		return
	}
	row(w, "STARTED", "RUN", "HOST", "TASK", "RESULT", "SECONDS", "ARRIVAL", "STATE", "LOAD START/PEAK", "OVERLAPS", "BASELINE", "LANES", "DRIFT")
	for _, r := range runs {
		state, baseline := "provisional", fmt.Sprint(r.BaselineRuns)
		if r.Sealed {
			state = "sealed"
		}
		if r.WarmingUp {
			baseline += " warming up"
		}
		row(w, stamp(r.Started), r.Run, r.Host, orDash(r.Task), r.Result, seconds(r.Seconds), r.Arrival, state,
			load(r.StartLoad)+"/"+load(r.PeakLoad), fmt.Sprint(r.Overlaps), baseline, lanesText(r.Lanes), orDash(gate.DriftText(r.Drift)))
	}
}

// lanesText is each lane as "<name> <level> <result> <seconds>", with the
// reason it lacks test detail in brackets.
func lanesText(lanes []control.ReportLane) string {
	parts := make([]string, len(lanes))
	for i, l := range lanes {
		parts[i] = fmt.Sprintf("%s %s %s %s", l.Name, l.Level, l.Result, seconds(l.Seconds))
		if l.Detail != "" {
			parts[i] += " (" + l.Detail + ")"
		}
	}
	return orDash(strings.Join(parts, ", "))
}

// slowTable is the slow view: a measurement a line, its key last and in
// full, as trend takes it.
func slowTable(w io.Writer, slow []control.SlowEntry) {
	if len(slow) == 0 {
		row(w, "no passing measurements of passing runs in this selection")
		return
	}
	row(w, "KIND", "MEDIAN", "SAMPLES", "HOST", "SCOPE", "KEY")
	for _, e := range slow {
		scope := e.Scope
		if e.LaneOnly {
			scope += " lane-only"
		}
		row(w, e.Kind, seconds(e.Median), fmt.Sprint(e.Samples), e.Host, scope, e.Key)
	}
}

// trendTable is the trend view: a run a line, oldest first, a missing
// sample's seconds blank beside its reason.
func trendTable(w io.Writer, points []control.TrendPoint) {
	if len(points) == 0 {
		row(w, "no run in this selection ran this measurement's lane")
		return
	}
	row(w, "STARTED", "RUN", "HOST", "TASK", "RUN RESULT", "SCOPE", "SECONDS", "RESULT", "NOTE")
	for _, p := range points {
		secs := ""
		if p.Seconds != nil {
			secs = seconds(*p.Seconds)
		}
		var note []string
		if p.Detail != "" {
			note = append(note, p.Detail)
		}
		if p.ScopeChanged {
			note = append(note, "scope changed")
		}
		row(w, stamp(p.Started), p.Run, p.Host, orDash(p.Task), p.RunResult, p.Scope, secs, p.Result, strings.Join(note, ", "))
	}
}

// stragglerTable is the stragglers view: a measurement a line, newest run
// first.
func stragglerTable(w io.Writer, entries []control.StragglerEntry) {
	if len(entries) == 0 {
		row(w, "no stragglers in this selection")
		return
	}
	row(w, "STARTED", "RUN", "HOST", "TASK", "SECONDS", "REFERENCE", "SAMPLES", "LOAD START/PEAK", "OVERLAPS", "KEY")
	for _, e := range entries {
		row(w, stamp(e.Started), e.Run, e.Host, orDash(e.Task), seconds(e.Seconds), seconds(e.Reference), fmt.Sprint(e.Samples),
			load(e.StartLoad)+"/"+load(e.PeakLoad), fmt.Sprint(e.Overlaps), e.Key)
	}
}

// adoptionLines is the adoption view: a line per repository, then one per
// lane, levels lowest first, arrivals in order.
func adoptionLines(w io.Writer, repos []control.RepoAdoption) {
	if len(repos) == 0 {
		row(w, "no repositories")
		return
	}
	for _, a := range repos {
		line := fmt.Sprintf("%s %s: plan %s, routes %s", a.Repo, a.Slug, orDash(a.Plan), orDash(counts(a.Routes)))
		if a.Detail != "" {
			line += "; " + a.Detail
		}
		fmt.Fprintln(w, line)
		for _, l := range a.Lanes {
			levels := make([]string, 0, len(l.Levels))
			for _, level := range ordered(l.Levels, []string{gate.LevelLane, gate.LevelTests, gate.LevelCoverage}) {
				levels = append(levels, level+" "+counts(l.Levels[level]))
			}
			fmt.Fprintf(w, "  lane %s: highest %s; %s\n", l.Lane, l.Highest, strings.Join(levels, "; "))
		}
	}
}

// counts is each arrival's count, in arrival order, as "<route> <n>".
func counts(m map[string]int) string {
	parts := make([]string, 0, len(m))
	for _, k := range ordered(m, []string{control.ArrivalSubmitted, control.ArrivalArchived, control.ArrivalSummary}) {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

// ordered is m's keys: those in known first, in its order, then the rest
// sorted.
func ordered[V any](m map[string]V, known []string) []string {
	var out []string
	for _, k := range known {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(known, k) {
			out = append(out, k)
		}
	}
	return out
}
