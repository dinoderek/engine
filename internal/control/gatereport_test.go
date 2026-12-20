package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// timedRecord is gateRecord on host, its unit lane and run taking unit
// seconds, with these tests instead of its own.
func timedRecord(run, host string, started time.Time, unit float64, tests ...gate.Test) gate.Record {
	rec := judgedRecord(run, started, unit)
	rec.Run.Host = host
	for i := range tests {
		tests[i].Kind, tests[i].Lane = gate.KindTest, "unit"
		if tests[i].Result == "" {
			tests[i].Result = gate.Pass
		}
	}
	rec.Tests = tests
	return rec
}

// passed is a passing test of the unit lane.
func passed(name string, seconds float64) gate.Test {
	return gate.Test{Name: "internal/cli " + name, Seconds: seconds}
}

// putRun stores rec under repo as stored at stored, having arrived as a
// run summary when a run summary's writer wrote it, else submitted.
func putRun(t *testing.T, s Service, repo string, rec gate.Record, stored time.Time) {
	t.Helper()
	arrival := ArrivalSubmitted
	if rec.Run.Writer == summaryWriter {
		arrival = ArrivalSummary
	}
	err := s.Store.Write(bg, func(tx *Tx) error {
		tx.PutGateRun(StoredGateRun{Run: rec.Run, RepoID: repo, Arrival: arrival, Stored: stored}, rec, stored.Add(gateRowRetention))
		return tx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// laneOnly is a passing run whose lint and unit lanes reached level lane:
// what a run summary builds.
func laneOnly(run string, started time.Time, unit float64) gate.Record {
	rec := gate.Record{Run: gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: run, Repo: "owner/demo", Host: "mac", Lanes: "lint,unit",
		Started: started, Seconds: unit, Result: gate.Pass, Writer: summaryWriter}}
	rec.Lanes = []gate.Lane{{Kind: gate.KindLane, Name: "lint", Seconds: 3, Result: gate.Pass, Level: gate.LevelLane},
		{Kind: gate.KindLane, Name: "unit", Seconds: unit, Result: gate.Pass, Level: gate.LevelLane}}
	return rec
}

// report is a gate-report page of repo.
func report(t *testing.T, s Service, repo string, sel GateReportRequest, limit int) GateReport {
	t.Helper()
	return *call(t, s, op, Request{Op: "gate-report", ID: repo, Limit: limit, Report: &sel}).Report
}

// runIDs are the runs view's run IDs, comma-joined.
func runIDs(runs []ReportRun) string {
	var out []string
	for _, r := range runs {
		out = append(out, r.Run)
	}
	return strings.Join(out, ",")
}

// runsFixture stores, in the demo repository: six passing runs p0–p5 on
// mac, each sampled, a run summary's run and a run stored 100 days ago,
// all sealed; then, unsealed, a failing and a passing run with the same
// start, a run on devbox with a zero-load sample before it and no CPU
// count, and a run of a second repository.
func runsFixture(t *testing.T) (Service, Item, time.Time) {
	t.Helper()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	second := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Second", Slug: "owner/second", Remote: "git@example.test:owner/second.git"}}).Item
	t0 := now.Add(-3 * time.Hour)
	for i := range 6 {
		started := t0.Add(time.Duration(i) * 10 * time.Minute)
		sampled(t, s, started)
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord(fmt.Sprintf("p%d", i), started, 100))})
	}
	putRun(t, s, repo.ID, laneOnly("sum", t0.Add(-10*time.Minute), 90), *now)
	old := now.AddDate(0, 0, -100)
	putRun(t, s, repo.ID, judgedRecord("old", old, 100), old)
	if _, err := s.SealGateRuns(); err != nil {
		t.Fatal(err)
	}
	failing := judgedRecord("tie-a", t0.Add(70*time.Minute), 100)
	failing.Run.Result, failing.Lanes[1].Result = gate.Fail, gate.Fail
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, failing)})
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("tie-b", t0.Add(70*time.Minute), 100))})
	dev := timedRecord("dev", "devbox", t0.Add(80*time.Minute), 60)
	dev.Run.CPUs, dev.Run.Unread = 0, nil
	if err := s.SawLoad([]LoadSample{{Host: "devbox", At: dev.Run.Started.Add(-10 * time.Second), Load1: 0, CPUs: 8}}); err != nil {
		t.Fatal(err)
	}
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, dev)})
	elsewhere := judgedRecord("elsewhere", t0.Add(90*time.Minute), 100)
	elsewhere.Run.Repo = second.Slug
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, elsewhere)})
	return s, repo, *now
}

// The runs view selects the repository's newest runs by start then run
// ID, on one host when asked, and judges each as gate-runs does: sealed
// or not, failed or warming up.
func TestTheRunsViewSelectsAndJudgesAsGateRunsDoes(t *testing.T) {
	t.Parallel()
	s, repo, _ := runsFixture(t)
	all := report(t, s, repo.ID, GateReportRequest{}, 0)
	if got := runIDs(all.Runs); got != "dev,tie-b,tie-a,p5,p4,p3,p2,p1,p0,sum,old" {
		t.Fatalf("runs: %s", got)
	}
	if all.View != ReportRuns || all.Limit != GateReportLimit || all.Window != 11 || all.Repo != repo.ID || all.Next != "" {
		t.Errorf("the reply's selection: %+v", all)
	}
	if got := runIDs(report(t, s, "owner/demo", GateReportRequest{View: ReportRuns, Host: "devbox"}, 0).Runs); got != "dev" {
		t.Errorf("devbox's runs: %s", got)
	}
	if got := runIDs(report(t, s, repo.ID, GateReportRequest{Host: "mac"}, 3).Runs); got != "tie-b,tie-a,p5" {
		t.Errorf("mac's newest three runs: %s", got)
	}
	if got := report(t, s, repo.ID, GateReportRequest{Host: "nowhere"}, 0); len(got.Runs) != 0 || got.Window != 0 || got.Runs == nil {
		t.Errorf("an unknown host's runs: %+v", got)
	}
	judged := map[string]StoredGateRun{}
	for _, r := range call(t, s, op, Request{Op: "gate-runs", ID: repo.ID}).GateRuns {
		judged[r.Run.Run] = r
	}
	for _, r := range all.Runs {
		g := judged[r.Run]
		if r.BaselineRuns != g.Judgement.Baseline || !reflect.DeepEqual(r.Drift, g.Judgement.Drift) || r.Overlaps != g.Overlaps ||
			r.Sealed != !g.Sealed.IsZero() || r.Result != g.Run.Result || r.Arrival != g.Arrival || !r.Started.Equal(g.Run.Started) {
			t.Errorf("%s judged %+v; gate-runs judged %+v", r.Run, r, g)
		}
	}
	byID := map[string]ReportRun{}
	for _, r := range all.Runs {
		byID[r.Run] = r
	}
	if !byID["p0"].WarmingUp || byID["p0"].BaselineRuns != 1 || byID["tie-b"].WarmingUp || byID["tie-b"].BaselineRuns != 7 || byID["tie-a"].WarmingUp {
		t.Errorf("warming up: p0 %+v, tie-b %+v, tie-a %+v", byID["p0"], byID["tie-b"], byID["tie-a"])
	}
	if !byID["p0"].Sealed || byID["tie-b"].Sealed || byID["tie-a"].Result != gate.Fail {
		t.Errorf("sealed p0 %v, tie-b %v; tie-a %s", byID["p0"].Sealed, byID["tie-b"].Sealed, byID["tie-a"].Result)
	}
}

// Load the server does not know is null, never zero: a run with no sample
// inside it and no CPU count has no peak, and one with no sample before it
// no start load, while a zero-load sample reads as zero.
func TestTheRunsViewTellsUnknownLoadFromZero(t *testing.T) {
	t.Parallel()
	s, repo, _ := runsFixture(t)
	byID := map[string]ReportRun{}
	for _, r := range report(t, s, repo.ID, GateReportRequest{}, 0).Runs {
		byID[r.Run] = r
	}
	if dev := byID["dev"]; dev.StartLoad == nil || *dev.StartLoad != 0 || dev.PeakLoad != nil {
		t.Errorf("devbox's run: start %v, peak %v; want 0 and unknown", dev.StartLoad, dev.PeakLoad)
	}
	if old := byID["old"]; old.StartLoad != nil || old.PeakLoad == nil || *old.PeakLoad != 0.1 {
		t.Errorf("the old run: start %v, peak %v; want unknown and its end sample", old.StartLoad, old.PeakLoad)
	}
	if p := byID["p3"]; p.StartLoad == nil || *p.StartLoad != 0.1 || p.PeakLoad == nil || *p.PeakLoad != 0.1 {
		t.Errorf("a sampled run: start %v, peak %v", p.StartLoad, p.PeakLoad)
	}
	if sum := byID["sum"]; sum.StartLoad != nil || sum.PeakLoad != nil {
		t.Errorf("the run summary's run: start %v, peak %v", sum.StartLoad, sum.PeakLoad)
	}
}

// A lane without test detail says why, and the window counts its runs by
// reason: a missing report, test rows past their 90 days, or no lane with
// test detail; a lane-only lane beside a detailed one does not count.
func TestTheRunsViewNamesLimitedDetail(t *testing.T) {
	t.Parallel()
	s, repo, _ := runsFixture(t)
	page := report(t, s, repo.ID, GateReportRequest{}, 0)
	want := []LimitedDetail{{Reason: DetailLaneOnly, Runs: 1}, {Reason: DetailReportMissing, Runs: 9}, {Reason: DetailTestsExpired, Runs: 1}}
	if !reflect.DeepEqual(page.Limited, want) {
		t.Errorf("limited detail %+v, want %+v", page.Limited, want)
	}
	details := map[string]string{}
	for _, r := range page.Runs {
		for _, l := range r.Lanes {
			details[r.Run+" "+l.Name] = l.Level + " " + l.Detail
		}
	}
	for lane, want := range map[string]string{"p0 lint": "lane report-missing", "p0 unit": "coverage ", "sum lint": "lane lane-only",
		"sum unit": "lane lane-only", "old unit": "coverage tests-expired", "dev unit": "coverage ", "dev lint": "lane lane-only"} {
		if details[lane] != want {
			t.Errorf("%s: %q, want %q", lane, details[lane], want)
		}
	}
	if got := report(t, s, repo.ID, GateReportRequest{}, 3).Limited; len(got) != 1 || got[0] != (LimitedDetail{Reason: DetailReportMissing, Runs: 2}) {
		t.Errorf("a window of three counts runs outside it")
	}
}

// A page past the byte bound continues, by a cursor, from the next run of
// the same window, in the same order, however many runs arrive meanwhile;
// a run too large for any page is left out and counted.
func TestAGateReportPageContinuesTheSameWindow(t *testing.T) {
	t.Parallel()
	s, repo, now := runsFixture(t)
	whole := report(t, s, repo.ID, GateReportRequest{Host: "mac"}, 0)
	one := len(Encode(whole.Runs[0])) + 1
	s.reportPage = 2*one + one/2
	var got []ReportRun
	sel := GateReportRequest{Host: "mac"}
	pages := 0
	for ; ; pages++ {
		page := report(t, s, repo.ID, sel, 0)
		if size := len(Encode(page.Runs)); size > s.reportPage || pages > 10 {
			t.Fatalf("page %d holds %d bytes of runs, over %d", pages, size, s.reportPage)
		}
		got = append(got, page.Runs...)
		if page.Next == "" {
			break
		}
		if pages == 0 {
			putRun(t, s, repo.ID, judgedRecord("newer", now, 100), now)
		}
		sel.Cursor = page.Next
	}
	if runIDs(got) != runIDs(whole.Runs) || pages < 3 {
		t.Errorf("%d pages hold %s, want %s", pages+1, runIDs(got), runIDs(whole.Runs))
	}
	s.reportPage = one / 2
	if page := report(t, s, repo.ID, GateReportRequest{Host: "mac"}, 2); len(page.Runs) != 0 || page.Omitted != 2 || page.Next != "" {
		t.Errorf("runs too large for any page: %+v", page)
	}
}

// gate-report is the operator's: an execution is refused. Each bad
// selection is a 400 and an unknown repository a 404.
func TestGateReportRefusesBadSelections(t *testing.T) {
	t.Parallel()
	s, repo, _ := runsFixture(t)
	second := repoIDOf(t, s, "owner/second")
	largest := 0
	for _, r := range report(t, s, repo.ID, GateReportRequest{}, 0).Runs {
		largest = max(largest, len(Encode(r))+1)
	}
	s.reportPage = largest
	cursor := report(t, s, repo.ID, GateReportRequest{}, 0).Next
	s.reportPage = 0
	if cursor == "" {
		t.Fatal("a small page does not continue")
	}
	for name, r := range map[string]Request{
		"an unknown view":          {ID: repo.ID, Report: &GateReportRequest{View: "coverage"}},
		"a key outside trend":      {ID: repo.ID, Report: &GateReportRequest{View: ReportSlow, Key: "run"}},
		"a trend without a key":    {ID: repo.ID, Report: &GateReportRequest{View: ReportTrend}},
		"a malformed key":          {ID: repo.ID, Report: &GateReportRequest{View: ReportTrend, Key: "file:unit:x"}},
		"a key too long":           {ID: repo.ID, Report: &GateReportRequest{View: ReportTrend, Key: "lane:" + strings.Repeat("u", maxReportKey)}},
		"a key too long escaped":   {ID: repo.ID, Report: &GateReportRequest{View: ReportTrend, Key: "lane:" + strings.Repeat("<", maxReportKey/5)}},
		"a host too long":          {ID: repo.ID, Report: &GateReportRequest{Host: strings.Repeat("h", maxReportHost+1)}},
		"a limit over 100":         {ID: repo.ID, Limit: MaxGateReportLimit + 1},
		"a negative limit":         {ID: repo.ID, Limit: -1},
		"a garbled cursor":         {ID: repo.ID, Report: &GateReportRequest{Cursor: "not a cursor"}},
		"a cursor of no offset":    {ID: repo.ID, Report: &GateReportRequest{Cursor: reportCursor{Repo: repo.ID, View: ReportRuns, Limit: 20, Run: "p0"}.encode()}},
		"another repo's cursor":    {ID: second, Report: &GateReportRequest{Cursor: cursor}},
		"another view's cursor":    {ID: repo.ID, Report: &GateReportRequest{View: ReportStragglers, Cursor: cursor}},
		"another host's cursor":    {ID: repo.ID, Report: &GateReportRequest{Host: "mac", Cursor: cursor}},
		"another limit's cursor":   {ID: repo.ID, Limit: 5, Report: &GateReportRequest{Cursor: cursor}},
		"a selection on gate-runs": {Op: "gate-runs", ID: repo.ID, Report: &GateReportRequest{}},
	} {
		if r.Op == "" {
			r.Op = "gate-report"
		}
		t.Run(name, func(t *testing.T) { reject(t, s, op, r, 400) })
	}
	reject(t, s, op, Request{Op: "gate-report", ID: "owner/unknown"}, 404)
	reject(t, s, op, Request{Op: "gate-report", ID: "p2"}, 404)
	if got := report(t, s, second, GateReportRequest{Cursor: ""}, 0); runIDs(got.Runs) != "elsewhere" {
		t.Errorf("the second repository's runs: %s", runIDs(got.Runs))
	}
}

// repoIDOf is the ID of the repository with this slug.
func repoIDOf(t *testing.T, s Service, slug string) string {
	t.Helper()
	var id string
	err := s.Store.Read(bg, func(tx *Tx) error {
		r, _ := tx.RepoBySlug(slug)
		id = r.ID
		return nil
	})
	if err != nil || id == "" {
		t.Fatalf("no repository %s: %v", slug, err)
	}
	return id
}

// An empty history reads an empty page of every view.
func TestEveryGateReportViewReadsEmptyHistory(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	for _, sel := range []GateReportRequest{{}, {View: ReportSlow}, {View: ReportTrend, Key: "lane:unit"}, {View: ReportStragglers}} {
		page := report(t, s, repo.Slug, sel, 0)
		lists := []int{len(page.Runs), len(page.Slow), len(page.Trend), len(page.Stragglers)}
		present := []bool{page.Runs != nil, page.Slow != nil, page.Trend != nil, page.Stragglers != nil}
		view := slices.Index([]string{ReportRuns, ReportSlow, ReportTrend, ReportStragglers}, page.View)
		if page.Window != 0 || slices.Max(lists) != 0 || view < 0 || !present[view] || page.Next != "" || page.Limited != nil {
			t.Errorf("%+v reads %+v", sel, page)
		}
	}
}
