package gate

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseSummary(t *testing.T) {
	t.Parallel()
	got, err := ParseSummary("# Quality gate results\n\nRun started: 2026-12-19T12:00:00Z\n\n" +
		"- PASS format (0.4s) — .test-ai-results/format.txt\n- FAIL unit (61.5s) — .test-ai-results/unit.txt\n\nOverall: FAIL\n")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Started.Equal(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)) ||
		!slices.Equal(got.Lanes, []SummaryLane{{"format", true, 0.4}, {"unit", false, 61.5}}) || got.Elapsed != nil || got.Result != "" {
		t.Errorf("summary %+v", got)
	}
}

// mixed is a summary of a mixed gate: lanes a and b in parallel, 8 s and
// 5 s, then lane c alone for 4 s; extra lines follow its lanes.
func mixed(extra ...string) string {
	return "Run started: 2026-12-19T12:00:00Z\n\n- PASS a (8.0s)\n- PASS b (5.0s)\n- PASS c (4.0s)\n" + strings.Join(extra, "")
}

// The run elapsed and result lines are optional: absent, they leave the
// summary as before; present, they are kept exactly, zero included.
func TestParseSummaryElapsedAndResult(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		text    string
		elapsed *float64
		result  string
	}{
		"legacy":          {mixed(), nil, ""},
		"elapsed":         {mixed("Run elapsed: 12.0s\n"), ptr(12.0), ""},
		"elapsed and cr":  {mixed("Run elapsed: 12.25s \r\n"), ptr(12.25), ""},
		"zero":            {"Run started: 2026-12-19T12:00:00Z\n- PASS a (0.0s)\nRun elapsed: 0s\nRun result: PASS\n", ptr(0.0), Pass},
		"failed outright": {mixed("Run elapsed: 12.0s\n", "Run result: FAIL\n"), ptr(12.0), Fail},
		"result first":    {"Run result: PASS\n" + mixed(), nil, Pass},
	} {
		got, err := ParseSummary(c.text)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !reflect.DeepEqual(got.Elapsed, c.elapsed) || got.Result != c.result {
			t.Errorf("%s: elapsed %v result %q, want %v %q", name, deref(got.Elapsed), got.Result, deref(c.elapsed), c.result)
		}
	}
}

func TestParseSummaryRefuses(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ text, says string }{
		"no start":             {"- PASS unit (1.0s)\n", "no run start"},
		"bad start":            {"Run started: yesterday\n- PASS unit (1.0s)\n", "not a time"},
		"no lane":              {"Run started: 2026-12-19T12:00:00Z\n", "no lane"},
		"empty file":           {"", "no run start"},
		"lane seconds":         {"Run started: 2026-12-19T12:00:00Z\n- FAIL unit (1.2.3s)\n", "not a number"},
		"lane seconds too big": {"Run started: 2026-12-19T12:00:00Z\n- PASS unit (" + strings.Repeat("9", 400) + "s)\n", "not a number"},
		"lane too long":        {"Run started: 2026-12-19T12:00:00Z\n- PASS unit (999999999s)\n", "lane unit seconds"},
		"elapsed twice":        {mixed("Run elapsed: 12.0s\n", "Run elapsed: 12.0s\n"), "run elapsed 2 times"},
		"result twice":         {mixed("Run result: PASS\n", "Run result: FAIL\n"), "run result 2 times"},
		"no unit":              {mixed("Run elapsed: 12\n"), "not decimal seconds"},
		"empty elapsed":        {mixed("Run elapsed:\n"), "not decimal seconds"},
		"negative":             {mixed("Run elapsed: -12s\n"), "not decimal seconds"},
		"exponent":             {mixed("Run elapsed: 1e2s\n"), "not decimal seconds"},
		"not a number":         {mixed("Run elapsed: NaNs\n"), "not decimal seconds"},
		"infinite":             {mixed("Run elapsed: Infs\n"), "not decimal seconds"},
		"unbounded digits":     {mixed("Run elapsed: " + strings.Repeat("9", 400) + "s\n"), "not decimal seconds"},
		"over the bound":       {mixed("Run elapsed: 999999999s\n"), "run elapsed seconds"},
		"shorter than a lane":  {mixed("Run elapsed: 7.9s\n"), "shorter than its longest lane"},
		"other result":         {mixed("Run result: MAYBE\n"), `"MAYBE" is not PASS or FAIL`},
		"lower-case result":    {mixed("Run result: pass\n"), "not PASS or FAIL"},
	} {
		_, err := ParseSummary(c.text)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
}

// Resolve gives a mixed gate its measured wall time when the summary has
// it, and its longest lane's otherwise; each lane keeps its last line, and
// any failed lane or a FAIL result fails the run.
func TestResolve(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	lanes := []SummaryLane{{"a", true, 8}, {"b", true, 5}, {"c", true, 4}}
	for name, c := range map[string]struct {
		s       Summary
		lanes   []SummaryLane
		seconds float64
		result  string
	}{
		"measured":         {Summary{Started: started, Lanes: lanes, Elapsed: ptr(12.0)}, lanes, 12, Pass},
		"legacy":           {Summary{Started: started, Lanes: lanes}, lanes, 8, Pass},
		"equal to a lane":  {Summary{Lanes: lanes, Elapsed: ptr(8.0)}, lanes, 8, Pass},
		"zero":             {Summary{Lanes: []SummaryLane{{"a", true, 0}}, Elapsed: ptr(0.0)}, []SummaryLane{{"a", true, 0}}, 0, Pass},
		"outer failure":    {Summary{Lanes: lanes, Elapsed: ptr(12.0), Result: Fail}, lanes, 12, Fail},
		"pass hides none":  {Summary{Lanes: []SummaryLane{{"a", false, 8}}, Result: Pass}, []SummaryLane{{"a", false, 8}}, 8, Fail},
		"lane failed":      {Summary{Lanes: []SummaryLane{{"a", true, 8}, {"b", false, 5}}}, []SummaryLane{{"a", true, 8}, {"b", false, 5}}, 8, Fail},
		"repeated passing": {Summary{Lanes: []SummaryLane{{"a", false, 9}, {"b", true, 5}, {"a", true, 3}}}, []SummaryLane{{"a", true, 3}, {"b", true, 5}}, 5, Pass},
		"repeated failing": {Summary{Lanes: []SummaryLane{{"a", true, 9}, {"a", false, 3}}, Elapsed: ptr(4.0)}, []SummaryLane{{"a", false, 3}}, 4, Fail},
	} {
		got, err := c.s.Resolve()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if want := (Resolved{Lanes: c.lanes, Seconds: c.seconds, Result: c.result}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

// Resolve refuses what no run can be, whatever the summary came from.
func TestResolveRefuses(t *testing.T) {
	t.Parallel()
	lanes := []SummaryLane{{"a", true, 8}}
	for name, c := range map[string]struct {
		s    Summary
		says string
	}{
		"skip result":       {Summary{Lanes: lanes, Result: Skip}, `"skip" is not pass or fail`},
		"shorter":           {Summary{Lanes: lanes, Elapsed: ptr(7.5)}, "shorter than its longest lane"},
		"shorter than last": {Summary{Lanes: []SummaryLane{{"a", true, 1}, {"a", true, 8}}, Elapsed: ptr(4.0)}, "shorter"},
		"negative":          {Summary{Lanes: lanes, Elapsed: ptr(-1.0)}, "run elapsed seconds"},
		"NaN":               {Summary{Lanes: lanes, Elapsed: ptr(math.NaN())}, "run elapsed seconds"},
		"infinite":          {Summary{Lanes: lanes, Elapsed: ptr(math.Inf(1))}, "run elapsed seconds"},
		"over the bound":    {Summary{Lanes: lanes, Elapsed: ptr(MaxSeconds + 1.0)}, "run elapsed seconds"},
		"lane NaN":          {Summary{Lanes: []SummaryLane{{"a", true, math.NaN()}}}, "lane a seconds"},
		"lane negative":     {Summary{Lanes: []SummaryLane{{"a", true, -2}}}, "lane a seconds"},
	} {
		_, err := c.s.Resolve()
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
}

// A summary without the optional fields encodes as before, so an older
// peer reads what it always read and ignores the rest; one with them keeps
// zero apart from absence across the wire.
func TestSummaryWire(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	legacy := Summary{Started: started, Lanes: []SummaryLane{{"a", true, 8}}}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"started":"2026-12-19T12:00:00Z","lanes":[{"lane":"a","passed":true,"seconds":8}]}`; string(data) != want {
		t.Errorf("a legacy summary encodes as %s, want %s", data, want)
	}
	for _, s := range []Summary{legacy, {Started: started, Lanes: legacy.Lanes, Elapsed: ptr(0.0), Result: Fail}} {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		var back Summary
		if err := json.Unmarshal(data, &back); err != nil || !reflect.DeepEqual(back, s) {
			t.Errorf("%s read back as %+v, %v", data, back, err)
		}
		var older struct {
			Started time.Time     `json:"started"`
			Lanes   []SummaryLane `json:"lanes"`
		}
		if err := json.Unmarshal(data, &older); err != nil || !reflect.DeepEqual(older.Lanes, s.Lanes) {
			t.Errorf("an older peer reads %s as %+v, %v", data, older, err)
		}
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}
