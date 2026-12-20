package gate

import (
	"errors"
	"fmt"
	"math"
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

// MaxSeconds bounds every duration a summary or record gives, so a run's
// end is always a time.
const MaxSeconds = 7 * 24 * 60 * 60

// Summary is what a gate run's summary.md says: when the run started, each
// lane's result and duration and, when the summary states them, the run's
// measured elapsed seconds and its own result. Elapsed is nil and Result
// empty when the summary does not state them.
type Summary struct {
	Started time.Time     `json:"started,omitzero"`
	Lanes   []SummaryLane `json:"lanes,omitempty"`
	Elapsed *float64      `json:"elapsed,omitempty"`
	Result  string        `json:"result,omitempty"`
}

// SummaryLane is one lane of a gate run's summary.
type SummaryLane struct {
	Lane    string  `json:"lane"`
	Passed  bool    `json:"passed"`
	Seconds float64 `json:"seconds"`
}

// Resolved is a gate run as its summary settles it: each lane once, with
// its last line, in the order of first appearance; the run's seconds; and
// its result, Pass or Fail.
type Resolved struct {
	Lanes   []SummaryLane
	Seconds float64
	Result  string
}

var (
	summaryStarted = regexp.MustCompile(`(?m)^Run started: (\S+)\s*$`)
	summaryLane    = regexp.MustCompile(`(?m)^- (PASS|FAIL) (\S+) \(([0-9.]+)s\)`)
	summaryElapsed = regexp.MustCompile(`(?m)^Run elapsed: ?(.*?)\s*$`)
	summaryResult  = regexp.MustCompile(`(?m)^Run result: ?(.*?)\s*$`)
	decimalSeconds = regexp.MustCompile(`^[0-9]{1,15}(\.[0-9]{1,9})?s$`)
)

// ParseSummary reads a gate run's summary.md: its start, a PASS or FAIL
// line per lane with its seconds, and the optional `Run elapsed: <n>s` and
// `Run result: PASS|FAIL` lines, each at most once. A summary with no start
// or no lane, a lane whose seconds are not a number, or a run elapsed or
// result it cannot resolve (Resolve) is an error.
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
			return Summary{}, fmt.Errorf("the gate summary's lane %s has seconds %q, not a number", l[2], l[3])
		}
		g.Lanes = append(g.Lanes, SummaryLane{Lane: l[2], Passed: l[1] == "PASS", Seconds: secs})
	}
	if len(g.Lanes) == 0 {
		return Summary{}, errors.New("the gate summary lists no lane")
	}
	if g.Elapsed, err = parseElapsed(text); err != nil {
		return Summary{}, err
	}
	if g.Result, err = parseResult(text); err != nil {
		return Summary{}, err
	}
	if _, err := g.Resolve(); err != nil {
		return Summary{}, err
	}
	return g, nil
}

// once is the value of the summary line re matches, or ok false with none.
// A line stated twice is an error.
func once(text string, re *regexp.Regexp, name string) (string, bool, error) {
	all := re.FindAllStringSubmatch(text, -1)
	switch len(all) {
	case 0:
		return "", false, nil
	case 1:
		return all[0][1], true, nil
	}
	return "", false, fmt.Errorf("the gate summary states its %s %d times", name, len(all))
}

// parseElapsed is the summary's run elapsed, nil when it states none.
func parseElapsed(text string) (*float64, error) {
	v, ok, err := once(text, summaryElapsed, "run elapsed")
	if !ok || err != nil {
		return nil, err
	}
	if !decimalSeconds.MatchString(v) {
		return nil, fmt.Errorf("the gate summary's run elapsed %q is not decimal seconds, such as 12.3s", v)
	}
	secs, err := strconv.ParseFloat(v[:len(v)-1], 64)
	if err != nil {
		return nil, fmt.Errorf("the gate summary's run elapsed %q is not a number", v)
	}
	return &secs, nil
}

// parseResult is the summary's run result, Pass or Fail, or empty when it
// states none.
func parseResult(text string) (string, error) {
	v, ok, err := once(text, summaryResult, "run result")
	switch {
	case !ok || err != nil:
		return "", err
	case v == "PASS":
		return Pass, nil
	case v == "FAIL":
		return Fail, nil
	}
	return "", fmt.Errorf("the gate summary's run result %q is not PASS or FAIL", v)
}

// Resolve settles the run a summary describes. Each lane keeps its last
// line. The run's seconds are its elapsed seconds when the summary states
// them, else its longest lane's, as lanes run in parallel from the start.
// It fails when any lane failed or its result is Fail: a Pass result never
// hides a failed lane. It refuses seconds that are negative, not finite or
// over MaxSeconds, a result other than Pass, Fail or empty, and an elapsed
// time shorter than a lane: no such summary is a run.
func (s Summary) Resolve() (Resolved, error) {
	if s.Result != "" && s.Result != Pass && s.Result != Fail {
		return Resolved{}, fmt.Errorf("the run result %q is not %s or %s", s.Result, Pass, Fail)
	}
	out := Resolved{Lanes: lastPerLane(s.Lanes), Result: Pass}
	for _, l := range out.Lanes {
		if err := checkSeconds("lane "+l.Lane, l.Seconds); err != nil {
			return Resolved{}, err
		}
		out.Seconds = max(out.Seconds, l.Seconds)
		if !l.Passed {
			out.Result = Fail
		}
	}
	if s.Result == Fail {
		out.Result = Fail
	}
	if s.Elapsed == nil {
		return out, nil
	}
	if err := checkSeconds("run elapsed", *s.Elapsed); err != nil {
		return Resolved{}, err
	}
	if *s.Elapsed < out.Seconds {
		return Resolved{}, fmt.Errorf("the run elapsed %gs is shorter than its longest lane, %gs", *s.Elapsed, out.Seconds)
	}
	out.Seconds = *s.Elapsed
	return out, nil
}

// checkSeconds refuses seconds that are negative, not finite, or over
// MaxSeconds.
func checkSeconds(what string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > MaxSeconds {
		return fmt.Errorf("the %s seconds %g are not between 0 and %d", what, v, MaxSeconds)
	}
	return nil
}

// lastPerLane keeps each lane's last line in the summary, in the order of
// first appearance: a lane run again replaces its earlier result.
func lastPerLane(lanes []SummaryLane) []SummaryLane {
	at := map[string]int{}
	var out []SummaryLane
	for _, l := range lanes {
		if i, seen := at[l.Lane]; seen {
			out[i] = l
			continue
		}
		at[l.Lane] = len(out)
		out = append(out, l)
	}
	return out
}
