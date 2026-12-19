package timings

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Rules are the thresholds the analysis applies. They apply when reading, so
// a change re-applies to all history.
type Rules struct {
	BusyLoad        float64 // load per CPU before the first lane that marks a run contended
	MaxLoad         float64 // load per CPU during the run that marks it contended, whatever the history
	PeakFactor      float64 // a run's peak load above this multiple of the host's usual peak is contended
	History         int     // quiet runs a baseline is the median of
	MinHistory      int     // fewer quiet runs than this give no verdict
	StragglerFactor float64 // slower than this multiple of the baseline …
	StragglerMargin float64 // … and by at least this many seconds is a straggler
	Drift           float64 // a change of this fraction of the baseline, either way, is drift
	DriftFloor      float64 // seconds: measurements under this, before and after, never drift
}

// Default holds the thresholds ./dev timings uses.
var Default = Rules{
	BusyLoad: 1.0, MaxLoad: 2.5, PeakFactor: 2, History: 20, MinHistory: 5,
	StragglerFactor: 2, StragglerMargin: 1, Drift: 0.2, DriftFloor: 0.5,
}

// RunKey is the measurement key of a run's wall time.
const RunKey = "run"

// Run is one recorded run with its measurements, keyed "run", "lane <name>",
// "package <pkg>" or "test <pkg> <Test>".
type Run struct {
	Row
	Measures  map[string]float64
	Samples   []Row
	Contended string // why the run's timings cannot be trusted; empty when quiet
}

// Runs groups rows into runs, oldest first, and classifies each as quiet or
// contended. Rows whose run row is missing are dropped.
func Runs(rows []Row, rules Rules) []*Run {
	byID := map[string]*Run{}
	var order []*Run
	for _, r := range rows {
		if r.Kind == KindRun {
			run := &Run{Row: r, Measures: map[string]float64{RunKey: r.Seconds}}
			byID[r.Run] = run
			order = append(order, run)
		}
	}
	for _, r := range rows {
		run := byID[r.Run]
		switch {
		case run == nil || r.Kind == KindRun:
		case r.Kind == KindSample:
			run.Samples = append(run.Samples, r)
		default:
			run.Measures[r.Kind+" "+r.Name] = r.Seconds
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].Time.Before(order[j].Time) })
	for i, run := range order {
		run.Contended = contention(order, i, rules)
	}
	return order
}

// PeakLoad is the highest load per CPU sampled during the run.
func (r *Run) PeakLoad() float64 {
	peak := 0.0
	for _, s := range r.Samples {
		peak = math.Max(peak, s.Load1)
	}
	if r.CPUs == 0 {
		return peak
	}
	return peak / float64(r.CPUs)
}

// Quiet reports whether the run's timings can be trusted.
func (r *Run) Quiet() bool { return r.Contended == "" }

// comparable runs ran the same lanes. History is per host by where it is
// kept, so the host name, which can change with the network, is not compared.
func (r *Run) comparable(o *Run) bool { return r.Lanes == o.Lanes }

// contention says why runs[i] is contended, from its own samples and the
// quiet runs before it.
func contention(runs []*Run, i int, rules Rules) string {
	run := runs[i]
	for _, s := range run.Samples {
		if s.OtherRuns > 0 {
			return fmt.Sprintf("%d other gate run(s) on the host", s.OtherRuns)
		}
		if s.Baseline && run.CPUs > 0 && s.Load1/float64(run.CPUs) >= rules.BusyLoad {
			return fmt.Sprintf("host busy before the first lane: load %.1f on %d CPUs", s.Load1, run.CPUs)
		}
	}
	peak := run.PeakLoad()
	if peak >= rules.MaxLoad {
		return fmt.Sprintf("load peaked at %.1f per CPU", peak)
	}
	var peaks []float64
	for _, prior := range history(runs, i, rules.History) {
		peaks = append(peaks, prior.PeakLoad())
	}
	if len(peaks) >= rules.MinHistory && peak >= rules.BusyLoad && peak > rules.PeakFactor*median(peaks) {
		return fmt.Sprintf("load peaked at %.1f per CPU, %.1f× the usual %.1f", peak, peak/median(peaks), median(peaks))
	}
	return ""
}

// history is up to n quiet, passing runs before runs[i] comparable with it,
// newest first. A failed run stopped early or differently: it is another
// workload.
func history(runs []*Run, i, n int) []*Run {
	var out []*Run
	for j := i - 1; j >= 0 && len(out) < n; j-- {
		if runs[j].Quiet() && runs[j].Result == "pass" && runs[j].comparable(runs[i]) {
			out = append(out, runs[j])
		}
	}
	return out
}

// Baseline is the median of key over the quiet runs before runs[i], and
// whether there were enough of them.
func Baseline(runs []*Run, i int, key string, rules Rules) (float64, bool) {
	var values []float64
	for _, prior := range history(runs, i, math.MaxInt) {
		if v, ok := prior.Measures[key]; ok {
			values = append(values, v)
			if len(values) == rules.History {
				break
			}
		}
	}
	if len(values) < rules.MinHistory {
		return 0, false
	}
	return median(values), true
}

// Finding is one measurement compared with its baseline.
type Finding struct {
	Key      string
	Seconds  float64
	Baseline float64
}

// Change is the fraction the measurement moved from its baseline.
func (f Finding) Change() float64 {
	if f.Baseline == 0 {
		return math.Inf(1)
	}
	return (f.Seconds - f.Baseline) / f.Baseline
}

func (f Finding) String() string {
	return fmt.Sprintf("%-60s %8.2fs  baseline %8.2fs  %+5.0f%%", f.Key, f.Seconds, f.Baseline, 100*f.Change())
}

// Stragglers are runs[i]'s measurements far slower than their baselines.
func Stragglers(runs []*Run, i int, rules Rules) []Finding {
	return compare(runs, i, rules, func(v, base float64) bool {
		return v > math.Max(rules.StragglerFactor*base, base+rules.StragglerMargin)
	})
}

// Drift is runs[i]'s measurements that moved by rules.Drift or more, either
// way, from their baselines.
func Drift(runs []*Run, i int, rules Rules) []Finding {
	return compare(runs, i, rules, func(v, base float64) bool {
		return math.Max(v, base) >= rules.DriftFloor && math.Abs(v-base) >= rules.Drift*base
	})
}

func compare(runs []*Run, i int, rules Rules, flagged func(v, base float64) bool) []Finding {
	var out []Finding
	for key, v := range runs[i].Measures {
		if base, ok := Baseline(runs, i, key, rules); ok && flagged(v, base) {
			out = append(out, Finding{Key: key, Seconds: v, Baseline: base})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if math.Abs(out[a].Change()) != math.Abs(out[b].Change()) {
			return math.Abs(out[a].Change()) > math.Abs(out[b].Change())
		}
		return out[a].Key < out[b].Key
	})
	return out
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// Match finds the measurement keys a name given on the command line means:
// "run", a lane, a package, a whole key, or a test name in any package.
func Match(runs []*Run, name string) []string {
	seen := map[string]bool{}
	for _, run := range runs {
		for key := range run.Measures {
			if key == name || key == "lane "+name || key == "package "+name ||
				(strings.HasPrefix(key, KindTest+" ") && strings.HasSuffix(key, " "+name)) {
				seen[key] = true
			}
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
