package control

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// A run summary builds no run when the server has a record of its gate
// run without the attempt: one the operator submitted from the attempt's
// host, or one its own upload holds.
func TestASummaryBuildsNoRunForAGateRunWithARecord(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	started := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	summary := &gate.Summary{Started: started, Lanes: []gate.SummaryLane{{Lane: "unit", Passed: true, Seconds: 9}}}

	submittedHere := gateRecord("submitted", started)
	submittedHere.Run.Host = "devbox"
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, submittedHere)})
	first := endedAttempt(t, s, repo.ID, plan.ID, "")
	if err := s.RecordArchive(first.ID, ArchiveUpload{Gates: summary}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := storedGate(t, s, repo.ID, summaryRunID(first.ID, started)); ok {
		t.Error("a summary built a run the operator's record already holds")
	}

	later := started.Add(time.Hour)
	held := gateRecord("held", later)
	held.Run.Host = "another-name"
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, held)})
	second := endedAttempt(t, s, repo.ID, plan.ID, "")
	up := ArchiveUpload{Files: []ArchiveBlob{blobOf(t, GateRunDir+"held.jsonl", encoded(t, held))},
		Gates: &gate.Summary{Started: later, Lanes: summary.Lanes}}
	if err := s.RecordArchive(second.ID, up); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := storedGate(t, s, repo.ID, summaryRunID(second.ID, later)); ok {
		t.Error("a summary built a run its own upload holds a record of")
	}
	// On another host, the same start is another gate run.
	third := endedAttempt(t, s, repo.ID, plan.ID, "")
	editAttempt(t, s.Store, third.ID, func(a *Attempt) { a.Host = "mac" })
	if err := s.RecordArchive(third.ID, ArchiveUpload{Gates: summary}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := storedGate(t, s, repo.ID, summaryRunID(third.ID, started)); !ok {
		t.Error("a summary from another host built no run")
	}
}

// A record whose run row, lanes and totals pass their bound is refused, so
// every stored run fits a read's reply; a read leaves out the older runs
// past the reply's bound, and says so.
func TestAGateRunsReplyIsBounded(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	t0 := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	bloated := gateRecord("bloated", t0)
	bloated.Run.Top = []gate.Process{{PID: 1, Command: strings.Repeat("x", maxRunHead), CPU: 1}}
	_, err := s.Execute(op, Request{Op: "gate-submit", Key: "bloated", Body: encoded(t, bloated)})
	if p, ok := errors.AsType[*Problem](err); !ok || p.Status != 400 || !strings.Contains(p.Message, "over the 65536") {
		t.Fatalf("a bloated run: %v", err)
	}
	n := 0
	for i := range 40 {
		rec := gateRecord(strings.Repeat("r", 3)+string(rune('a'+i%26))+string(rune('a'+i/26)), t0.Add(time.Duration(i)*time.Minute))
		rec.Run.Top = []gate.Process{{PID: 1, Command: strings.Repeat("y", maxRunHead/2), CPU: 1}}
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)})
		n++
	}
	out := call(t, s, op, Request{Op: "gate-runs", ID: repo.ID})
	if !out.GateRunsCut || len(out.GateRuns) == 0 || len(out.GateRuns) >= n || len(Encode(out.GateRuns)) > gateRunsReply {
		t.Errorf("a read of %d large runs: %d runs, cut %v, %d bytes", n, len(out.GateRuns), out.GateRunsCut, len(Encode(out.GateRuns)))
	}
	if !out.GateRuns[0].Run.Started.Equal(t0.Add(39 * time.Minute)) {
		t.Errorf("the reply does not start at the newest run: %s", out.GateRuns[0].Run.Started)
	}
	if small := call(t, s, op, Request{Op: "gate-runs", ID: repo.ID, Limit: 2}); small.GateRunsCut || len(small.GateRuns) != 2 {
		t.Errorf("a read within the bound: %d runs, cut %v", len(small.GateRuns), small.GateRunsCut)
	}
}

// A lane with coverage in lines and branches, as lcov gives it, reads back
// both totals, and its package rows outlive the 90-day sweep while its
// file rows do not.
func TestLineAndBranchCoverageIsStoredAndKept(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	rec := gateRecord("lcov", now.Add(-time.Hour))
	rec.Tests = nil
	rec.Lanes[1].Level = gate.LevelCoverage
	rec.Coverage = nil
	for _, unit := range []string{gate.UnitLines, gate.UnitBranches} {
		rec.Coverage = append(rec.Coverage,
			gate.Coverage{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopeTotal, Unit: unit, Covered: 4, Total: 5},
			gate.Coverage{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopePackage, Name: "src", Unit: unit, Covered: 4, Total: 5},
			gate.Coverage{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopeFile, Name: "src/a.ts", Unit: unit, Covered: 4, Total: 5})
	}
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)})
	runs := call(t, s, op, Request{Op: "gate-runs", ID: repo.ID}).GateRuns
	if len(runs) != 1 || len(runs[0].Coverage) != 2 || runs[0].Coverage[0].Unit != gate.UnitLines || runs[0].Coverage[1].Unit != gate.UnitBranches {
		t.Fatalf("the read's totals: %+v", runs)
	}
	*now = now.Add(91 * day)
	call(t, s, op, Request{Op: "say", ID: plan.ID, Body: "later", Key: "later"})
	_, rows, _ := storedGate(t, s, repo.ID, "lcov")
	var scopes []string
	for _, c := range rows.Coverage {
		scopes = append(scopes, c.Scope+" "+c.Unit)
	}
	if got := strings.Join(scopes, ", "); got != "total lines, package lines, total branches, package branches" {
		t.Errorf("coverage after 90 days: %s", got)
	}
}
