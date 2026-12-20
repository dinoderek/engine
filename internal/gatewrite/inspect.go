package gatewrite

import (
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/gate"
)

// Inspection is what engine gate check finds in a worktree: whether it has
// an engine.toml, each problem, and a line per report it read.
type Inspection struct {
	Configured bool
	Problems   []string
	Read       []string
}

// Inspect checks the worktree at root without recording: its engine.toml,
// and each declared report of the last gate run. A report whose lane did
// not run is not read, and says so. Every problem is listed; an unknown
// rule is one too.
func Inspect(root string) Inspection {
	cfg, problems, configured := LoadConfig(root)
	in := Inspection{Configured: configured}
	if !configured {
		return in
	}
	if cfg.Rules.LoadPerCPUCeiling != nil {
		in.Read = append(in.Read, "gate.rules.load_per_cpu_ceiling does nothing")
	}
	if cfg.Rules.PeakMultiple != nil {
		in.Read = append(in.Read, "gate.rules.peak_multiple does nothing")
	}
	for _, p := range problems {
		in.Problems = append(in.Problems, p.String())
	}
	if len(cfg.Reports) == 0 && len(problems) == 0 {
		in.Problems = append(in.Problems, ConfigFile+": declares no [[gate.report]]")
	}
	summary, err := ReadSummary(root)
	if err != nil {
		in.Problems = append(in.Problems, err.Error())
	}
	ran := make([]string, 0, len(summary.Lanes))
	for _, l := range summary.Lanes {
		ran = append(ran, l.Lane)
	}
	trim := trimmer(modulePath(root))
	for _, r := range cfg.Reports {
		label := fmt.Sprintf("%s (lane %s, %s, %s)", r.Path, r.Lane, r.Kind, r.Format)
		if err == nil && !slices.Contains(ran, r.Lane) {
			in.Read = append(in.Read, label+": not read, the lane did not run in the last gate run")
			continue
		}
		got, rerr := readReport(root, r, trim)
		if rerr != nil {
			in.Problems = append(in.Problems, label+": "+rerr.Error())
			continue
		}
		in.Read = append(in.Read, label+": "+got.describe())
	}
	return in
}

// describe says what a report gave, in a few words.
func (r rows) describe() string {
	if len(r.coverage) > 0 {
		t := r.coverage[0]
		pct := 0.0
		if t.Total > 0 {
			pct = 100 * float64(t.Covered) / float64(t.Total)
		}
		return fmt.Sprintf("%.1f%% of %d %s in %d files", pct, t.Total, t.Unit, files(r.coverage, t.Unit))
	}
	return fmt.Sprintf("%d packages, %d tests", len(r.packages), len(r.tests))
}

// files counts the file rows in unit.
func files(cs []gate.Coverage, unit string) int {
	n := 0
	for _, c := range cs {
		if c.Scope == gate.ScopeFile && c.Unit == unit {
			n++
		}
	}
	return n
}
