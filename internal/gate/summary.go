package gate

import (
	"errors"
	"regexp"
	"strconv"
	"time"
)

// ResultsDir is the folder, at a worktree's root, where a gate run writes
// its results, and SummaryFile the run's summary in it.
const (
	ResultsDir  = ".test-ai-results"
	SummaryFile = "summary.md"
)

// Summary is what a gate run's summary.md says: when the run started, and
// each lane's result and duration. Lanes run in parallel from the start.
type Summary struct {
	Started time.Time     `json:"started,omitzero"`
	Lanes   []SummaryLane `json:"lanes,omitempty"`
}

// SummaryLane is one lane of a gate run's summary.
type SummaryLane struct {
	Lane    string  `json:"lane"`
	Passed  bool    `json:"passed"`
	Seconds float64 `json:"seconds"`
}

var (
	summaryStarted = regexp.MustCompile(`(?m)^Run started: (\S+)\s*$`)
	summaryLane    = regexp.MustCompile(`(?m)^- (PASS|FAIL) (\S+) \(([0-9.]+)s\)`)
)

// ParseSummary reads a gate run's summary.md: its start, and a PASS or
// FAIL line per lane with its seconds. A summary with neither is an error.
func ParseSummary(text string) (Summary, error) {
	var g Summary
	m := summaryStarted.FindStringSubmatch(text)
	if m == nil {
		return g, errors.New("the gate summary has no run start")
	}
	started, err := time.Parse(time.RFC3339, m[1])
	if err != nil {
		return g, errors.New("the gate summary's run start is not a time: " + m[1])
	}
	g.Started = started.UTC()
	for _, l := range summaryLane.FindAllStringSubmatch(text, -1) {
		secs, err := strconv.ParseFloat(l[3], 64)
		if err != nil {
			continue
		}
		g.Lanes = append(g.Lanes, SummaryLane{Lane: l[2], Passed: l[1] == "PASS", Seconds: secs})
	}
	if len(g.Lanes) == 0 {
		return Summary{}, errors.New("the gate summary lists no lane")
	}
	return g, nil
}
