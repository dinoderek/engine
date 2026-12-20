package timings

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

var t0 = time.Date(2026, 12, 19, 20, 15, 0, 0, time.UTC)

func ptr(f float64) *float64 { return &f }

func text(t *testing.T, rep control.GateReport, opts options, source string) string {
	t.Helper()
	var b bytes.Buffer
	if err := render(&b, Reply{GateReport: &rep, DefaultBranchSource: source}, opts); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func want(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
	}
}

// The runs view prints a run a line: a sealed and a provisional run, an
// unknown load beside a known one, a warming-up baseline, a lane's missing
// detail, drift and a run with no task.
func TestRenderRuns(t *testing.T) {
	t.Parallel()
	rep := control.GateReport{Repo: "r1", View: control.ReportRuns, Limit: 20, Window: 2, Host: "mac", Runs: []control.ReportRun{
		{Started: t0.Add(time.Hour), Run: "run-b", Host: "mac", Task: "t7", Result: gate.Pass, Seconds: 15, Arrival: control.ArrivalSubmitted,
			Lanes: []control.ReportLane{{Name: "lint", Level: gate.LevelLane, Result: gate.Pass, Seconds: 3.1},
				{Name: "unit", Level: gate.LevelTests, Result: gate.Pass, Seconds: 12, Detail: control.DetailTestsExpired}},
			BaselineRuns: 5, Drift: []gate.Drift{{Kind: gate.KindRun, Seconds: 15, Baseline: 10}}, Sealed: true,
			StartLoad: ptr(0.09), PeakLoad: ptr(0.75), Overlaps: 2},
		{Started: t0, Run: "run-a", Host: "mac", Result: gate.Fail, Seconds: 9, Arrival: control.ArrivalSummary,
			BaselineRuns: 1, WarmingUp: true, PeakLoad: ptr(0)},
	}, Limited: []control.LimitedDetail{{Reason: control.DetailLaneOnly, Runs: 1}, {Reason: control.DetailTestsExpired, Runs: 2}}}
	want(t, "runs", text(t, rep, options{repo: "owner/demo"}, ""), `r1 runs: 2 runs selected (limit 20, host mac)
STARTED               RUN    HOST  TASK  RESULT  SECONDS  ARRIVAL    STATE        LOAD START/PEAK  OVERLAPS  BASELINE      LANES                                                       DRIFT
2026-12-19T21:15:00Z  run-b  mac   t7    pass    15.0s    submitted  sealed       0.09/0.75        2         5             lint lane pass 3.1s, unit tests pass 12.0s (tests-expired)  run +50%
2026-12-19T20:15:00Z  run-a  mac   -     fail    9.0s     summary    provisional  unknown/0.00     0         1 warming up  -                                                           -
limited detail: lane-only 1 run, tests-expired 2 runs
`)
}

// The slow view prints each measurement's median, samples, host and
// scope, a lane-only scope marked, the key last and in full; the scopes
// it cites follow.
func TestRenderSlow(t *testing.T) {
	t.Parallel()
	rep := control.GateReport{Repo: "r1", View: control.ReportSlow, Limit: 5, Window: 5, Slow: []control.SlowEntry{
		{Key: "lane:unit", Kind: gate.KindLane, Name: "unit", Host: "mac", Scope: "a1", Median: 12.25, Samples: 5},
		{Key: "lane:lint", Kind: gate.KindLane, Name: "lint", Host: "mac", Scope: "a1", LaneOnly: true, Median: 3, Samples: 1},
		{Key: `test:unit:internal/cli TestRun/a\:b`, Kind: gate.KindTest, Lane: "unit", Name: "internal/cli TestRun/a:b", Host: "mac", Scope: "a1", Median: 1, Samples: 5},
	}, Scopes: []control.ReportScope{{ID: "a1", Lanes: "lint,unit", Packages: map[string]int{"unit": 1}}}}
	want(t, "slow", text(t, rep, options{}, ""), `r1 slow: 5 runs selected (limit 5)
KIND  MEDIAN  SAMPLES  HOST  SCOPE         KEY
lane  12.2s   5        mac   a1            lane:unit
lane  3.0s    1        mac   a1 lane-only  lane:lint
test  1.0s    5        mac   a1            test:unit:internal/cli TestRun/a\:b
scope a1: lanes lint,unit; lint packages unknown, unit 1 package
`)
}

// The trend view prints a run a line, oldest first: a failure keeps its
// seconds, a missing sample's are blank beside its reason, and a changed
// scope says so.
func TestRenderTrend(t *testing.T) {
	t.Parallel()
	rep := control.GateReport{Repo: "r1", View: control.ReportTrend, Key: "lane:unit", Limit: 20, Window: 3, Trend: []control.TrendPoint{
		{Started: t0, Run: "a", Host: "mac", RunResult: gate.Pass, Scope: "a1", Seconds: ptr(10), Result: gate.Pass},
		{Started: t0.Add(time.Hour), Run: "b", Host: "mac", Task: "t3", RunResult: gate.Fail, Scope: "a1", Seconds: ptr(11), Result: gate.Fail},
		{Started: t0.Add(2 * time.Hour), Run: "c", Host: "linux", RunResult: gate.Pass, Scope: "b2", ScopeChanged: true, Detail: control.DetailReportMissing},
	}}
	want(t, "trend", text(t, rep, options{}, ""), `r1 trend lane:unit: 3 runs selected (limit 20)
STARTED               RUN  HOST   TASK  RUN RESULT  SCOPE  SECONDS  RESULT  NOTE
2026-12-19T20:15:00Z  a    mac    -     pass        a1     10.0s    pass
2026-12-19T21:15:00Z  b    mac    t3    fail        a1     11.0s    fail
2026-12-19T22:15:00Z  c    linux  -     pass        b2                      report-missing, scope changed
`)
}

// The stragglers view prints each measurement's seconds and reference, the
// run's load, unknown when it is, and overlaps.
func TestRenderStragglers(t *testing.T) {
	t.Parallel()
	rep := control.GateReport{Repo: "r1", View: control.ReportStragglers, Limit: 20, Window: 6, Stragglers: []control.StragglerEntry{
		{Key: "test:unit:pkg TestSlow", Kind: gate.KindTest, Run: "f", Started: t0, Host: "mac", Seconds: 5, Reference: 1, Samples: 5, PeakLoad: ptr(1.5), Overlaps: 1},
	}}
	want(t, "stragglers", text(t, rep, options{}, ""), `r1 stragglers: 6 runs selected (limit 20)
STARTED               RUN  HOST  TASK  SECONDS  REFERENCE  SAMPLES  LOAD START/PEAK  OVERLAPS  KEY
2026-12-19T20:15:00Z  f    mac   -     5.0s     1.0s       5        unknown/1.50     1         test:unit:pkg TestSlow
`)
}

// The coverage view prints the default-branch measurements, then each
// task's comparisons: signed changes, a gap as its reason with no change,
// a dirty sample, a null percent and a task without a measurement.
func TestRenderCoverage(t *testing.T) {
	t.Parallel()
	base := &gate.Observation{Run: "base", Started: t0, Commit: "0123456789abcdef", Lane: "unit", Unit: gate.UnitStatements, Covered: 80, Total: 100,
		Percent: ptr(80), Evidence: "package-rows", Scope: "s1", Packages: 2}
	up := &gate.Observation{Run: "up", Started: t0.Add(time.Hour), Dirty: true, Lane: "unit", Unit: gate.UnitStatements, Covered: 81, Total: 100, Percent: ptr(81)}
	down := &gate.Observation{Run: "down", Started: t0.Add(2 * time.Hour), Lane: "unit", Unit: gate.UnitStatements, Covered: 79, Total: 100, Percent: ptr(79)}
	zero := &gate.Observation{Run: "zero", Started: t0.Add(3 * time.Hour), Lane: "race", Unit: gate.UnitStatements}
	rep := control.GateReport{Repo: "r1", View: control.ReportCoverage, Limit: 20, Window: 1, DefaultBranch: "trunk", Coverage: []control.CoverageEntry{
		{Measurement: base},
		{Task: "t9", Measurement: up, Baseline: base, Points: ptr(1.004)},
		{Task: "t8", Measurement: down, Baseline: base, Points: ptr(-1)},
		{Task: "t7", Measurement: zero, Detail: gate.ZeroTotal},
		{Task: "t6", Detail: control.NoTaskTotal},
	}}
	want(t, "coverage", text(t, rep, options{}, "gh"), `r1 coverage: 1 default-branch runs (limit 20); default branch trunk from gh
default-branch measurements:
STARTED               RUN   COMMIT        LANE  UNIT        EVIDENCE      PACKAGES  SCOPE  COVERED  PERCENT  NOTE
2026-12-19T20:15:00Z  base  0123456789ab  unit  statements  package-rows  2         s1     80/100   80.00%
task comparisons:
TASK  LANE  UNIT        CHANGE    NOTE                 TASK SAMPLE                                  BASELINE
t9    unit  statements  +1.00 pp  -                    81.00% 81/100 up 2026-12-19T21:15:00Z dirty  80.00% 80/100 base 2026-12-19T20:15:00Z 0123456789ab
t8    unit  statements  -1.00 pp  -                    79.00% 79/100 down 2026-12-19T22:15:00Z      80.00% 80/100 base 2026-12-19T20:15:00Z 0123456789ab
t7    race  statements  -         zero-denominator     - 0/0 zero 2026-12-19T23:15:00Z              -
t6    -     -           -         no-task-measurement  -                                            -
`)
	rep = control.GateReport{Repo: "r1", View: control.ReportCoverage, Limit: 20, Detail: control.NoBranch, Coverage: []control.CoverageEntry{}}
	want(t, "no branch", text(t, rep, options{}, ""), `r1 coverage: 0 default-branch runs (limit 20); default branch unknown; no-default-branch
default-branch measurements:
none
task comparisons:
none
`)
}

// The adoption view prints a repository a line, then each lane's highest
// level and counts, lowest level first and arrivals in order; a gap is
// its reason.
func TestRenderAdoption(t *testing.T) {
	t.Parallel()
	rep := control.GateReport{View: control.ReportAdoption, Limit: 2, Window: 2, Next: "abc", Adoption: []control.RepoAdoption{
		{Repo: "r1", Slug: "owner/one", Detail: control.NoCompletedPlan, Routes: map[string]int{}, Lanes: []control.LaneAdoption{}},
		{Repo: "r2", Slug: "owner/two", Plan: "p4", Routes: map[string]int{control.ArrivalSummary: 1, control.ArrivalSubmitted: 2},
			Lanes: []control.LaneAdoption{{Lane: "unit", Highest: gate.LevelCoverage, Levels: map[string]map[string]int{
				gate.LevelCoverage: {control.ArrivalSubmitted: 2}, gate.LevelLane: {control.ArrivalSummary: 1}, "future": {"other": 1}}}}},
	}}
	want(t, "adoption", text(t, rep, options{all: true}, ""), `adoption: 2 repositories (limit 2)
r1 owner/one: plan -, routes -; no-completed-plan
r2 owner/two: plan p4, routes submitted 2, summary 1
  lane unit: highest coverage; lane summary 1; coverage submitted 2; future other 1
next page: engine timings --adoption --limit 2 --cursor abc
`)
}

// Each view says when it has no entries; the footer counts omitted
// entries and names the next page's command, quoting what a shell would
// split.
func TestRenderEmptyAndFooter(t *testing.T) {
	t.Parallel()
	for view, line := range map[string]string{control.ReportRuns: "no runs are stored in this selection", control.ReportSlow: "no passing measurements",
		control.ReportTrend: "ran this measurement's lane", control.ReportStragglers: "no stragglers", control.ReportAdoption: "no repositories"} {
		if got := text(t, control.GateReport{View: view}, options{}, ""); !strings.Contains(got, line) {
			t.Errorf("%s: %q", view, got)
		}
	}
	rep := control.GateReport{Repo: "r1", View: control.ReportTrend, Key: "test:unit:pkg TestIt's", Host: "my host", Limit: 3, Omitted: 2, Next: "c_1-x"}
	got := text(t, rep, options{repo: "owner/demo", asJSON: true}, "")
	if !strings.HasSuffix(got, "omitted: 2 entries too large for any page\n"+
		`next page: engine timings owner/demo trend 'test:unit:pkg TestIt'\''s' --limit 3 --host 'my host' --json --cursor c_1-x`+"\n") {
		t.Errorf("footer:\n%s", got)
	}
	rep = control.GateReport{Repo: "r1", View: control.ReportCoverage, DefaultBranch: "release/1.x", Limit: 20, Next: "n"}
	if got = text(t, rep, options{repo: "r1"}, "--default-branch"); !strings.Contains(got, "default branch release/1.x from --default-branch") ||
		!strings.HasSuffix(got, "next page: engine timings r1 coverage --limit 20 --default-branch release/1.x --cursor n\n") {
		t.Errorf("coverage footer:\n%s", got)
	}
}
