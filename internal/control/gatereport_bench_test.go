package control

import (
	"fmt"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// Gate runs of a benchmark database: benchGateRuns runs of the repository
// on devbox, ten minutes apart, each of benchPackages packages and
// benchTests tests; every tenth fails, and the newest takes three times as long.
const (
	benchPackages = 20
	benchTests    = 200
	// reportTarget is what a slow or trend page should take: it reads the
	// window's rows. judgedTarget is a runs or stragglers page's, which
	// also reads each run's baseline runs' rows, as gate-runs does for an
	// unsealed run.
	reportTarget = 50 * time.Millisecond
	judgedTarget = 200 * time.Millisecond
)

func benchGateRuns(z fixtureSize) int { return max(z.items/4, GateReportLimit+5) }

// benchGateRecord is gate run i of n in a benchmark database.
func benchGateRecord(i, n int) gate.Record {
	scale := 1.0
	if i == n-1 {
		scale = 3
	}
	rec := gate.Record{Run: gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: fmt.Sprintf("bench-%04d", i), Repo: "owner/demo", Host: "devbox",
		CPUs: 8, Load1: 2, Lanes: "lint,unit", Started: benchAt.Add(time.Duration(i-n) * 10 * time.Minute), Seconds: 60 * scale, Result: gate.Pass, Writer: "bench"}}
	if i%10 == 5 {
		rec.Run.Result = gate.Fail
	}
	rec.Lanes = []gate.Lane{{Kind: gate.KindLane, Name: "lint", Seconds: 5, Result: gate.Pass, Level: gate.LevelLane},
		{Kind: gate.KindLane, Name: "unit", Seconds: 60 * scale, Result: rec.Run.Result, Level: gate.LevelTests}}
	for p := range benchPackages {
		rec.Packages = append(rec.Packages, gate.Package{Kind: gate.KindPackage, Lane: "unit", Name: fmt.Sprintf("internal/p%02d", p), Seconds: 3 * scale, Result: gate.Pass})
	}
	for k := range benchTests {
		rec.Tests = append(rec.Tests, gate.Test{Kind: gate.KindTest, Lane: "unit", Name: fmt.Sprintf("internal/p%02d Test%03d", k%benchPackages, k),
			Seconds: (0.5 + float64(k%7)) * scale, Result: gate.Pass})
	}
	return rec
}

// putBenchGateRuns writes a benchmark database's gate runs, the older
// half sealed, as a coordinator pass leaves them.
func putBenchGateRuns(tx *Tx, z fixtureSize) {
	items, tasks := benchItems(z)
	n := benchGateRuns(z)
	for i := range n {
		rec := benchGateRecord(i, n)
		rec.Run.Branch = "trunk"
		rec.Lanes[1].Level = gate.LevelCoverage
		rec.Coverage = []gate.Coverage{{Lane: "unit", Scope: gate.ScopeTotal, Unit: gate.UnitStatements, Covered: i, Total: n}}
		run := StoredGateRun{Run: rec.Run, RepoID: "r1", Arrival: ArrivalSubmitted, Stored: benchAt}
		if i == n-1 {
			run.Task = items[tasks[len(tasks)-1]].ID
			run.Run.Branch = "feature"
		}
		tx.PutGateRun(run, rec, benchAt.Add(gateRowRetention))
		if i < n/2 {
			run.Sealed, run.Load, run.Judgement = benchAt, &gate.Load{}, &gate.Judgement{Baseline: min(i, 20)}
			tx.UpdateGateRun(run)
		}
	}
}

// gateReportOps are the performance gate's gate-report operations, one a
// view, over the default window of 20 runs.
func gateReportOps(read func(Request) func() (Response, error), need func(func(Response) bool) func(Response) error) []operation {
	view := func(sel GateReportRequest) func() (Response, error) {
		return read(Request{Op: "gate-report", ID: "r1", Report: &sel})
	}
	return []operation{
		{"gate-report coverage", reportTarget, view(GateReportRequest{View: ReportCoverage, DefaultBranch: "trunk"}), need(func(r Response) bool {
			for _, e := range r.Report.Coverage {
				if e.Task != "" && e.Points != nil && *e.Points > 0 {
					return true
				}
			}
			return false
		})},
		{"gate-adoption", reportTarget, read(Request{Op: "gate-adoption"}), need(func(r Response) bool { return len(r.Report.Adoption) > 0 })},
		{"gate-report runs", judgedTarget, view(GateReportRequest{}), need(func(r Response) bool {
			return len(r.Report.Runs) == GateReportLimit && r.Report.Runs[0].BaselineRuns == gate.Defaults().History
		})},
		{"gate-report slow", reportTarget, view(GateReportRequest{View: ReportSlow}), need(func(r Response) bool {
			return len(r.Report.Slow) == 2+SlowTop+SlowTop
		})},
		{"gate-report trend", reportTarget, view(GateReportRequest{View: ReportTrend, Key: "test:unit:internal/p03 Test003"}), need(func(r Response) bool {
			return len(r.Report.Trend) == GateReportLimit && r.Report.Trend[GateReportLimit-1].Seconds != nil
		})},
		{"gate-report stragglers", judgedTarget, view(GateReportRequest{View: ReportStragglers}), need(func(r Response) bool {
			return len(r.Report.Stragglers) > 0 && r.Report.Stragglers[0].Run == r.Report.Stragglers[len(r.Report.Stragglers)-1].Run
		})},
	}
}
