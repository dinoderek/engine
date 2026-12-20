package control

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// httpReport is a gate-report page read over HTTP.
func httpReport(t *testing.T, c Client, r Request) GateReport {
	t.Helper()
	r.Op = "gate-report"
	out, err := c.Call(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if out.Report == nil {
		t.Fatal("gate-report replied with no report")
	}
	return *out.Report
}

// Over HTTP, gate-report is the operator's alone: an execution and a
// request without a credential are refused. A bad selection is a 400, and
// an empty history an empty page.
func TestGateReportOverHTTPIsTheOperatorsAlone(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	second := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Second", Slug: "owner/second", Remote: "git@example.test:owner/second.git"}}).Item
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	_, out := dispatch(t, s, task)
	c, _ := gateServer(t, s)
	page := httpReport(t, c, Request{ID: repo.Slug, Report: &GateReportRequest{View: ReportStragglers}})
	if page.View != ReportStragglers || page.Stragglers == nil || len(page.Stragglers) != 0 || page.Window != 0 {
		t.Errorf("an empty history's stragglers: %+v", page)
	}
	gateRefused(t, Client{URL: c.URL, Token: out.Credential}, Request{Op: "gate-report", ID: repo.ID}, 403, "requires the operator")
	gateRefused(t, Client{URL: c.URL}, Request{Op: "gate-report", ID: repo.ID}, 401)
	gateRefused(t, c, Request{Op: "gate-report", ID: repo.ID, Report: &GateReportRequest{View: "fastest"}}, 400, "runs, slow, trend or stragglers")
	gateRefused(t, c, Request{Op: "gate-report", ID: repo.ID, Limit: 101}, 400, "1–100")
	gateRefused(t, c, Request{Op: "gate-report", ID: repo.ID, Report: &GateReportRequest{View: ReportTrend, Key: `lane:a\b`}}, 400, "invalid measurement key")
	cursor := reportCursor{Repo: second.ID, View: ReportRuns, Limit: GateReportLimit, Started: time.Now(), Run: "x", Offset: 1}.encode()
	gateRefused(t, c, Request{Op: "gate-report", ID: repo.ID, Report: &GateReportRequest{Cursor: cursor}}, 400, "another repository")
	gateRefused(t, c, Request{Op: "list", Report: &GateReportRequest{}}, 400, "only gate-report")
}

// wideRecord is a passing run whose 50 lanes have names of about a
// thousand bytes, so its runs view entry is about 55 KiB.
func wideRecord(run string, started time.Time) gate.Record {
	rec := judgedRecord(run, started, 10)
	rec.Packages, rec.Tests, rec.Coverage, rec.Run.Unread = nil, nil, nil, nil
	rec.Lanes = nil
	var names []string
	for i := range 50 {
		name := fmt.Sprintf("lane-%02d-%s", i, strings.Repeat("x", 1000))
		names = append(names, name)
		rec.Lanes = append(rec.Lanes, gate.Lane{Kind: gate.KindLane, Name: name, Seconds: 10, Result: gate.Pass, Level: gate.LevelLane})
	}
	rec.Run.Lanes = gate.LaneSet(names)
	return rec
}

// A runs page over 1 MiB is continued: each reply stays within 1 MiB,
// and the pages together hold every run once, runs of the same start in
// descending run ID.
func TestAGateReportPageStaysWithinOneMiB(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	started := now.Add(-time.Hour)
	for i := range 30 {
		putRun(t, s, repo.ID, wideRecord(fmt.Sprintf("w%02d", i), started), *now)
	}
	c, _ := gateServer(t, s)
	var runs []ReportRun
	sel := &GateReportRequest{}
	pages := 0
	for ; pages < 5; pages++ {
		r, err := c.Call(context.Background(), Request{Op: "gate-report", ID: repo.ID, Limit: 30, Report: sel})
		if err != nil {
			t.Fatal(err)
		}
		if n := len(Encode(r)); n > 1<<20 {
			t.Errorf("page %d is %d bytes", pages, n)
		}
		runs = append(runs, r.Report.Runs...)
		if r.Report.Next == "" {
			break
		}
		sel = &GateReportRequest{Cursor: r.Report.Next}
	}
	var want []string
	for i := 29; i >= 0; i-- {
		want = append(want, fmt.Sprintf("w%02d", i))
	}
	if got := runIDs(runs); pages < 1 || got != strings.Join(want, ",") {
		t.Errorf("%d pages hold %s", pages+1, got)
	}
}
