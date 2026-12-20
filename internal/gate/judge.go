package gate

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Verdicts of a run: its timings can be trusted (quiet), cannot (contended),
// or no load sample says how busy the host was as it started (unjudged).
// Only a quiet, passing run joins a baseline.
const (
	Quiet     = "quiet"
	Contended = "contended"
	Unjudged  = "unjudged"
)

const (
	// BaselineAge is how long before a run's start its baseline sample may
	// have been taken.
	BaselineAge = 90 * time.Second
	// MaxSampleGap is the longest the host's background samples inside a
	// run may be apart before the host was suspended or starved.
	MaxSampleGap = 100 * time.Second
	// SealAfter is how long after a run ended it is sealed.
	SealAfter = 5 * time.Minute
)

// Limits are the numbers a run is judged by: engine's defaults, with the
// rules its record carries applied.
type Limits struct {
	BusyLoad     float64       // load per CPU at the start that marks a run contended …
	LoadLag      time.Duration // … unless a quiet run at least as loaded ended less than this before: the 1-minute average lags
	Ceiling      float64       // peak load per CPU that marks a run contended, whatever its history
	PeakMultiple float64       // a peak above this multiple of the usual peak marks a run contended
	History      int           // baseline runs a measurement's baseline is the median of
	MinHistory   int           // fewer baseline runs than this give no usual peak and no drift
	Drift        float64       // a change of this fraction of the baseline, either way, is drift …
	DriftFloor   float64       // … of a measurement of at least this many seconds, before or after …
	Spread       float64       // … beyond this many scaled MADs of its baseline runs
	Lanes        []string      // the lanes counted; none counts every lane
}

// Defaults are the limits a run whose record sets no rules is judged by.
func Defaults() Limits {
	return Limits{BusyLoad: 0.75, LoadLag: 90 * time.Second, Ceiling: 2, PeakMultiple: 1.5, History: 20, MinHistory: 5,
		Drift: 0.2, DriftFloor: 2, Spread: 3}
}

// Limits are the defaults with each rule r sets applied.
func (r Rules) Limits() Limits {
	l := Defaults()
	if r.DriftPercent != nil {
		l.Drift = *r.DriftPercent / 100
	}
	if r.HistoryRuns != nil {
		l.History = *r.HistoryRuns
		l.MinHistory = min(l.MinHistory, l.History)
	}
	if r.LoadPerCPUCeiling != nil {
		l.Ceiling = *r.LoadPerCPUCeiling
	}
	if r.PeakMultiple != nil {
		l.PeakMultiple = *r.PeakMultiple
	}
	l.Lanes = slices.Clone(r.Lanes)
	return l
}

// LaneKey is the lane set a run's baseline runs share: its lanes, a
// comma-joined list, kept to the counted ones when counted names any. It
// is empty when the run ran no counted lane.
func LaneKey(lanes string, counted []string) string {
	if len(counted) == 0 {
		return lanes
	}
	var kept []string
	for _, l := range strings.Split(lanes, ",") {
		if slices.Contains(counted, l) {
			kept = append(kept, l)
		}
	}
	return LaneSet(kept)
}

// BaselineKey is the key a run's baseline runs share: its lane set by
// LaneKey and, for each of those lanes with package rows, the lane's
// package names. A run narrowed to some packages is compared only with
// runs of the same packages; a run with no package rows keys on its lane
// set alone. It is empty when the run ran no counted lane.
func BaselineKey(lanes string, packages []Package, counted []string) string {
	key := LaneKey(lanes, counted)
	if key == "" {
		return ""
	}
	kept := strings.Split(key, ",")
	byLane := map[string][]string{}
	for _, p := range packages {
		if slices.Contains(kept, p.Lane) {
			byLane[p.Lane] = append(byLane[p.Lane], p.Name)
		}
	}
	var b strings.Builder
	b.WriteString(key)
	for _, lane := range kept {
		names := byLane[lane]
		if len(names) == 0 {
			continue
		}
		slices.Sort(names)
		b.WriteString("\x00" + lane + "\x01" + strings.Join(slices.Compact(names), "\x01"))
	}
	return b.String()
}

// Sample is how busy the host was at At: its 1-minute load average, its CPU
// count and, on a busy host, its busiest processes.
type Sample struct {
	At    time.Time `json:"at"`
	Load1 float64   `json:"load1"`
	CPUs  int       `json:"cpus"`
	Top   []Process `json:"top,omitempty"`
}

// PerCPU is the sample's load per CPU, or its load when the CPU count is
// unknown.
func (s Sample) PerCPU() float64 {
	if s.CPUs <= 0 {
		return s.Load1
	}
	return s.Load1 / float64(s.CPUs)
}

// Load is a run's load facts, which sealing stores on the run: its baseline
// sample, the peak load per CPU, the longest gap between its background
// samples (from its baseline sample, when it has one, to its end), its end (the end sample, else the last background
// sample inside it), and the busiest processes of the most loaded sample
// that names any.
type Load struct {
	Baseline *Sample   `json:"baseline,omitempty"`
	Samples  int       `json:"samples"`
	Peak     float64   `json:"peak"`
	Gap      float64   `json:"gap"`
	End      *Sample   `json:"end,omitempty"`
	Busiest  []Process `json:"busiest,omitempty"`
}

// End is when the run ended: its lanes run in parallel from its start.
func End(r Run) time.Time {
	return r.Started.Add(time.Duration(r.Seconds * float64(time.Second)))
}

// LoadOf is the run's load facts from the host's background samples, oldest
// first, and the end sample its run row carries when it has a CPU count. A
// run built from a run summary has none, and is judged from background
// samples alone.
func LoadOf(r Run, samples []Sample) Load {
	start, end := r.Started, End(r)
	var load Load
	var inside []Sample
	for _, s := range samples {
		switch {
		case !s.At.After(start) && start.Sub(s.At) <= BaselineAge:
			load.Baseline = &s
		case s.At.After(start) && !s.At.After(end):
			inside = append(inside, s)
		}
	}
	load.Samples = len(inside)
	load.Gap = longestGap(load.Baseline, inside, end)
	if len(inside) > 0 {
		last := inside[len(inside)-1]
		load.End = &last
	}
	if r.CPUs > 0 {
		load.End = &Sample{At: end, Load1: r.Load1, CPUs: r.CPUs, Top: r.Top}
		inside = append(inside, *load.End)
	}
	busiest := -1.0
	for _, s := range inside {
		load.Peak = max(load.Peak, s.PerCPU())
	}
	if load.Baseline != nil {
		inside = append(inside, *load.Baseline)
	}
	for _, s := range inside {
		if len(s.Top) > 0 && s.PerCPU() > busiest {
			busiest, load.Busiest = s.PerCPU(), s.Top
		}
	}
	return load
}

// longestGap is the most seconds between the run's background samples
// inside it, oldest first. With a baseline sample, it spans from that
// sample to the run's end, so a run with few or no samples inside it, as
// on a suspended host, has a gap too.
func longestGap(baseline *Sample, inside []Sample, end time.Time) float64 {
	var times []time.Time
	if baseline != nil {
		times = append(times, baseline.At)
	}
	for _, s := range inside {
		times = append(times, s.At)
	}
	if baseline != nil {
		times = append(times, end)
	}
	gap := 0.0
	for i := 1; i < len(times); i++ {
		gap = max(gap, times[i].Sub(times[i-1]).Seconds())
	}
	return gap
}

// Ended is a quiet run on the host that ended at At, with its end load.
type Ended struct {
	At    time.Time
	Load1 float64
}

// Neighbours are what the host's other stored runs say about a run: how
// many overlap it, the quiet ones that ended before it started, and the
// peak loads of its baseline runs, newest first.
type Neighbours struct {
	Overlaps int
	Before   []Ended
	Peaks    []float64
}

// Contention is the run's verdict and its reasons: contended for each
// reason it has, else unjudged with no baseline sample, else quiet.
func Contention(r Run, load Load, n Neighbours, l Limits) (string, []string) {
	var reasons []string
	if n.Overlaps > 0 {
		reasons = append(reasons, overlapReason(n.Overlaps))
	}
	if load.Gap > MaxSampleGap.Seconds() {
		reasons = append(reasons, fmt.Sprintf("no load sample for %.0f s during the run: the host was suspended or starved", load.Gap))
	}
	if b := load.Baseline; b != nil && b.PerCPU() >= l.BusyLoad && !afterARun(r.Started, b.Load1, n.Before, l) {
		reasons = append(reasons, fmt.Sprintf("host busy at the start: load %.1f on %d CPUs", b.Load1, b.CPUs))
	}
	usual := median(n.Peaks)
	switch {
	case load.Peak >= l.Ceiling:
		reasons = append(reasons, fmt.Sprintf("load peaked at %.2f per CPU, at or above the ceiling %.2f", load.Peak, l.Ceiling))
	case len(n.Peaks) >= l.MinHistory && load.Peak >= l.BusyLoad && load.Peak > l.PeakMultiple*usual:
		reasons = append(reasons, fmt.Sprintf("load peaked at %.2f per CPU, %.1f× the usual %.2f", load.Peak, load.Peak/usual, usual))
	}
	switch {
	case len(reasons) > 0:
		return Contended, reasons
	case load.Baseline == nil:
		return Unjudged, []string{fmt.Sprintf("no load sample in the %.0f s before the start", BaselineAge.Seconds())}
	}
	return Quiet, nil
}

const overlapPrefix = "overlaps "

func overlapReason(n int) string {
	return fmt.Sprintf("%s%d other gate run(s) on the host", overlapPrefix, n)
}

// afterARun reports whether a busy start at load is the lagging load
// average of a quiet run that ended within l.LoadLag before start and was at
// least as loaded as it ended.
func afterARun(start time.Time, load float64, before []Ended, l Limits) bool {
	return slices.ContainsFunc(before, func(e Ended) bool {
		gap := start.Sub(e.At)
		return gap >= 0 && gap < l.LoadLag && e.Load1 >= load
	})
}

// Judgement is a run's verdict, its reasons, how many baseline runs it was
// compared with, and its drift.
type Judgement struct {
	Verdict  string   `json:"verdict"`
	Reasons  []string `json:"reasons,omitempty"`
	Baseline int      `json:"baseline_runs"`
	Drift    []Drift  `json:"drift,omitempty"`
}

// WithOverlaps is j once n other runs on the host overlap its run:
// contended, its overlap reason first, and no drift.
func (j Judgement) WithOverlaps(n int) Judgement {
	reasons := []string{overlapReason(n)}
	for _, r := range j.Reasons {
		if !strings.HasPrefix(r, overlapPrefix) && j.Verdict == Contended {
			reasons = append(reasons, r)
		}
	}
	return Judgement{Verdict: Contended, Reasons: reasons, Baseline: j.Baseline}
}

// median is the middle of values, or 0 for none.
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := slices.Clone(values)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// mad is the median absolute deviation of values from base, scaled to
// estimate a standard deviation.
func mad(values []float64, base float64) float64 {
	dev := make([]float64, len(values))
	for i, v := range values {
		dev[i] = math.Abs(v - base)
	}
	return 1.4826 * median(dev)
}
