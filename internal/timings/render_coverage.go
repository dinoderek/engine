package timings

import (
	"fmt"
	"io"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// coverageTables is the coverage view: the default-branch measurements,
// then each task's comparisons, in the server's order. A gap is its
// reason, with no change.
func coverageTables(w io.Writer, entries []control.CoverageEntry) {
	var series, tasks []control.CoverageEntry
	for _, e := range entries {
		if e.Task == "" {
			series = append(series, e)
		} else {
			tasks = append(tasks, e)
		}
	}
	row(w, "default-branch measurements:")
	if len(series) == 0 {
		row(w, "none")
	} else {
		row(w, "STARTED", "RUN", "COMMIT", "LANE", "UNIT", "EVIDENCE", "PACKAGES", "SCOPE", "COVERED", "PERCENT", "NOTE")
	}
	for _, e := range series {
		m := e.Measurement
		if m == nil {
			row(w, "-", "-", "-", "-", "-", "-", "-", "-", "-", "-", orDash(e.Detail))
			continue
		}
		row(w, stamp(m.Started), m.Run, orDash(short(m.Commit)), m.Lane, m.Unit, orDash(m.Evidence), fmt.Sprint(m.Packages), orDash(short(m.Scope)),
			fmt.Sprintf("%d/%d", m.Covered, m.Total), percent(m.Percent), e.Detail)
	}
	row(w, "task comparisons:")
	if len(tasks) == 0 {
		row(w, "none")
		return
	}
	row(w, "TASK", "LANE", "UNIT", "CHANGE", "NOTE", "TASK SAMPLE", "BASELINE")
	for _, e := range tasks {
		lane, unit := "-", "-"
		if e.Measurement != nil {
			lane, unit = e.Measurement.Lane, e.Measurement.Unit
		}
		change := "-"
		if e.Points != nil {
			change = fmt.Sprintf("%+.2f pp", *e.Points)
		}
		row(w, e.Task, lane, unit, change, orDash(e.Detail), sample(e.Measurement), sample(e.Baseline))
	}
}

// sample is an observation as "<percent> <covered>/<total> <run>
// <started> <commit>", dirty when its run's tree was.
func sample(o *gate.Observation) string {
	if o == nil {
		return "-"
	}
	s := fmt.Sprintf("%s %d/%d %s %s", percent(o.Percent), o.Covered, o.Total, o.Run, stamp(o.Started))
	if o.Commit != "" {
		s += " " + short(o.Commit)
	}
	if o.Dirty {
		s += " dirty"
	}
	return s
}

func percent(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.2f%%", *p)
}

// short is a commit's or scope digest's first 12 characters; JSON has
// them whole.
func short(commit string) string {
	return commit[:min(len(commit), 12)]
}
