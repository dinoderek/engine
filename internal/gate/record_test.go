package gate

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

// sample is a valid record with a row of every kind.
func sample() Record {
	return Record{
		Run: Run{Run: "20261219T201500Z-4f2a", Repo: "o/r", Host: "mac", OS: "darwin", CPUs: 12, Commit: "c27abec", Branch: "feat/x",
			Lanes: "format,unit", Started: time.Date(2026, 12, 19, 20, 15, 0, 0, time.UTC), Seconds: 84.2, Result: Fail, Load1: 3.1,
			Top:    []Process{{PID: 7, Command: "go", CPU: 310.5}},
			Rules:  Rules{DriftPercent: ptr(20.0), HistoryRuns: ptr(20), Lanes: []string{"unit"}},
			Unread: []Unread{{Lane: "format", Path: "x.json", Reason: "no such file"}}, Writer: "0.27.0"},
		Lanes: []Lane{{Name: "format", Seconds: 0.4, Result: Pass, Level: LevelLane},
			{Name: "unit", Seconds: 80.1, Result: Fail, Level: LevelCoverage}},
		Packages: []Package{{Lane: "unit", Name: "internal/cli", Seconds: 41, Result: Fail}},
		Tests:    []Test{{Lane: "unit", Name: "internal/cli TestRun/sub", Seconds: 1.9, Result: Fail}},
		Coverage: []Coverage{{Lane: "unit", Scope: ScopeTotal, Unit: UnitStatements, Covered: 812, Total: 960},
			{Lane: "unit", Scope: ScopePackage, Name: "internal/cli", Unit: UnitStatements, Covered: 812, Total: 960}},
	}
}

// withKinds is r as Decode returns it: every row's kind and the format set.
func withKinds(r Record) Record {
	r.Run.Kind, r.Run.Format = KindRun, Format
	for i := range r.Lanes {
		r.Lanes[i].Kind = KindLane
	}
	for i := range r.Packages {
		r.Packages[i].Kind = KindPackage
	}
	for i := range r.Tests {
		r.Tests[i].Kind = KindTest
	}
	for i := range r.Coverage {
		r.Coverage[i].Kind = KindCoverage
	}
	return r
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	t.Parallel()
	data, err := Encode(sample())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 7 || !strings.HasPrefix(lines[0], `{"kind":"run","format":1,"run":"20261219T201500Z-4f2a"`) ||
		!strings.HasPrefix(lines[1], `{"kind":"lane"`) || !strings.HasPrefix(lines[6], `{"kind":"coverage"`) {
		t.Fatalf("encoded:\n%s", data)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := withKinds(sample()); !reflect.DeepEqual(got, want) {
		t.Errorf("decoded %+v\nwant %+v", got, want)
	}
	if err := Validate(sample()); err != nil {
		t.Errorf("validate: %v", err)
	}
}

func TestEncodeWritesAnEmptyTopList(t *testing.T) {
	t.Parallel()
	r := sample()
	r.Run.Top = nil
	data, err := Encode(r)
	if err != nil || !strings.Contains(string(data), `"top":[]`) {
		t.Errorf("err %v: %s", err, data)
	}
}

func TestDecodeRefusesAnUnknownFormat(t *testing.T) {
	t.Parallel()
	_, err := Decode([]byte(`{"kind":"run","format":2,"run":"x"}` + "\n"))
	var e *Error
	if !errors.Is(err, ErrUnknownFormat) || !errors.As(err, &e) || e.Line != 1 || e.Field != "format" {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(err.Error(), "format 2 is not one this engine reads (1)") {
		t.Errorf("message %q", err)
	}
}

func TestDecodeNamesTheLineAndField(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edit  func(lines []string) []string
		line  int
		field string
		why   string
	}{
		{"empty record", func([]string) []string { return nil }, 1, "", "empty record"},
		{"not JSON", set(3, `{"kind":`), 3, "", "not a JSON object"},
		{"first row not the run", func(l []string) []string { return l[1:] }, 1, "kind", `the first row is "lane"`},
		{"no format", replace(1, `"format":1,`, ""), 1, "format", "missing"},
		{"a second run row", func(l []string) []string { return append(l, l[0]) }, 8, "kind", "a second run row"},
		{"unknown kind", set(4, `{"kind":"suite"}`), 4, "kind", `"suite" is not a row kind`},
		{"unknown field", replace(2, `"seconds"`, `"secs"`), 2, "secs", "not a field of this row"},
		{"wrong type", replace(1, `"cpus":12`, `"cpus":"12"`), 1, "cpus", "want a JSON int"},
		{"bad time", replace(1, `"2026-12-19T20:15:00Z"`, `"yesterday"`), 1, "started", "not an RFC 3339 time"},
		{"no run id", replace(1, `"run":"20261219T201500Z-4f2a"`, `"run":""`), 1, "run", "missing"},
		{"no start", replace(1, `"started":"2026-12-19T20:15:00Z"`, `"started":"0001-01-01T00:00:00Z"`), 1, "started", "missing"},
		{"run result", replace(1, `"result":"fail"`, `"result":"red"`), 1, "result", `"red" is not one of pass, fail, skip`},
		{"negative load", replace(1, `"load1":3.1`, `"load1":-1`), 1, "load1", "negative"},
		{"bad rule", replace(1, `"drift_percent":20`, `"drift_percent":0`), 1, "rules", "drift_percent: must be a finite number above 0"},
		{"no repo", replace(1, `"repo":"o/r"`, `"repo":""`), 1, "repo", "missing"},
		{"no host", replace(1, `"host":"mac"`, `"host":""`), 1, "host", "missing"},
		{"no writer", replace(1, `"writer":"0.27.0"`, `"writer":""`), 1, "writer", "missing"},
		{"bad history", replace(1, `"history_runs":20`, `"history_runs":-2`), 1, "rules", "history_runs: must be above 0"},
		{"empty rule lane", replace(1, `"lanes":["unit"]`, `"lanes":[""]`), 1, "rules", "lanes: holds an empty lane name"},
		{"unread without reason", replace(1, `"reason":"no such file"`, `"reason":""`), 1, "unread", "missing"},
		{"top without command", replace(1, `"command":"go"`, `"command":""`), 1, "top", "missing"},
		{"lane set", replace(1, `"lanes":"format,unit"`, `"lanes":"unit"`), 1, "lanes", `the lane rows are "format,unit"`},
		{"lane name", replace(2, `"name":"format"`, `"name":""`), 2, "name", "missing"},
		{"lane level", replace(2, `"level":"lane"`, `"level":"tests"`), 2, "level", `the lane's rows make it "lane"`},
		{"unknown level", replace(3, `"level":"coverage"`, `"level":"all"`), 3, "level", "is not one of lane, tests, coverage"},
		{"repeated lane", set(3, `{"kind":"lane","name":"format","seconds":1,"result":"pass","level":"lane"}`), 3, "name", "repeats line 2"},
		{"package lane unknown", replace(4, `"lane":"unit"`, `"lane":"lint"`), 4, "lane", `no lane row is named "lint"`},
		{"package seconds", replace(4, `"seconds":41`, `"seconds":-41`), 4, "seconds", "negative"},
		{"repeated test", func(l []string) []string { return append(l, l[4]) }, 8, "name", "repeats line 5"},
		{"test result", replace(5, `"result":"fail"`, `"result":""`), 5, "result", `"" is not one of`},
		{"coverage scope", replace(6, `"scope":"total"`, `"scope":"repo"`), 6, "scope", `"repo" is not one of total, package, file`},
		{"coverage unit", replace(6, `"unit":"statements"`, `"unit":"bytes"`), 6, "unit", "is not one of statements, lines, branches"},
		{"named total", replace(6, `"name":""`, `"name":"x"`), 6, "name", "a total has no name"},
		{"unnamed package", replace(7, `"name":"internal/cli"`, `"name":""`), 7, "name", "missing"},
		{"covered over total", replace(7, `"covered":812`, `"covered":961`), 7, "covered", "961 is more than the total 960"},
		{"lane over the bound", replace(2, `"seconds":0.4`, `"seconds":604801`), 2, "seconds", "over 604800"},
		{"run shorter than a lane", replace(1, `"seconds":84.2`, `"seconds":80`), 1, "seconds", `80, shorter than lane "unit"'s 80.1`},
		{"pass hiding a failed lane", replace(1, `"result":"fail"`, `"result":"pass"`), 1, "result", `pass, but lane "unit" failed`},
	}
	data, err := Encode(sample())
	if err != nil {
		t.Fatal(err)
	}
	base := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			lines := tt.edit(append([]string(nil), base...))
			_, err := Decode([]byte(strings.Join(lines, "\n")))
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("err %v, want an *Error", err)
			}
			if e.Line != tt.line || e.Field != tt.field || !strings.Contains(e.Problem, tt.why) {
				t.Errorf("got line %d field %q: %q; want line %d field %q: %q", e.Line, e.Field, e.Problem, tt.line, tt.field, tt.why)
			}
			if prefix := "line "; !strings.HasPrefix(err.Error(), prefix) {
				t.Errorf("message %q", err)
			}
		})
	}
}

// A run longer than its lanes, failing though each lane passed, is valid:
// its own seconds and result are the whole run's.
func TestDecodeKeepsAnOuterFailureAndWallTime(t *testing.T) {
	t.Parallel()
	r := sample()
	r.Lanes[1].Result, r.Packages[0].Result, r.Run.Seconds = Pass, Pass, 120
	if err := Validate(r); err != nil {
		t.Errorf("a failed run of passing lanes, longer than them: %v", err)
	}
}

func TestLevelOf(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		tests, coverage int
		want            string
	}{{0, 0, LevelLane}, {3, 0, LevelTests}, {0, 2, LevelCoverage}, {3, 2, LevelCoverage}} {
		if got := LevelOf(tt.tests, tt.coverage); got != tt.want {
			t.Errorf("LevelOf(%d, %d) = %q, want %q", tt.tests, tt.coverage, got, tt.want)
		}
	}
}

// set replaces line n (from 1) with s.
func set(n int, s string) func([]string) []string {
	return func(l []string) []string {
		l[n-1] = s
		return l
	}
}

// replace swaps old for new in line n (from 1).
func replace(n int, old, new string) func([]string) []string {
	return func(l []string) []string {
		l[n-1] = strings.Replace(l[n-1], old, new, 1)
		return l
	}
}
