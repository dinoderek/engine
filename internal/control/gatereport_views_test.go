package control

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// manyTests are 20 passing tests t00–t19 of 10+i seconds, scaled by
// scale, and a failing test far slower than any.
func manyTests(scale float64) []gate.Test {
	out := []gate.Test{{Name: "internal/cli TestBroken", Seconds: 500, Result: gate.Fail}}
	for i := range 20 {
		out = append(out, passed(fmt.Sprintf("t%02d", i), (10+float64(i))*scale))
	}
	return out
}

// slowFixture stores, in the demo repository: six passing runs on mac of
// unit 100–105 seconds; a failing run of unit 999; a run on devbox; a run
// of an extra package, so of another package set; a run summary's run;
// and a second repository's run of unit 5000.
func slowFixture(t *testing.T) (Service, Item, time.Time) {
	t.Helper()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	second := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Second", Slug: "owner/second", Remote: "git@example.test:owner/second.git"}}).Item
	t0 := now.Add(-3 * time.Hour)
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 10 * time.Minute) }
	for i := range 6 {
		putRun(t, s, repo.ID, timedRecord(fmt.Sprintf("p%d", i), "mac", at(i), 100+float64(i), manyTests(1)...), *now)
	}
	failing := timedRecord("failed", "mac", at(6), 999, manyTests(10)...)
	failing.Run.Result, failing.Lanes[1].Result = gate.Fail, gate.Fail
	putRun(t, s, repo.ID, failing, *now)
	putRun(t, s, repo.ID, timedRecord("dev", "devbox", at(7), 50), *now)
	extra := timedRecord("extra", "mac", at(8), 70)
	extra.Packages = append(extra.Packages, gate.Package{Kind: gate.KindPackage, Lane: "unit", Name: "internal/x", Seconds: 9, Result: gate.Pass})
	putRun(t, s, repo.ID, extra, *now)
	putRun(t, s, repo.ID, laneOnly("sum", at(9), 80), *now)
	elsewhere := timedRecord("elsewhere", "mac", at(10), 5000)
	elsewhere.Run.Repo = second.Slug
	putRun(t, s, second.ID, elsewhere, *now)
	return s, repo, *now
}

// slowOf is each slow entry by its key, host and scope's lanes and
// package count.
func slowOf(page GateReport) map[string]SlowEntry {
	scopes := map[string]ReportScope{}
	for _, sc := range page.Scopes {
		scopes[sc.ID] = sc
	}
	out := map[string]SlowEntry{}
	for _, e := range page.Slow {
		sc, ok := scopes[e.Scope]
		if !ok {
			continue
		}
		out[fmt.Sprintf("%s %s %s/%d", e.Key, e.Host, sc.Lanes, sc.Packages["unit"])] = e
	}
	return out
}

// The slow view ranks, by kind, the highest medians among passing
// observations in passing runs, keeping hosts, package sets and lane-only
// observations apart, each with its sample count, at most 15 a kind.
func TestTheSlowViewRanksPassingObservationsByHostAndScope(t *testing.T) {
	t.Parallel()
	s, repo, _ := slowFixture(t)
	page := report(t, s, repo.ID, GateReportRequest{View: ReportSlow}, 0)
	got := slowOf(page)
	for name, want := range map[string]struct {
		median  float64
		samples int
		only    bool
	}{
		"lane:unit mac lint,unit/1":                  {102.5, 6, false},
		"lane:unit devbox lint,unit/1":               {50, 1, false},
		"lane:unit mac lint,unit/2":                  {70, 1, false},
		"lane:unit mac lint,unit/0":                  {80, 1, true},
		"lane:lint mac lint,unit/1":                  {3.1, 6, true},
		"package:unit:internal/cli mac lint,unit/1":  {41, 6, false},
		"package:unit:internal/cli mac lint,unit/2":  {41, 1, false},
		"package:unit:internal/x mac lint,unit/2":    {9, 1, false},
		"test:unit:internal/cli t19 mac lint,unit/1": {29, 6, false},
		"test:unit:internal/cli t05 mac lint,unit/1": {15, 6, false},
	} {
		e, ok := got[name]
		if !ok || e.Median != want.median || e.Samples != want.samples || e.LaneOnly != want.only {
			t.Errorf("%s: %+v (found %v), want %+v", name, e, ok, want)
		}
	}
	var kinds []string
	for _, e := range page.Slow {
		kinds = append(kinds, e.Kind)
		if e.Median >= 500 || strings.Contains(e.Key, "TestBroken") || strings.Contains(e.Key, "t04") {
			t.Errorf("an entry outside the passing top 15: %+v", e)
		}
	}
	if n := strings.Count(strings.Join(kinds, ","), gate.KindTest); n != SlowTop || !slices.IsSortedFunc(kinds, func(a, b string) int {
		return slices.Index([]string{gate.KindLane, gate.KindPackage, gate.KindTest}, a) - slices.Index([]string{gate.KindLane, gate.KindPackage, gate.KindTest}, b)
	}) {
		t.Errorf("%d test entries, kinds %v", n, kinds)
	}
	if page.Slow[0].Key != "lane:unit" || page.Slow[0].Median != 102.5 {
		t.Errorf("the slowest lane %+v", page.Slow[0])
	}
	if dev := report(t, s, repo.ID, GateReportRequest{View: ReportSlow, Host: "devbox"}, 0); len(dev.Slow) != 3 || dev.Window != 1 {
		t.Errorf("devbox's slow entries: %+v", dev.Slow)
	}
}

// The trend follows one measurement through the runs that ran its lane,
// oldest first: failures labelled, a change of host or package set
// marked, and a run without the measurement blank, with the reason.
func TestTheTrendFollowsOneMeasurementOldestFirst(t *testing.T) {
	t.Parallel()
	s, repo, now := slowFixture(t)
	old := now.AddDate(0, 0, -100)
	putRun(t, s, repo.ID, timedRecord("expired", "mac", old, 100, manyTests(1)...), old)
	if err := s.Store.Write(bg, func(tx *Tx) error { s.sweepGateRows(tx); return tx.Err() }); err != nil {
		t.Fatal(err)
	}
	lint := judgedRecord("lintonly", now.Add(-time.Minute), 3)
	lint.Run.Lanes, lint.Lanes, lint.Packages, lint.Tests, lint.Coverage = "lint", lint.Lanes[:1], nil, nil, nil
	putRun(t, s, repo.ID, lint, now)
	page := report(t, s, repo.ID, GateReportRequest{View: ReportTrend, Key: "test:unit:internal/cli t03"}, 0)
	var got []string
	for _, p := range page.Trend {
		v := "-"
		if p.Seconds != nil {
			v = fmt.Sprint(*p.Seconds)
		}
		changed := ""
		if p.ScopeChanged {
			changed = " changed"
		}
		got = append(got, fmt.Sprintf("%s %s %s%s", p.Run, v, p.Result+p.Detail, changed))
	}
	want := []string{"expired - tests-expired", "p0 13 pass", "p1 13 pass", "p2 13 pass", "p3 13 pass", "p4 13 pass", "p5 13 pass",
		"failed 130 pass", "dev - not-measured changed", "extra - not-measured changed", "sum - lane-only changed"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("trend:\n got %v\nwant %v", got, want)
	}
	if page.Key != "test:unit:internal/cli t03" || page.Trend[7].RunResult != gate.Fail || len(page.Scopes) != 3 {
		t.Errorf("the trend's key %q, failed run %+v, scopes %+v", page.Key, page.Trend[7], page.Scopes)
	}
	broken := report(t, s, repo.ID, GateReportRequest{View: ReportTrend, Key: "test:unit:internal/cli TestBroken"}, 0).Trend
	if broken[1].Result != gate.Fail || *broken[1].Seconds != 500 {
		t.Errorf("a failing test's point %+v", broken[1])
	}
	runs := report(t, s, repo.ID, GateReportRequest{View: ReportTrend, Key: "run", Host: "mac"}, 3).Trend
	if len(runs) != 3 || runs[0].Run != "extra" || *runs[2].Seconds != 3 || runs[2].Run != "lintonly" {
		t.Errorf("the run's trend on mac: %+v", runs)
	}
	if lane := report(t, s, repo.ID, GateReportRequest{View: ReportTrend, Key: "lane:unit"}, 0).Trend; len(lane) != 11 || *lane[10].Seconds != 80 {
		t.Errorf("the unit lane's trend: %d points", len(lane))
	}
}

// Stragglers are each passing run's measurements over both twice their
// prior lower quartile and a second more, tests included past drift's ten
// hints, from history beyond the displayed window, with the run's load
// and overlaps; a run with fewer than five earlier runs has none.
func TestStragglersReachPastTheDriftHints(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	t0 := now.Add(-3 * time.Hour)
	for i := range 6 {
		started := t0.Add(time.Duration(i) * 10 * time.Minute)
		sampled(t, s, started)
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, timedRecord(fmt.Sprintf("p%d", i), "mac", started, 100, manyTests(1)...))})
	}
	early := timedRecord("early", "mac", t0.Add(-time.Hour), 100, manyTests(10)...)
	putRun(t, s, repo.ID, early, *now)
	slow := timedRecord("slow", "mac", t0.Add(time.Hour), 250, manyTests(3)...)
	sampled(t, s, slow.Run.Started)
	reply := call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, slow)}).Gate
	hints := 0
	for _, d := range reply.Judgement.Drift {
		if d.Kind == gate.KindTest {
			hints++
		}
	}
	page := report(t, s, repo.ID, GateReportRequest{View: ReportStragglers}, 0)
	var keys []string
	for _, e := range page.Stragglers {
		keys = append(keys, e.Key)
		if e.Run != "slow" || e.StartLoad == nil || e.PeakLoad == nil || e.Overlaps != 0 || e.Host != "mac" {
			t.Errorf("a straggler not of the slow run, or without its load: %+v", e)
		}
	}
	if hints != gate.MaxTestHints || len(keys) != 22 || keys[0] != "run" || keys[1] != "lane:unit" || !slices.Contains(keys, "test:unit:internal/cli t00") {
		t.Fatalf("%d drift hints; stragglers %v", hints, keys)
	}
	if e := page.Stragglers[0]; e.Seconds != 250 || e.Reference != 100 || e.Samples != 7 {
		t.Errorf("the run's straggling: %+v", e)
	}
	if e := page.Stragglers[2]; e.Name != "internal/cli t00" || e.Seconds != 30 || e.Reference != 10 || e.Samples != 7 {
		t.Errorf("the most straggling test: %+v", e)
	}
	if one := report(t, s, repo.ID, GateReportRequest{View: ReportStragglers}, 1); one.Window != 1 || len(one.Stragglers) != 22 {
		t.Errorf("a window of one run finds %d stragglers", len(one.Stragglers))
	}
	if devbox := report(t, s, repo.ID, GateReportRequest{View: ReportStragglers, Host: "devbox"}, 0); len(devbox.Stragglers) != 0 {
		t.Errorf("devbox's stragglers: %+v", devbox.Stragglers)
	}
}
