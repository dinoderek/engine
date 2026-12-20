package timings

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Rules are the thresholds the analysis applies. They apply when reading, so
// a change re-applies to all history.
type Rules struct {
	BusyLoad        float64 // load per CPU before the first lane that marks a run contended …
	LoadLag         float64 // … unless a run ended less than this many seconds before (the 1-minute average lags)
	MaxLoad         float64 // load per CPU during the run that marks it contended, whatever the history
	PeakFactor      float64 // a run's peak load above this multiple of the host's usual peak is contended
	OwnLoad         float64 // seconds: a run this long can raise the 1-minute average by itself
	History         int     // runs a baseline or the usual peak is the median of
	MinHistory      int     // fewer of those runs than this give no verdict
	StragglerFactor float64 // slower than this multiple of the baseline …
	StragglerMargin float64 // … and by at least this many seconds is a straggler
	Drift           float64 // a change of this fraction of the baseline, either way, is drift
	DriftFloor      float64 // seconds: measurements under this, before and after, never drift
	Spread          float64 // drift must also pass this many scaled MADs of the baseline runs
	SampleGap       float64 // seconds between samples beyond which the host was suspended or starved
}

// Default holds the thresholds ./dev timings uses.
var Default = Rules{
	BusyLoad: 0.75, LoadLag: 90, MaxLoad: 2.0, PeakFactor: 1.5, OwnLoad: 30, History: 20, MinHistory: 5,
	StragglerFactor: 2, StragglerMargin: 1, Drift: 0.2, DriftFloor: 2, Spread: 3, SampleGap: 30,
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
	ownPeak   bool   // contended only by its peak over the usual, and long enough for that to be its own load
}

// Runs groups rows into runs, oldest first, and classifies each as quiet or
// contended. Rows whose run row is missing are dropped.
func Runs(rows []Row, rules Rules) []*Run {
	return classify(group(rows), rules)
}

// group builds the runs rows hold, in no particular order.
func group(rows []Row) []*Run {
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
	return order
}

// classify sorts runs oldest first and marks the contended ones.
func classify(runs []*Run, rules Rules) []*Run {
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Time.Before(runs[j].Time) })
	for i, run := range runs {
		run.Contended, run.ownPeak = contention(runs, i, rules)
	}
	return runs
}

// PeakLoad is the highest load per CPU sampled while the lanes ran: the
// baseline sample, taken before them, is judged on its own.
func (r *Run) PeakLoad() float64 {
	peak := 0.0
	for _, s := range r.Samples {
		if !s.Baseline {
			peak = math.Max(peak, s.Load1)
		}
	}
	if r.CPUs == 0 {
		return peak
	}
	return peak / float64(r.CPUs)
}

// Quiet reports whether the run's timings can be trusted.
func (r *Run) Quiet() bool { return r.Contended == "" }

// comparable runs ran the same lanes on the same packages. History is per
// host by where it is kept, so the host name, which can change with the
// network, is not compared.
func (r *Run) comparable(o *Run) bool { return r.Lanes == o.Lanes && r.Packages == o.Packages }

// contention says why runs[i] is contended, from its own samples and the
// runs before it, and whether only its peak over the usual one says so, in a
// run long enough to have raised the load itself.
func contention(runs []*Run, i int, rules Rules) (string, bool) {
	run := runs[i]
	for j := 1; j < len(run.Samples); j++ {
		if gap := run.Samples[j].Time.Sub(run.Samples[j-1].Time).Seconds(); gap > rules.SampleGap {
			return fmt.Sprintf("samples %.0f s apart: host suspended or starved", gap), false
		}
	}
	for _, s := range run.Samples {
		if s.OtherRuns > 0 {
			return fmt.Sprintf("%d other gate run(s) on the host", s.OtherRuns), false
		}
		if s.Baseline && run.CPUs > 0 && s.Load1/float64(run.CPUs) >= rules.BusyLoad && !justAfterARun(runs, i, s.Load1, rules) {
			return fmt.Sprintf("host busy before the first lane: load %.1f on %d CPUs", s.Load1, run.CPUs), false
		}
	}
	peak := run.PeakLoad()
	if peak >= rules.MaxLoad {
		return fmt.Sprintf("load peaked at %.1f per CPU", peak), false
	}
	var peaks []float64
	for _, prior := range peakHistory(runs, i, rules.History) {
		peaks = append(peaks, prior.PeakLoad())
	}
	if len(peaks) >= rules.MinHistory && peak >= rules.BusyLoad && peak > rules.PeakFactor*median(peaks) {
		why := fmt.Sprintf("load peaked at %.1f per CPU, %.1f× the usual %.1f", peak, peak/median(peaks), median(peaks))
		return why, run.Seconds >= rules.OwnLoad
	}
	return "", false
}

// peakHistory is up to n passing runs before runs[i] comparable with it,
// newest first, that are quiet or contended only by their own peak (OwnLoad). A
// lasting rise in the suite's own load is therefore the usual peak once it
// is most of them.
func peakHistory(runs []*Run, i, n int) []*Run {
	var out []*Run
	for j := i - 1; j >= 0 && len(out) < n; j-- {
		if (runs[j].Quiet() || runs[j].ownPeak) && runs[j].Result == "pass" && runs[j].comparable(runs[i]) {
			out = append(out, runs[j])
		}
	}
	return out
}

// justAfterARun reports whether a busy start at load is the lagging load
// average of a run that ended within rules.LoadLag before runs[i], quiet or
// contended only by its own peak: one whose last sample was at least as
// loaded, so the load is decaying from it.
func justAfterARun(runs []*Run, i int, load float64, rules Rules) bool {
	start := runs[i].Time
	for j := i - 1; j >= 0; j-- {
		end := runs[j].Time.Add(time.Duration(runs[j].Seconds * float64(time.Second)))
		if gap := start.Sub(end).Seconds(); gap >= 0 && gap < rules.LoadLag {
			s := runs[j].Samples
			return (runs[j].Quiet() || runs[j].ownPeak) && len(s) > 0 && s[len(s)-1].Load1 >= load
		}
		if start.Sub(runs[j].Time).Seconds() > 24*3600 {
			return false
		}
	}
	return false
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
	values, ok := baselineValues(runs, i, key, rules)
	return median(values), ok
}

// baselineValues are key's values in the baseline runs, newest first.
func baselineValues(runs []*Run, i int, key string, rules Rules) ([]float64, bool) {
	var values []float64
	for _, prior := range history(runs, i, math.MaxInt) {
		if v, ok := prior.Measures[key]; ok {
			values = append(values, v)
			if len(values) == rules.History {
				break
			}
		}
	}
	return values, len(values) >= rules.MinHistory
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
	return compare(runs, i, rules, func(v float64, values []float64) bool {
		base := median(values)
		return v > math.Max(rules.StragglerFactor*base, base+rules.StragglerMargin)
	})
}

// Drift is runs[i]'s measurements that moved by rules.Drift or more, either
// way, from their baselines, and beyond their usual spread: more than
// rules.Spread scaled MADs from their median, which one outlier in the
// baseline cannot widen. A noisy measurement must move further to count.
func Drift(runs []*Run, i int, rules Rules) []Finding {
	return compare(runs, i, rules, func(v float64, values []float64) bool {
		base := median(values)
		moved := math.Abs(v - base)
		return math.Max(v, base) >= rules.DriftFloor && moved >= rules.Drift*base &&
			moved > rules.Spread*mad(values, base)
	})
}

// mad is the median absolute deviation from base, scaled to estimate a
// standard deviation.
func mad(values []float64, base float64) float64 {
	dev := make([]float64, len(values))
	for i, v := range values {
		dev[i] = math.Abs(v - base)
	}
	return 1.4826 * median(dev)
}

func compare(runs []*Run, i int, rules Rules, flagged func(v float64, values []float64) bool) []Finding {
	var out []Finding
	for key, v := range runs[i].Measures {
		if values, ok := baselineValues(runs, i, key, rules); ok && flagged(v, values) {
			out = append(out, Finding{Key: key, Seconds: v, Baseline: median(values)})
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
