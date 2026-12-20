package gate

import (
	"cmp"
	"math"
	"slices"
)

// MaxDrift bounds the runs, lanes and packages a run's drift names, and
// MaxTestHints the tests it names as hints, so a judged run stays small.
const (
	MaxDrift     = 40
	MaxTestHints = 10
)

// Key names one measurement of a run: the run (kind run, no lane or name),
// a lane (its name), a package or a test (its lane and name).
type Key struct {
	Kind, Lane, Name string
}

// Measures are the seconds of a run's measurements that drift is judged
// on: the run, and each counted lane and its passing packages and tests.
// When the limits count only some lanes, the run's seconds are its longest
// counted lane's.
func Measures(rec Record, l Limits) map[Key]float64 {
	counted := func(lane string) bool { return len(l.Lanes) == 0 || slices.Contains(l.Lanes, lane) }
	out := map[Key]float64{}
	run, have := rec.Run.Seconds, len(l.Lanes) == 0
	if !have {
		run = 0
	}
	for _, ln := range rec.Lanes {
		if counted(ln.Name) && ln.Result == Pass {
			out[Key{Kind: KindLane, Name: ln.Name}] = ln.Seconds
			run, have = max(run, ln.Seconds), true
		}
	}
	if have {
		out[Key{Kind: KindRun}] = run
	}
	for _, p := range rec.Packages {
		if counted(p.Lane) && p.Result == Pass {
			out[Key{Kind: KindPackage, Lane: p.Lane, Name: p.Name}] = p.Seconds
		}
	}
	for _, t := range rec.Tests {
		if counted(t.Lane) && t.Result == Pass {
			out[Key{Kind: KindTest, Lane: t.Lane, Name: t.Name}] = t.Seconds
		}
	}
	return out
}

// Drift is a measurement that moved far from its baseline: the median of
// its seconds over Runs baseline runs. A test's drift is a hint.
type Drift struct {
	Kind     string  `json:"kind"`
	Lane     string  `json:"lane,omitempty"`
	Name     string  `json:"name,omitempty"`
	Seconds  float64 `json:"seconds"`
	Baseline float64 `json:"baseline"`
	Runs     int     `json:"runs"`
}

// Change is the fraction the measurement moved from its baseline.
func (d Drift) Change() float64 {
	if d.Baseline == 0 {
		return math.Inf(1)
	}
	return (d.Seconds - d.Baseline) / d.Baseline
}

// Drifts are the measurements of now that moved from their baselines,
// either way, by l.Drift or more and beyond l.Spread scaled MADs of their
// values in history, the baseline runs' measures, newest first. A
// measurement under l.DriftFloor seconds before and after never drifts, nor
// one fewer than l.MinHistory baseline runs measured. Tests are hints,
// named only when the run, a lane or a package drifted. Run, lanes,
// packages and tests come in that order, each furthest moved first, at most
// MaxDrift before the tests and MaxTestHints tests.
func Drifts(now map[Key]float64, history []map[Key]float64, l Limits) []Drift {
	var found, hints []Drift
	for key, v := range now {
		var values []float64
		for _, h := range history[:min(len(history), l.History)] {
			if b, ok := h[key]; ok {
				values = append(values, b)
			}
		}
		if len(values) < max(l.MinHistory, 1) {
			continue
		}
		base := median(values)
		moved := math.Abs(v - base)
		if math.Max(v, base) < l.DriftFloor || moved < l.Drift*base || moved <= l.Spread*mad(values, base) {
			continue
		}
		d := Drift{Kind: key.Kind, Lane: key.Lane, Name: key.Name, Seconds: v, Baseline: base, Runs: len(values)}
		if key.Kind == KindTest {
			hints = append(hints, d)
		} else {
			found = append(found, d)
		}
	}
	if len(found) == 0 {
		return nil
	}
	slices.SortFunc(found, byMove)
	slices.SortFunc(hints, byMove)
	return append(found[:min(len(found), MaxDrift)], hints[:min(len(hints), MaxTestHints)]...)
}

// kindOrder is where a kind's drift comes: run, lanes, packages, tests.
func kindOrder(kind string) int {
	return slices.Index([]string{KindRun, KindLane, KindPackage, KindTest}, kind)
}

// byMove orders drift by kind, then furthest moved, then lane and name.
func byMove(a, b Drift) int {
	return cmp.Or(cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind)),
		cmp.Compare(math.Abs(b.Change()), math.Abs(a.Change())),
		cmp.Compare(a.Lane, b.Lane), cmp.Compare(a.Name, b.Name))
}

// Judge is the run's judgement: its verdict and reasons from its load facts
// and neighbours, the number of baseline runs, and, for a quiet, passing
// run, its drift from history, its baseline runs' measures, newest first.
func Judge(rec Record, load Load, n Neighbours, history []map[Key]float64, l Limits) Judgement {
	verdict, reasons := Contention(rec.Run, load, n, l)
	j := Judgement{Verdict: verdict, Reasons: reasons, Baseline: len(history)}
	if verdict == Quiet && rec.Run.Result == Pass {
		j.Drift = Drifts(Measures(rec, l), history, l)
	}
	return j
}
