// Package gate is the gate record: one file per gate run, in engine's own
// format, written only by engine. It holds the record's rows, their
// encoding and decoding, and their validation. It imports no first-party
// code.
package gate

import (
	"bytes"
	"encoding/json"
	"time"
)

// Format is the record format this engine writes. Decode refuses any other.
const Format = 1

// MaxSize is the largest encoded record the server takes, in bytes.
const MaxSize = 8 << 20

// Row kinds, the first field of every row.
const (
	KindRun      = "run"
	KindLane     = "lane"
	KindPackage  = "package"
	KindTest     = "test"
	KindCoverage = "coverage"
)

// Results of a run, lane, package or test.
const (
	Pass = "pass"
	Fail = "fail"
	Skip = "skip"
)

// Levels a lane reaches: its result only, its tests, or its coverage too.
const (
	LevelLane     = "lane"
	LevelTests    = "tests"
	LevelCoverage = "coverage"
)

// Scopes of a coverage row.
const (
	ScopeTotal   = "total"
	ScopePackage = "package"
	ScopeFile    = "file"
)

// Units of a coverage row.
const (
	UnitStatements = "statements"
	UnitLines      = "lines"
	UnitBranches   = "branches"
)

// Record is one gate run: its run row, then a row per lane, package, test
// and coverage measurement.
type Record struct {
	Run      Run
	Lanes    []Lane
	Packages []Package
	Tests    []Test
	Coverage []Coverage
}

// Run is the record's first row: the run's identity, where and on what it
// ran, its outcome, the host's load as it ended, the repo's judging rules,
// and each declared report that could not be read.
type Run struct {
	Kind    string    `json:"kind"`
	Format  int       `json:"format"`
	Run     string    `json:"run"`
	Repo    string    `json:"repo"`
	Host    string    `json:"host"`
	OS      string    `json:"os"`
	CPUs    int       `json:"cpus"`
	Commit  string    `json:"commit"`
	Branch  string    `json:"branch"`
	Dirty   bool      `json:"dirty"`
	Lanes   string    `json:"lanes"`
	Started time.Time `json:"started"`
	Seconds float64   `json:"seconds"`
	Result  string    `json:"result"`
	Load1   float64   `json:"load1"`
	Top     []Process `json:"top"`
	Rules   Rules     `json:"rules"`
	Unread  []Unread  `json:"unread,omitempty"`
	Writer  string    `json:"writer"`
}

// Process is one of the busiest processes on the host as the run ended.
type Process struct {
	PID     int     `json:"pid"`
	Command string  `json:"command"`
	CPU     float64 `json:"cpu"`
}

// Rules are the judging rules a repo sets in engine.toml; an unset rule
// takes engine's default when the run is judged.
type Rules struct {
	DriftPercent      *float64 `json:"drift_percent,omitempty"`
	HistoryRuns       *int     `json:"history_runs,omitempty"`
	LoadPerCPUCeiling *float64 `json:"load_per_cpu_ceiling,omitempty"`
	PeakMultiple      *float64 `json:"peak_multiple,omitempty"`
	Lanes             []string `json:"lanes,omitempty"`
}

// Unread is a declared report the record could not use, and why.
type Unread struct {
	Lane   string `json:"lane"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Lane is one lane of the run.
type Lane struct {
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Result  string  `json:"result"`
	Level   string  `json:"level"`
}

// Package is one package a lane's tests ran.
type Package struct {
	Kind    string  `json:"kind"`
	Lane    string  `json:"lane"`
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Result  string  `json:"result"`
}

// Test is one test or subtest a lane ran, named "<package> <Test/sub>".
type Test struct {
	Kind    string  `json:"kind"`
	Lane    string  `json:"lane"`
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Result  string  `json:"result"`
}

// Coverage is one coverage measurement of a lane: the total (with no
// name), a package or a file.
type Coverage struct {
	Kind    string `json:"kind"`
	Lane    string `json:"lane"`
	Scope   string `json:"scope"`
	Name    string `json:"name"`
	Unit    string `json:"unit"`
	Covered int    `json:"covered"`
	Total   int    `json:"total"`
}

// LevelOf is the level a lane reaches from the rows it has: coverage when it
// has coverage rows, else tests when it has test rows, else lane.
func LevelOf(tests, coverage int) string {
	switch {
	case coverage > 0:
		return LevelCoverage
	case tests > 0:
		return LevelTests
	default:
		return LevelLane
	}
}

// Encode writes the record as JSON lines: the run row, then lanes,
// packages, tests and coverage, each row's kind and the run's format set.
// It does not validate; Validate does.
func Encode(r Record) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	r.Run.Kind, r.Run.Format = KindRun, Format
	if r.Run.Top == nil {
		r.Run.Top = []Process{}
	}
	rows := []any{r.Run}
	for _, l := range r.Lanes {
		l.Kind = KindLane
		rows = append(rows, l)
	}
	for _, p := range r.Packages {
		p.Kind = KindPackage
		rows = append(rows, p)
	}
	for _, t := range r.Tests {
		t.Kind = KindTest
		rows = append(rows, t)
	}
	for _, c := range r.Coverage {
		c.Kind = KindCoverage
		rows = append(rows, c)
	}
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}
