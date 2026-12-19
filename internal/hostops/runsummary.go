package hostops

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

// RunSummary is what a run posts to its task's timeline before release: its
// last gate run's lanes, and its reviewer subagents' starts and returns.
// Problems say what could not be read.
type RunSummary struct {
	Gates     GateRun    `json:"gates"`
	Reviewers []Reviewer `json:"reviewers,omitempty"`
	Problems  []string   `json:"problems,omitempty"`
}

// GateRun is one gate run: when it started, and each lane's result and
// duration. Lanes run in parallel from the start.
type GateRun struct {
	Started time.Time  `json:"started,omitzero"`
	Lanes   []GateLane `json:"lanes,omitempty"`
}

// GateLane is one lane of a gate run.
type GateLane struct {
	Lane    string  `json:"lane"`
	Passed  bool    `json:"passed"`
	Seconds float64 `json:"seconds"`
}

// Reviewer is a reviewer subagent: when the session started it, and when
// its result came back, or zero while it had not.
type Reviewer struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Started  time.Time `json:"started"`
	Returned time.Time `json:"returned,omitzero"`
}

var (
	gateStarted = regexp.MustCompile(`(?m)^Run started: (\S+)\s*$`)
	gateLane    = regexp.MustCompile(`(?m)^- (PASS|FAIL) (\S+) \(([0-9.]+)s\)`)
)

// ParseGateSummary reads a gate run's summary.md: its start, and a PASS or
// FAIL line per lane with its seconds. A summary with neither is an error.
func ParseGateSummary(text string) (GateRun, error) {
	var g GateRun
	m := gateStarted.FindStringSubmatch(text)
	if m == nil {
		return g, errors.New("the gate summary has no run start")
	}
	started, err := time.Parse(time.RFC3339, m[1])
	if err != nil {
		return g, errors.New("the gate summary's run start is not a time: " + m[1])
	}
	g.Started = started.UTC()
	for _, l := range gateLane.FindAllStringSubmatch(text, -1) {
		secs, err := strconv.ParseFloat(l[3], 64)
		if err != nil {
			continue
		}
		g.Lanes = append(g.Lanes, GateLane{Lane: l[2], Passed: l[1] == "PASS", Seconds: secs})
	}
	if len(g.Lanes) == 0 {
		return GateRun{}, errors.New("the gate summary lists no lane")
	}
	return g, nil
}

// summaryOf is a run's summary from its gate run and reviewer subagents,
// with what could not be read.
func summaryOf(gates GateRun, gateErr error, reviewers []harness.Subagent, subErr error) *RunSummary {
	s := &RunSummary{Gates: gates}
	for _, err := range []error{gateErr, subErr} {
		if err != nil {
			s.Problems = append(s.Problems, strings.TrimSpace(err.Error()))
		}
	}
	for _, r := range reviewers {
		s.Reviewers = append(s.Reviewers, Reviewer{ID: r.ID, Name: r.Name, Started: r.Started.UTC(), Returned: r.Returned.UTC()})
	}
	return s
}
