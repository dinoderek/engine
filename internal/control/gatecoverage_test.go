package control

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

func saveReportRun(tx *Tx, repo, task, arrival string, rec gate.Record) {
	tx.PutGateRun(StoredGateRun{RepoID: repo, Task: task, Run: rec.Run, Arrival: arrival, Stored: rec.Run.Started}, rec, rec.Run.Started.Add(gateRowRetention))
}

func reportWrite(t *testing.T, s Service, fn func(*Tx)) {
	t.Helper()
	if err := s.Store.Write(bg, func(tx *Tx) error { fn(tx); return tx.Err() }); err != nil {
		t.Fatal(err)
	}
}

func TestCoverageTimeAndScope(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	empty := newTask(t, s, repo.ID, plan.ID)
	task := newTask(t, s, repo.ID, plan.ID)
	reportWrite(t, s, func(tx *Tx) {
		for i, name := range []string{"base", "narrow", "dirty", "failed", "tied", "task", "future", "branch-" + empty.ID} {
			rec := gateRecord(name, now.Add(time.Duration(i)*time.Hour))
			rec.Run.Branch = "trunk"
			id := ""
			switch name {
			case "narrow":
				rec.Packages = append(rec.Packages, gate.Package{Lane: "unit", Name: "extra"})
			case "dirty":
				rec.Run.Dirty = true
			case "failed":
				rec.Run.Result = gate.Fail
			case "tied":
				rec.Run.Started = now.Add(5 * time.Hour)
			case "task":
				id = task.ID
				rec.Run.Dirty = true
				rec.Coverage[0].Covered = 500
			case "branch-" + empty.ID:
				rec.Run.Branch = empty.ID
			}
			saveReportRun(tx, repo.ID, id, ArrivalSubmitted, rec)
		}
		tx.DeleteExpiredGateRows(now.Add(2*gateRowRetention), 100)
	})
	c, _ := gateServer(t, s)
	sel := &GateReportRequest{View: ReportCoverage, DefaultBranch: "trunk"}
	var entries []CoverageEntry
	for range 6 {
		p := httpReport(t, c, Request{ID: repo.ID, Limit: 1, Report: sel})
		entries = append(entries, p.Coverage...)
		if p.Next == "" {
			break
		}
		sel.Cursor = p.Next
	}
	if len(entries) != 6 {
		t.Fatalf("%+v", entries)
	}
	e := entries[1]
	if e.Task != task.ID || !e.Measurement.Dirty || e.Baseline == nil || e.Baseline.Run != "base" || e.Points == nil || math.Abs(*e.Points+32.5) > 1e-10 {
		t.Errorf("comparison %+v", e)
	}
	if entries[3].Task != empty.ID || entries[3].Detail != NoTaskTotal {
		t.Errorf("missing task %+v", entries[3])
	}
	if entries[0].Measurement.Run != "future" || entries[2].Measurement.Run != "tied" || entries[4].Measurement.Scope == entries[5].Measurement.Scope {
		t.Errorf("series %+v", entries)
	}
}

func TestCoverageGaps(t *testing.T) {
	t.Parallel()
	for _, gap := range []string{NoBranch, NoBaseline, gate.ZeroTotal, gate.MixedUnits, gate.DifferentScope, gate.UnknownScope, ""} {
		t.Run("gap-"+gap, func(t *testing.T) {
			t.Parallel()
			s, now := retentionClock(t)
			repo, plan := repoPlan(t, s)
			task := newTask(t, s, repo.ID, plan.ID)
			branch := "release/stable"
			reportWrite(t, s, func(tx *Tx) {
				a, b := gateRecord("a", now.Add(-time.Hour)), gateRecord("b", *now)
				a.Run.Branch = branch
				switch gap {
				case NoBranch:
					branch = ""
				case NoBaseline:
					a.Run.Started = now.Add(time.Hour)
				case gate.ZeroTotal:
					a.Coverage[0].Covered, a.Coverage[0].Total = 0, 0
				case gate.MixedUnits:
					a.Coverage[0].Unit = gate.UnitLines
				case gate.DifferentScope:
					a.Packages = nil
				case gate.UnknownScope:
					b.Packages = nil
					b.Coverage = b.Coverage[:1]
				case "":
					a.Packages, b.Packages = nil, nil
				}
				saveReportRun(tx, repo.ID, "", ArrivalSubmitted, a)
				saveReportRun(tx, repo.ID, task.ID, ArrivalArchived, b)
			})
			out := call(t, s, op, Request{Op: "gate-report", ID: repo.ID, Report: &GateReportRequest{View: ReportCoverage, DefaultBranch: branch}}).Report
			e := out.Coverage[len(out.Coverage)-1]
			if e.Detail != gap || (e.Points == nil) != (gap != "") || gap == "" && e.Measurement.Evidence != gate.PackageCoverage {
				t.Errorf("want %q got %+v", gap, e)
			}
		})
	}
}

func TestGateAdoption(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	seedAdoption(t, s, now)
	c, _ := gateServer(t, s)
	sel := &GateReportRequest{}
	for i, want := range []string{NoCompletedPlan, CompletedWithoutRuns, SummaryOnly, ""} {
		res, err := c.Call(bg, Request{Op: "gate-adoption", Limit: 1, Report: sel})
		if err != nil {
			t.Fatal(err)
		}
		a := res.Report.Adoption[0]
		if a.Repo != fmt.Sprintf("r%d", i+1) || a.Detail != want || (res.Report.Next == "") != (i == 3) {
			t.Fatalf("%+v", res.Report)
		}
		if i == 3 {
			l := a.Lanes[1]
			if a.Plan != "p14" || len(a.Routes) != 2 || a.Routes[ArrivalArchived] != 1 || a.Routes[ArrivalSubmitted] != 1 || l.Highest != gate.LevelCoverage || l.Levels[gate.LevelCoverage][ArrivalArchived] != 1 || l.Levels[gate.LevelTests][ArrivalSubmitted] != 1 {
				t.Errorf("%+v", a)
			}
		}
		sel.Cursor = res.Report.Next
	}
}

func TestReportSelections(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	_, out := dispatch(t, s, task)
	c, _ := gateServer(t, s)
	worker := Client{URL: c.URL, Token: out.Credential}
	gateRefused(t, worker, Request{Op: "gate-adoption"}, 403)
	gateRefused(t, worker, Request{Op: "gate-report", ID: repo.ID, Report: &GateReportRequest{View: ReportCoverage}}, 403)
	gateRefused(t, c, Request{Op: "gate-adoption", ID: repo.ID}, 400)
	gateRefused(t, c, Request{Op: "gate-adoption", Limit: 101}, 400)
	for _, sel := range []GateReportRequest{{View: ReportCoverage, Host: "mac"}, {View: ReportCoverage, DefaultBranch: "a..b"}, {DefaultBranch: "trunk"}, {View: ReportCoverage, DefaultBranch: "release/.bad"}} {
		gateRefused(t, c, Request{Op: "gate-report", ID: repo.ID, Report: &sel}, 400)
	}
	page := httpReport(t, c, Request{ID: repo.ID, Report: &GateReportRequest{View: ReportCoverage}})
	if page.Detail != NoBranch || page.Window != 0 || page.Coverage[0].Detail != NoTaskTotal {
		t.Errorf("%+v", page)
	}
}

func TestCoverageBytes(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	second := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Other", Slug: "owner/other", Remote: "git@example.test:owner/other.git"}}).Item
	reportWrite(t, s, func(tx *Tx) {
		for i := range 22 {
			rec := gateRecord(fmt.Sprint(i), *now)
			rec.Run.Commit = strings.Repeat("x", 50000)
			saveReportRun(tx, repo.ID, "", ArrivalSubmitted, rec)
		}
	})
	c, _ := gateServer(t, s)
	sel := &GateReportRequest{View: ReportCoverage, DefaultBranch: "feat/x"}
	req := Request{Op: "gate-report", ID: repo.ID, Limit: 30, Report: sel}
	n := 0
	for i := range 3 {
		res, err := c.Call(context.Background(), req)
		if err != nil || len(Encode(res)) > 1<<20 {
			t.Fatalf("size %d err %v", len(Encode(res)), err)
		}
		n += len(res.Report.Coverage)
		sel.Cursor = res.Report.Next
		if i == 0 {
			gateRefused(t, c, Request{Op: "gate-report", ID: second.ID, Limit: 30, Report: sel}, 400)
		}
		if sel.Cursor == "" {
			break
		}
	}
	if n != 22 {
		t.Errorf("got %d", n)
	}
}

func seedAdoption(t *testing.T, s Service, now *time.Time) {
	reportWrite(t, s, func(tx *Tx) {
		for i := 1; i <= 4; i++ {
			repo := fmt.Sprintf("r%d", i)
			tx.PutItem(Item{ID: repo, Kind: "repo", Slug: "owner/" + repo})
			if i == 1 {
				continue
			}
			for _, prefix := range []string{"9", "1"} {
				plan := "p" + prefix + repo[1:]
				task := "t" + plan[1:]
				tx.PutItem(Item{ID: plan, Kind: "plan", Repo: repo, State: "done"})
				tx.AppendUpdate(op, Request{ID: plan}, "state", "done", *now)
				tx.PutItem(Item{ID: task, Kind: "task", Repo: repo, Plan: plan})
				if prefix == "9" {
					saveReportRun(tx, repo, task, ArrivalArchived, gateRecord("old", *now))
					continue
				}
				tx.AppendUpdate(op, Request{ID: "p9" + repo[1:]}, "tell", "late", *now)
				saveReportRun(tx, repo, "", ArrivalSubmitted, gateRecord("orphan", *now))
				if i == 2 {
					continue
				}
				rec := gateRecord("summary", *now)
				rec.Lanes[1].Level = gate.LevelLane
				rec.Packages, rec.Tests, rec.Coverage = nil, nil, nil
				saveReportRun(tx, repo, task, ArrivalSummary, rec)
				if i == 3 {
					continue
				}
				rec = gateRecord("summary", *now)
				rec.Run.Result = gate.Fail
				saveReportRun(tx, repo, task, ArrivalArchived, rec)
				rec.Run.Run = "another"
				rec.Coverage = nil
				rec.Lanes[1].Level = gate.LevelTests
				saveReportRun(tx, repo, task, ArrivalSubmitted, rec)
			}
		}
	})
}

func TestLatestMatchingZeroTotalStopsBaselineSearch(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	reportWrite(t, s, func(tx *Tx) {
		for i, name := range []string{"older", "zero", "different", "task"} {
			rec := gateRecord(name, now.Add(time.Duration(i)*time.Hour))
			rec.Run.Branch = "trunk"
			rec.Coverage[0].Covered, rec.Coverage[0].Total = 6, 10
			id := ""
			switch name {
			case "zero", "different":
				rec.Coverage[0].Covered, rec.Coverage[0].Total = 0, 0
				if name == "different" {
					rec.Packages[0].Name = "other"
				}
			case "task":
				rec.Coverage[0].Covered = 8
				rec.Run.Branch, id = "feature", task.ID
			}
			saveReportRun(tx, repo.ID, id, ArrivalSubmitted, rec)
		}
	})
	page := call(t, s, op, Request{Op: "gate-report", ID: repo.ID, Report: &GateReportRequest{View: ReportCoverage, DefaultBranch: "trunk"}}).Report
	e := page.Coverage[len(page.Coverage)-1]
	if e.Task != task.ID || e.Baseline == nil || e.Baseline.Run != "zero" || e.Detail != gate.ZeroTotal || e.Points != nil {
		t.Fatalf("comparison %+v", e)
	}
}
