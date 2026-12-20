package gate

import (
	"encoding/json"
	"reflect"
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
	want.Drift, want.History, want.Lanes = 0.5, 3, []string{"unit"}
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

func TestRetiredFields(t *testing.T) {
	t.Parallel()
	rec := sample()
	rec.Run.Rules = Rules{LoadPerCPUCeiling: ptr(9.0), PeakMultiple: ptr(7.0)}
	data, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil || !reflect.DeepEqual(got.Run.Rules.Limits(), Defaults()) {
		t.Fatalf("%+v %v", got, err)
	}
	var j Judgement
	if err := json.Unmarshal([]byte(`{"verdict":"quiet","reasons":["legacy"],"baseline_runs":6,"drift":[{"kind":"run"}]}`), &j); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(j)
	if err != nil || string(b) != `{"baseline_runs":6,"drift":[{"kind":"run","seconds":0,"baseline":0,"runs":0}]}` {
		t.Errorf("%s %v", b, err)
	}
}
