package gate

import (
	"math"
	"slices"
	"strings"
	"time"
)

const (
	// BaselineAge is how long before a run's start its baseline sample may
	// have been taken.
	BaselineAge = 90 * time.Second
	// SealAfter is how long after a run ended it is sealed.
	SealAfter = 5 * time.Minute
)

// Limits are the numbers a run is judged by: engine's defaults, with the
// rules its record carries applied.
type Limits struct {
	History    int      // maximum number of baseline runs
	MinHistory int      // fewer baseline runs than this give no drift
	Drift      float64  // a change of this fraction of the baseline, either way, is drift …
	DriftFloor float64  // … of a measurement of at least this many seconds, before or after …
	Spread     float64  // … beyond this many scaled MADs of its baseline runs
	Lanes      []string // the lanes counted; none counts every lane
}

// Defaults are the limits a run whose record sets no rules is judged by.
func Defaults() Limits {
	return Limits{History: 20, MinHistory: 5,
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

// End is when the run ended: its start plus its seconds, the measured wall
// time, or its longest lane where the summary measured none.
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

// Judgement records how many runs supplied the baseline and what drifted.
type Judgement struct {
	Baseline int     `json:"baseline_runs"`
	Drift    []Drift `json:"drift,omitempty"`
}

const baselineQuantile = 0.25

// quantile interpolates between adjacent sorted measurements.
func quantile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := slices.Clone(values)
	slices.Sort(s)
	pos := float64(len(s)-1) * q
	i := int(pos)
	return s[i] + (pos-float64(i))*(s[int(math.Ceil(pos))]-s[i])
}

// mad is the median absolute deviation of values from base, scaled to
// estimate a standard deviation.
func mad(values []float64, base float64) float64 {
	dev := make([]float64, len(values))
	for i, v := range values {
		dev[i] = math.Abs(v - base)
	}
	return 1.4826 * quantile(dev, 0.5)
}
