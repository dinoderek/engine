package timings

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// runRows builds one run on host h with lanes "unit", 4 CPUs, its wall time
// as "run" and test TestX taking testSecs, and the samples given.
func runRows(n int, wall, testSecs float64, samples ...Row) []Row {
	id := fmt.Sprintf("r%02d", n)
	at := t0.Add(time.Duration(n) * time.Hour)
	rows := []Row{
		{Kind: KindRun, Run: id, Time: at, Seconds: wall, Host: "h", CPUs: 4, Lanes: "unit", Set: "full", Result: "pass"},
		{Kind: KindLane, Run: id, Name: "unit", Seconds: wall},
		{Kind: KindTest, Run: id, Name: "m TestX", Seconds: testSecs},
	}
	if len(samples) == 0 {
		samples = []Row{{Baseline: true, Load1: 1}, {Load1: 4}}
	}
	for _, s := range samples {
		s.Kind, s.Run, s.Time = KindSample, id, at
		rows = append(rows, s)
	}
	return rows
}

func quietHistory(n int) []Row {
	var rows []Row
	for i := range n {
		rows = append(rows, runRows(i, 10, 1)...)
	}
	return rows
}

func TestContention(t *testing.T) {
	var base []Row // quiet runs peaking at 0.5 per CPU
	for n := range 5 {
		base = append(base, runRows(n, 10, 1, Row{Baseline: true, Load1: 1}, Row{Load1: 2})...)
	}
	cases := map[string]struct {
		samples []Row
		want    string
	}{
		"quiet":             {[]Row{{Baseline: true, Load1: 1}, {Load1: 3}}, ""},
		"other gate run":    {[]Row{{Baseline: true, Load1: 1}, {OtherRuns: 2}}, "2 other gate run(s)"},
		"busy before":       {[]Row{{Baseline: true, Load1: 4}}, "host busy before the first lane: load 4.0 on 4 CPUs"},
		"over the ceiling":  {[]Row{{Baseline: true}, {Load1: 12}}, "load peaked at 3.0 per CPU"},
		"over usual peak":   {[]Row{{Baseline: true}, {Load1: 7}}, "× the usual 0.5"},
		"high, not unusual": {[]Row{{Baseline: true}, {Load1: 3}}, ""},
	}
	for name, c := range cases {
		runs := Runs(append(append([]Row(nil), base...), runRows(9, 10, 1, c.samples...)...), Default)
		got := runs[len(runs)-1].Contended
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: Contended = %q, want %q", name, got, c.want)
		}
	}
	// Without history the usual peak is unknown: only the ceiling applies. It
	// sits above the 2.5 per CPU a full parallel run reaches by itself.
	for load, want := range map[float64]string{7: "", 10: "", 12: "load peaked at 3.0 per CPU"} {
		got := Runs(runRows(0, 10, 1, Row{Baseline: true}, Row{Load1: load}), Default)[0].Contended
		if got != want {
			t.Errorf("first run peaking at %.2f per CPU: Contended = %q, want %q", load/4, got, want)
		}
	}
}

func TestRunsDropsOrphansAndSortsByTime(t *testing.T) {
	rows := append(runRows(2, 10, 1), runRows(1, 10, 1)...)
	rows = append(rows, Row{Kind: KindTest, Run: "gone", Name: "m TestY"})
	runs := Runs(rows, Default)
	if len(runs) != 2 || runs[0].Run != "r01" || runs[1].Measures["test m TestX"] != 1 {
		t.Errorf("runs = %+v", runs)
	}
	if (&Run{Samples: []Row{{Load1: 3}}}).PeakLoad() != 3 {
		t.Error("PeakLoad without CPUs is the raw load")
	}
	// A busy start is judged on its own, never as the run's peak.
	if got := (&Run{Row: Row{CPUs: 4}, Samples: []Row{{Baseline: true, Load1: 8}, {Load1: 2}}}).PeakLoad(); got != 0.5 {
		t.Errorf("PeakLoad counted the baseline sample: %v", got)
	}
}

func TestStragglersAndDrift(t *testing.T) {
	rows := quietHistory(5)
	// A contended run with huge times must not move the baseline.
	rows = append(rows, runRows(5, 100, 100, Row{Baseline: true, Load1: 8})...)
	rows = append(rows, runRows(6, 30, 1.1)...)
	runs := Runs(rows, Default)
	last := len(runs) - 1
	if base, ok := Baseline(runs, last, "run", Default); !ok || base != 10 {
		t.Errorf("Baseline = %v, %v", base, ok)
	}
	st := Stragglers(runs, last, Default)
	if len(st) != 2 || st[0].Key != "lane unit" || st[1].Key != "run" {
		t.Errorf("Stragglers = %v", st)
	}
	dr := Drift(runs, last, Default)
	if len(dr) != 2 { // TestX moved 10%: under the threshold
		t.Errorf("Drift = %v", dr)
	}
	if !strings.Contains(dr[0].String(), "+200%") {
		t.Errorf("finding = %s", dr[0])
	}

	faster := Runs(append(quietHistory(5), runRows(6, 7, 0.1)...), Default)
	dr = Drift(faster, len(faster)-1, Default)
	if len(dr) != 2 || dr[0].Change() >= 0 { // faster counts too; TestX is under the floor
		t.Errorf("faster Drift = %v", dr)
	}
	tiny := Runs(append(quietHistory(5), runRows(6, 10, 0.4)...), Default)
	if got := Drift(tiny, len(tiny)-1, Rules{MinHistory: 5, History: 20, Drift: 0.2, DriftFloor: 1.5}); len(got) != 0 {
		t.Errorf("under the floor before and after: %v", got)
	}

	// Failed runs are another workload: they never move a baseline.
	withFailures := quietHistory(5)
	for n := 5; n < 15; n++ {
		failed := runRows(n, 2, 1)
		failed[0].Result = "fail"
		withFailures = append(withFailures, failed...)
	}
	runs = Runs(append(withFailures, runRows(15, 10, 1)...), Default)
	if base, ok := Baseline(runs, len(runs)-1, "run", Default); !ok || base != 10 {
		t.Errorf("Baseline with failed runs = %v, %v", base, ok)
	}

	few := Runs(quietHistory(4), Default)
	if got := Stragglers(few, 3, Default); len(got) != 0 {
		t.Errorf("too little history gave %v", got)
	}
	if (Finding{Seconds: 1}).Change() <= 1e9 {
		t.Error("a zero baseline is an infinite change")
	}
	if median(nil) != 0 || median([]float64{3, 1}) != 2 {
		t.Error("median")
	}
}

func TestDriftNeedsToLeaveTheUsualSpread(t *testing.T) {
	var rows []Row
	for n, wall := range []float64{10, 12, 8, 11, 9} {
		rows = append(rows, runRows(n, wall, 1)...)
	}
	// Median 10, scaled MAD 1.48: 12.5 is 25% up but inside 3 MADs; 15 is
	// beyond them.
	for wall, want := range map[float64]int{12.5: 0, 15: 2} {
		runs := Runs(append(append([]Row(nil), rows...), runRows(5, wall, 1)...), Default)
		if got := Drift(runs, 5, Default); len(got) != want {
			t.Errorf("wall %v: Drift = %v, want %d findings", wall, got, want)
		}
	}
}

func TestOneSlowBaselineRunDoesNotMaskDrift(t *testing.T) {
	var rows []Row
	for n, wall := range []float64{340, 342, 338, 341, 430} {
		rows = append(rows, runRows(n, wall, 1)...)
	}
	runs := Runs(append(rows, runRows(5, 420, 1)...), Default)
	if got := Drift(runs, 5, Default); len(got) != 2 {
		t.Errorf("a +23%% move below one outlier: Drift = %v", got)
	}
}

func TestASampleGapMeansTheHostSlept(t *testing.T) {
	run := runRows(0, 600, 1, Row{Baseline: true}, Row{}, Row{})
	run[len(run)-1].Time = run[len(run)-2].Time.Add(5 * time.Minute)
	if got := Runs(run, Default)[0].Contended; !strings.Contains(got, "300 s apart") {
		t.Errorf("Contended = %q", got)
	}
}

func TestABusyStartJustAfterARunIsTheRunsOwnTail(t *testing.T) {
	prev := runRows(0, 60, 1)
	busy := runRows(1, 10, 1, Row{Baseline: true, Load1: 4})
	// r01 starts an hour after r00 started; r00 ran 3570 s, ending 30 s before.
	prev[0].Seconds = 3570
	runs := Runs(append(prev, busy...), Default)
	if !runs[1].Quiet() {
		t.Errorf("busy start 30 s after a run: %q", runs[1].Contended)
	}
	for name, prev := range map[string][]Row{
		"long after a run":      runRows(0, 60, 1),
		"after a contended run": runRows(0, 3570, 1, Row{Baseline: true, Load1: 4}, Row{Load1: 4}),
		"after a lighter run":   runRows(0, 3570, 1, Row{Baseline: true, Load1: 1}, Row{Load1: 2}),
	} {
		if runs := Runs(append(prev, busy...), Default); runs[1].Quiet() {
			t.Errorf("busy start %s was quiet", name)
		}
	}
}

// A lasting rise in the suite's own load reads as contended only until it is
// most of the history: runs long enough to raise the load themselves and
// contended by their peak alone count toward the usual peak, and a busy start
// just after one is its tail. Other contention never does.
func TestARiseInTheSuitesOwnLoadBecomesTheUsualPeak(t *testing.T) {
	t.Parallel()
	var serial []Row // quiet runs peaking at 0.5 per CPU
	for n := range 5 {
		serial = append(serial, runRows(n, 10, 1, Row{Baseline: true, Load1: 1}, Row{Load1: 2})...)
	}
	// Then the suite peaks at 1.75 per CPU, alone or beside other gates.
	risen := func(wall float64, other int) []Row {
		rows := append([]Row(nil), serial...)
		for n := 5; n < 12; n++ {
			rows = append(rows, runRows(n, wall, 1, Row{Baseline: true, Load1: 1}, Row{Load1: 7, OtherRuns: other})...)
		}
		return append(rows, runRows(12, wall, 1, Row{Baseline: true, Load1: 1}, Row{Load1: 7})...)
	}
	runs := Runs(risen(40, 0), Default)
	for i := 5; i <= 12; i++ {
		if want := i >= 11; runs[i].Quiet() != want {
			t.Errorf("run %d: quiet %v, want %v (%q)", i, runs[i].Quiet(), want, runs[i].Contended)
		}
	}
	// Runs beside other gates, or too short to raise the 1-minute average
	// themselves, never move it.
	for name, rows := range map[string][]Row{"beside other gates": risen(40, 1), "short": risen(10, 0)} {
		if got := Runs(rows, Default)[12].Contended; !strings.Contains(got, "× the usual 0.5") {
			t.Errorf("after runs %s: Contended = %q", name, got)
		}
	}
	// A busy start 30 s after a run contended only by its own peak is that
	// run's tail; after one contended by other gates, it is not.
	for name, c := range map[string]struct {
		peak  Row
		quiet bool
	}{"its own peak": {Row{Load1: 7}, true}, "other gates": {Row{Load1: 7, OtherRuns: 1}, false}} {
		prev := runRows(5, 3570, 1, Row{Baseline: true, Load1: 1}, c.peak)
		busy := runRows(6, 10, 1, Row{Baseline: true, Load1: 4}, Row{Load1: 2})
		runs := Runs(append(append(append([]Row(nil), serial...), prev...), busy...), Default)
		if runs[6].Quiet() != c.quiet {
			t.Errorf("busy start after a run contended by %s: quiet %v, want %v (%q)", name, runs[6].Quiet(), c.quiet, runs[6].Contended)
		}
	}
}

func TestMatch(t *testing.T) {
	rows := runRows(0, 10, 1)
	rows = append(rows, Row{Kind: KindTest, Run: "r00", Name: "n TestX"}, Row{Kind: KindPackage, Run: "r00", Name: "m"})
	runs := Runs(rows, Default)
	for name, want := range map[string]string{
		"run": "run", "unit": "lane unit", "m": "package m", "test m TestX": "test m TestX",
		"TestX": "test m TestX,test n TestX", "TestZ": "",
	} {
		if got := strings.Join(Match(runs, name), ","); got != want {
			t.Errorf("Match(%q) = %q, want %q", name, got, want)
		}
	}
}

// A run narrowed to some packages is another workload: it never enters the
// baseline of a run of every package, nor of one narrowed to others.
func TestNarrowedRunsCompareOnlyWithTheirPackages(t *testing.T) {
	narrowed := func(n int, wall float64, packages string) []Row {
		rows := runRows(n, wall, 1)
		rows[0].Set, rows[0].Packages = "diff", packages
		return rows
	}
	var rows []Row
	for n := range 3 {
		rows = append(rows, runRows(n, 10, 1)...)
	}
	rows = append(rows, narrowed(3, 2, "./a")...)
	rows = append(rows, narrowed(4, 3, "./b")...)
	rows = append(rows, runRows(5, 10, 1)...)
	rows = append(rows, narrowed(6, 2, "./a")...)
	runs := Runs(rows, Default)
	ids := func(rs []*Run) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Run)
		}
		return strings.Join(out, ",")
	}
	if got := ids(history(runs, 5, 10)); got != "r02,r01,r00" {
		t.Errorf("a full run's history: %s", got)
	}
	if got := ids(history(runs, 6, 10)); got != "r03" {
		t.Errorf("a run narrowed to ./a: %s", got)
	}
}
