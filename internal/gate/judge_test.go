package gate

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// judgeStart is when every judged run of these tests starts.
func judgeStart() time.Time { return time.Date(2026, 12, 19, 20, 0, 0, 0, time.UTC) }

// judgedRun is a passing 300-second run on 4 CPUs that ended at load 0.4.
func judgedRun() Run {
	return Run{Run: "r", Repo: "o/r", Host: "mac", CPUs: 4, Lanes: "lint,unit", Started: judgeStart(), Seconds: 300, Result: Pass, Load1: 0.4}
}

// loadAt is a 4-CPU sample at offset seconds from the start.
func loadAt(offset, load float64) Sample {
	return Sample{At: judgeStart().Add(time.Duration(offset * float64(time.Second))), Load1: load, CPUs: 4}
}

// calm are a baseline 30 s before the start and samples every 60 s inside.
func calm() []Sample {
	return []Sample{loadAt(-30, 0.4), loadAt(60, 1), loadAt(120, 1), loadAt(180, 1), loadAt(240, 1)}
}

func TestContention(t *testing.T) {
	t.Parallel()
	usual := []float64{0.4, 0.5, 0.5, 0.5, 0.6}
	busy := append([]Sample{loadAt(-30, 4)}, calm()[1:]...)
	cases := []struct {
		name    string
		run     func(*Run)
		samples []Sample
		n       Neighbours
		rules   Rules
		want    string
		says    string
	}{
		{name: "quiet", samples: calm(), want: Quiet},
		{name: "no baseline sample", samples: []Sample{loadAt(-91, 0.4), loadAt(60, 1)}, want: Unjudged, says: "no load sample in the 90 s"},
		{name: "a baseline sample 90 s before", samples: append([]Sample{loadAt(-90, 0.4), loadAt(10, 1)}, calm()[1:]...), want: Quiet},
		{name: "an overlapping run", samples: calm(), n: Neighbours{Overlaps: 2}, want: Contended, says: "overlaps 2 other gate run(s)"},
		{name: "an overlap without a baseline sample", n: Neighbours{Overlaps: 1}, want: Contended, says: "overlaps 1"},
		{name: "samples over 100 s apart", samples: []Sample{loadAt(-30, 0.4), loadAt(60, 1), loadAt(161, 1), loadAt(240, 1)}, want: Contended, says: "no load sample for 101 s"},
		{name: "samples 100 s apart", samples: []Sample{loadAt(-30, 0.4), loadAt(60, 1), loadAt(160, 1), loadAt(240, 1)}, want: Quiet},
		{name: "no sample inside the run", samples: []Sample{loadAt(-30, 0.4)}, want: Contended, says: "no load sample for 330 s"},
		{name: "no sample in the run's last 101 s", samples: calm()[:4], want: Contended, says: "no load sample for 120 s"},
		{name: "no sample in the first 101 s after the baseline", samples: append([]Sample{loadAt(-41, 0.4)}, calm()[1:]...), want: Contended, says: "for 101 s"},
		{name: "a busy start", samples: busy, want: Contended, says: "host busy at the start: load 4.0 on 4 CPUs"},
		{name: "a busy start just after a quiet run as loaded", samples: busy,
			n: Neighbours{Before: []Ended{{At: judgeStart().Add(-30 * time.Second), Load1: 4.5}}}, want: Quiet},
		{name: "a busy start after a quiet run less loaded", samples: busy,
			n: Neighbours{Before: []Ended{{At: judgeStart().Add(-30 * time.Second), Load1: 3}}}, want: Contended, says: "host busy"},
		{name: "a busy start 90 s after a quiet run", samples: busy,
			n: Neighbours{Before: []Ended{{At: judgeStart().Add(-90 * time.Second), Load1: 5}}}, want: Contended, says: "host busy"},
		{name: "a peak at the ceiling", samples: calm(), run: func(r *Run) { r.Load1 = 8 }, want: Contended, says: "at or above the ceiling 2.00"},
		{name: "a background peak at the ceiling", samples: append(calm(), loadAt(299, 9)), want: Contended, says: "2.25 per CPU"},
		{name: "a ceiling from the record", samples: calm(), run: func(r *Run) { r.Load1 = 8 }, rules: Rules{LoadPerCPUCeiling: ptr(2.5)}, want: Quiet},
		{name: "a multiple of the usual peak", samples: calm(), run: func(r *Run) { r.Load1 = 3.6 }, n: Neighbours{Peaks: usual},
			want: Contended, says: "0.90 per CPU, 1.8× the usual 0.50"},
		{name: "a multiple from the record", samples: calm(), run: func(r *Run) { r.Load1 = 3.6 }, n: Neighbours{Peaks: usual},
			rules: Rules{PeakMultiple: ptr(2.0)}, want: Quiet},
		{name: "a high peak with too few baseline runs", samples: calm(), run: func(r *Run) { r.Load1 = 3.6 }, n: Neighbours{Peaks: usual[:4]}, want: Quiet},
		{name: "a run built from a summary is judged from background samples", samples: append(calm(), loadAt(299, 9)),
			run: func(r *Run) { r.CPUs, r.Load1 = 0, 0 }, want: Contended, says: "2.25 per CPU"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			run := judgedRun()
			if c.run != nil {
				c.run(&run)
			}
			got, reasons := Contention(run, LoadOf(run, c.samples), c.n, c.rules.Limits())
			if got != c.want || (c.says != "" && !strings.Contains(strings.Join(reasons, "; "), c.says)) {
				t.Errorf("got %s %q, want %s saying %q", got, reasons, c.want, c.says)
			}
			if got == Quiet && len(reasons) > 0 {
				t.Errorf("a quiet run has reasons %q", reasons)
			}
		})
	}
}

func TestLoadOf(t *testing.T) {
	t.Parallel()
	run := judgedRun()
	run.Top = []Process{{PID: 9, Command: "go", CPU: 300}}
	top := []Process{{PID: 7, Command: "make", CPU: 200}}
	samples := []Sample{loadAt(-200, 9), loadAt(-60, 0.2), loadAt(-20, 0.8), loadAt(0, 0.6), loadAt(50, 2),
		{At: judgeStart().Add(140 * time.Second), Load1: 6, CPUs: 4, Top: top}, loadAt(301, 9)}
	got := LoadOf(run, samples)
	want := Load{Baseline: ptr(loadAt(0, 0.6)), Samples: 2, Peak: 1.5, Gap: 160,
		End: &Sample{At: judgeStart().Add(300 * time.Second), Load1: 0.4, CPUs: 4, Top: run.Top}, Busiest: top}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("load:\n got %+v\nwant %+v", got, want)
	}
	run.CPUs = 0
	if got = LoadOf(run, samples); got.End == nil || !got.End.At.Equal(judgeStart().Add(140*time.Second)) || got.Peak != 1.5 {
		t.Errorf("with no end sample the end is the last sample inside the run: %+v", got)
	}
}

func TestRulesSetLimits(t *testing.T) {
	t.Parallel()
	if got := (Rules{}).Limits(); !reflect.DeepEqual(got, Defaults()) {
		t.Errorf("no rules: %+v, want the defaults %+v", got, Defaults())
	}
	got := Rules{DriftPercent: ptr(50.0), HistoryRuns: ptr(3), LoadPerCPUCeiling: ptr(4.0), PeakMultiple: ptr(3.0), Lanes: []string{"unit"}}.Limits()
	want := Defaults()
	want.Drift, want.History, want.MinHistory, want.Ceiling, want.PeakMultiple, want.Lanes = 0.5, 3, 3, 4, 3, []string{"unit"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("every rule:\n got %+v\nwant %+v", got, want)
	}
}

func TestLaneKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		lanes   string
		counted []string
		want    string
	}{
		{"lint,unit", nil, "lint,unit"},
		{"format,lint,unit", []string{"unit", "lint"}, "lint,unit"},
		{"format", []string{"unit"}, ""},
	} {
		if got := LaneKey(c.lanes, c.counted); got != c.want {
			t.Errorf("LaneKey(%q, %q) = %q, want %q", c.lanes, c.counted, got, c.want)
		}
	}
}

// Runs share a baseline key when they ran the same counted lanes on the
// same packages, in any order; uncounted lanes' packages and runs with no
// package rows key on their lanes alone.
func TestBaselineKey(t *testing.T) {
	t.Parallel()
	pkgs := func(rows ...string) []Package {
		var out []Package
		for i := 0; i < len(rows); i += 2 {
			out = append(out, Package{Kind: KindPackage, Lane: rows[i], Name: rows[i+1]})
		}
		return out
	}
	full := BaselineKey("lint,unit", pkgs("unit", "a", "unit", "b", "unit", "c"), nil)
	for _, c := range []struct {
		name     string
		lanes    string
		packages []Package
		counted  []string
		same     bool
	}{
		{"the same packages in another order", "lint,unit", pkgs("unit", "c", "unit", "a", "unit", "b"), nil, true},
		{"narrowed to some packages", "lint,unit", pkgs("unit", "a"), nil, false},
		{"no package rows", "lint,unit", nil, nil, false},
		{"one package in another lane", "lint,unit", pkgs("unit", "a", "unit", "b", "lint", "c"), nil, false},
	} {
		if got := BaselineKey(c.lanes, c.packages, c.counted) == full; got != c.same {
			t.Errorf("%s: same key as the full run %v, want %v", c.name, got, c.same)
		}
	}
	if got := BaselineKey("lint,unit", nil, nil); got != "lint,unit" {
		t.Errorf("no package rows: %q, want the lane set", got)
	}
	if a, b := BaselineKey("lint,unit", pkgs("unit", "a", "lint", "x"), []string{"unit"}), BaselineKey("format,unit", pkgs("unit", "a", "format", "y"), []string{"unit"}); a != b {
		t.Errorf("uncounted lanes' packages change the key: %q, %q", a, b)
	}
	if got := BaselineKey("format", pkgs("format", "a"), []string{"unit"}); got != "" {
		t.Errorf("no counted lane: %q, want empty", got)
	}
}

func TestWithOverlaps(t *testing.T) {
	t.Parallel()
	quiet := Judgement{Verdict: Quiet, Baseline: 6, Drift: []Drift{{Kind: KindRun, Seconds: 9, Baseline: 5, Runs: 6}}}
	want := Judgement{Verdict: Contended, Reasons: []string{"overlaps 1 other gate run(s) on the host"}, Baseline: 6}
	if got := quiet.WithOverlaps(1); !reflect.DeepEqual(got, want) {
		t.Errorf("a quiet run:\n got %+v\nwant %+v", got, want)
	}
	contended := Judgement{Verdict: Contended, Reasons: []string{"overlaps 1 other gate run(s) on the host", "host busy"}}
	if got := contended.WithOverlaps(2).Reasons; !reflect.DeepEqual(got, []string{"overlaps 2 other gate run(s) on the host", "host busy"}) {
		t.Errorf("a contended run's reasons: %q", got)
	}
	unjudged := Judgement{Verdict: Unjudged, Reasons: []string{"no load sample"}}
	if got := unjudged.WithOverlaps(1); got.Verdict != Contended || len(got.Reasons) != 1 {
		t.Errorf("an unjudged run: %+v", got)
	}
}
