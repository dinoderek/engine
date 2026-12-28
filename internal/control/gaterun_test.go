package control

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// gateRecord is a valid record of owner/demo with a row of every kind.
func gateRecord(run string, started time.Time) gate.Record {
	cpus, drift := 2, 25.0
	return gate.Record{
		Run: gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: run, Repo: "owner/demo", Host: "mac", OS: "darwin", CPUs: cpus,
			Commit: "c27abec", Branch: "feat/x", Lanes: "lint,unit", Started: started, Seconds: 84.2, Result: gate.Pass, Load1: 3.1,
			Top: []gate.Process{{PID: 42, Command: "go", CPU: 99}}, Rules: gate.Rules{DriftPercent: &drift},
			Unread: []gate.Unread{{Lane: "lint", Path: "lint.json", Reason: "no such file or directory"}}, Writer: "0.27.0"},
		Lanes: []gate.Lane{{Kind: gate.KindLane, Name: "lint", Seconds: 3.1, Result: gate.Pass, Level: gate.LevelLane},
			{Kind: gate.KindLane, Name: "unit", Seconds: 84.2, Result: gate.Pass, Level: gate.LevelCoverage}},
		Packages: []gate.Package{{Kind: gate.KindPackage, Lane: "unit", Name: "internal/cli", Seconds: 41, Result: gate.Pass}},
		Tests: []gate.Test{{Kind: gate.KindTest, Lane: "unit", Name: "internal/cli TestRun/sub", Seconds: 1.9, Result: gate.Pass},
			{Kind: gate.KindTest, Lane: "unit", Name: "internal/cli TestOther", Seconds: 0.2, Result: gate.Fail}},
		Coverage: []gate.Coverage{
			{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopeTotal, Unit: gate.UnitStatements, Covered: 812, Total: 960},
			{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopePackage, Name: "internal/cli", Unit: gate.UnitStatements, Covered: 80, Total: 96},
			{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopeFile, Name: "internal/cli/cli.go", Unit: gate.UnitStatements, Covered: 8, Total: 9},
		},
	}
}

// withoutFacts is run without the load facts and judgement a reply computes.
func withoutFacts(run StoredGateRun) StoredGateRun {
	run.Load, run.Judgement = nil, nil
	return run
}

func encoded(t *testing.T, rec gate.Record) string {
	t.Helper()
	data, err := gate.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// storedGate is the repository's run and its rows as stored, if any.
func storedGate(t *testing.T, s Service, repo, run string) (StoredGateRun, gate.Record, bool) {
	t.Helper()
	var got StoredGateRun
	var rec gate.Record
	var ok bool
	if err := s.Store.Read(context.Background(), func(tx *Tx) error {
		got, ok = tx.GateRunOf(repo, run)
		rec = tx.GateRecordOf(repo, run)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return got, rec, ok
}

// gateRunCount is how many runs are stored, and how many rows of them, in
// gate_rows and in blocks.
func gateRunCount(t *testing.T, s Service) (runs, rows int) {
	t.Helper()
	for query, n := range map[string]*int{"SELECT count(*) AS n FROM gate_runs": &runs,
		"SELECT (SELECT count(*) FROM gate_rows)+(SELECT COALESCE(sum(count),0) FROM gate_blocks) AS n": &rows} {
		out, err := s.Store.sql(query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fmt.Sscanf(string(out), `[{"n":%d}]`, n); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	return runs, rows
}

// A submitted record is stored whole: its run row as it came, with the
// repository, arrival and time the server adds, and every row in order.
func TestASubmittedRecordIsReadBackWhole(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	rec := gateRecord("20261107T085000Z-4f2a", time.Date(2026, 11, 7, 8, 50, 0, 0, time.UTC))
	out := call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)})
	if out.Gate == nil || out.Gate.Run.Run != rec.Run.Run || out.Gate.Arrival != ArrivalSubmitted {
		t.Fatalf("the reply's run: %+v", out.Gate)
	}
	got, rows, ok := storedGate(t, s, repo.ID, rec.Run.Run)
	if !ok {
		t.Fatal("the run was not stored")
	}
	want := StoredGateRun{Run: rec.Run, RepoID: repo.ID, Arrival: ArrivalSubmitted, Stored: s.now()}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the stored run:\n got %+v\nwant %+v", got, want)
	}
	if out.Gate.Judgement == nil || out.Gate.Load == nil {
		t.Errorf("the reply's judgement: %+v, want load facts", out.Gate.Judgement)
	}
	if reply := withoutFacts(*out.Gate); !reflect.DeepEqual(reply, want) {
		t.Errorf("the reply:\n got %+v\nwant %+v", reply, want)
	}
	rows.Run = got.Run
	if encoded(t, rows) != encoded(t, rec) {
		t.Errorf("the record read back:\n%s\nwant\n%s", encoded(t, rows), encoded(t, rec))
	}
}

// Ingesting the same run again, by any route, changes nothing: the first
// copy stays, with its arrival and stored time.
func TestTheSameRunTwiceStoresOneRun(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	rec := gateRecord("run-1", now.Add(-time.Hour))
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)})
	first, _, _ := storedGate(t, s, repo.ID, "run-1")
	runs, rows := gateRunCount(t, s)
	*now = now.Add(time.Minute)
	changed := rec
	changed.Run.Seconds = 99
	again := call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, changed)})
	if !reflect.DeepEqual(withoutFacts(*again.Gate), first) {
		t.Errorf("a second submit's reply:\n got %+v\nwant %+v", *again.Gate, first)
	}
	at := endedAttempt(t, s, repo.ID, approve(t, s, plan).ID, "")
	if err := s.RecordArchive(at.ID, ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "gate-runs/run-1.jsonl", encoded(t, changed))}}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := storedGate(t, s, repo.ID, "run-1"); !reflect.DeepEqual(got, first) {
		t.Errorf("after the same run again:\n got %+v\nwant %+v", got, first)
	}
	if r, n := gateRunCount(t, s); r != runs || n != rows {
		t.Errorf("%d runs and %d rows, want %d and %d", r, n, runs, rows)
	}
}

// A run summary naming a gate run with no record stores one built from it,
// once however often it is posted, until the record of the same attempt
// and start replaces it.
func TestASummaryBuiltRunIsReplacedByItsRecord(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, out := dispatch(t, s, task)
	at := *out.Attempt
	editAttempt(t, s.Store, at.ID, func(a *Attempt) { a.Branch = "feat/x" })
	started := time.Date(2026, 11, 7, 8, 30, 0, 0, time.FixedZone("east", 3600))
	summary := &gate.Summary{Started: started, Lanes: []gate.SummaryLane{
		{Lane: "unit", Passed: true, Seconds: 61.5}, {Lane: "lint", Passed: true, Seconds: 2}, {Lane: "lint", Passed: false, Seconds: 3.1}}}
	for range 2 {
		if err := s.RecordArchive(at.ID, ArchiveUpload{Gates: summary}); err != nil {
			t.Fatal(err)
		}
	}
	id := summaryRunID(at.ID, started)
	built, rows, ok := storedGate(t, s, repo.ID, id)
	if !ok {
		t.Fatal("no run was built from the summary")
	}
	wantRun := gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: id, Repo: "owner/demo", Host: "devbox", Branch: "feat/x",
		Lanes: "lint,unit", Started: started.UTC(), Seconds: 61.5, Result: gate.Fail, Top: []gate.Process{}, Writer: summaryWriter}
	want := StoredGateRun{Run: wantRun, RepoID: repo.ID, Arrival: ArrivalSummary, Task: task.ID, Attempt: at.ID, Stored: s.now()}
	if !reflect.DeepEqual(built, want) {
		t.Errorf("the built run:\n got %+v\nwant %+v", built, want)
	}
	wantLanes := []gate.Lane{{Kind: gate.KindLane, Name: "unit", Seconds: 61.5, Result: gate.Pass, Level: gate.LevelLane},
		{Kind: gate.KindLane, Name: "lint", Seconds: 3.1, Result: gate.Fail, Level: gate.LevelLane}}
	if !reflect.DeepEqual(rows.Lanes, wantLanes) {
		t.Errorf("the built lanes: %+v", rows.Lanes)
	}
	if runs, _ := gateRunCount(t, s); runs != 1 {
		t.Fatalf("%d runs after the summary twice, want 1", runs)
	}
	rec := gateRecord("20261107T073000Z-77aa", started)
	call(t, s, worker, Request{Op: "gate-submit", Body: encoded(t, rec)})
	if _, _, ok := storedGate(t, s, repo.ID, id); ok {
		t.Error("the summary-built run outlived its record")
	}
	if got, _, ok := storedGate(t, s, repo.ID, rec.Run.Run); !ok || got.Arrival != ArrivalSubmitted || got.Attempt != at.ID {
		t.Errorf("the record: %+v, %v", got, ok)
	}
	// A summary posted after its record builds nothing.
	if err := s.RecordArchive(at.ID, ArchiveUpload{Gates: summary}); err != nil {
		t.Fatal(err)
	}
	if runs, _ := gateRunCount(t, s); runs != 1 {
		t.Errorf("%d runs after the summary again, want 1", runs)
	}
}

// A run's test rows and file coverage rows are deleted 90 days after the
// server stored it, by any write; its run, lane, package, total and
// package coverage rows are kept.
func TestRetentionDeletesOnlyTestAndFileRowsAfterNinetyDays(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	t0 := *now
	rec := gateRecord("old", t0.Add(-time.Hour))
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)})
	*now = t0.Add(90*day - time.Second)
	call(t, s, op, Request{Op: "say", ID: plan.ID, Body: "just under", Key: "under"})
	if _, rows, _ := storedGate(t, s, repo.ID, "old"); len(rows.Tests) != 2 || len(rows.Coverage) != 3 {
		t.Fatalf("rows just under 90 days: %+v", rows)
	}
	*now = t0.Add(90*day + time.Second)
	call(t, s, op, Request{Op: "say", ID: plan.ID, Body: "just over", Key: "over"})
	run, rows, ok := storedGate(t, s, repo.ID, "old")
	if !ok || run.Run.Run != "old" {
		t.Fatalf("the run went: %+v", run)
	}
	rows.Run = run.Run
	want := rec
	want.Tests, want.Coverage = nil, rec.Coverage[:2]
	if encoded(t, rows) != encoded(t, want) {
		t.Errorf("rows after 90 days:\n%s\nwant\n%s", encoded(t, rows), encoded(t, want))
	}
}

// The sweep deletes at most its limit of the rows not in blocks, soonest
// expired first.
func TestTheGateRowSweepIsBounded(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	t0 := *now
	err := s.Store.Write(context.Background(), func(tx *Tx) error {
		for i, id := range []string{"a", "b"} {
			rec := gateRecord(id, t0)
			tx.PutGateRun(StoredGateRun{Run: rec.Run, RepoID: repo.ID, Arrival: ArrivalSubmitted, Stored: t0}, rec, t0.Add(time.Duration(i)*time.Hour))
			storeAsRows(tx, repo.ID, id)
			tx.exec("UPDATE gate_rows SET expires=? WHERE run=? AND expires IS NOT NULL", t0.Add(time.Duration(i)*time.Hour).Format(timeLayout), id)
		}
		if n := tx.DeleteExpiredGateRows(t0.Add(2*time.Hour), 3); n != 3 {
			t.Errorf("deleted %d, want 3", n)
		}
		return tx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, rows, _ := storedGate(t, s, repo.ID, "a"); len(rows.Tests)+len(rows.Coverage) != 2 {
		t.Errorf("run a kept %+v, want its total and package coverage only", rows)
	}
	if _, rows, _ := storedGate(t, s, repo.ID, "b"); len(rows.Tests) != 2 || len(rows.Coverage) != 3 {
		t.Errorf("run b kept %+v, want every row", rows)
	}
}

// A current database from before the gate tables gains them on open and
// keeps its records.
func TestADatabaseWithoutGateRunsGainsTheTables(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	s := Service{Store: openAt(t, path), Now: fixtureNow}
	repoPlan(t, s)
	want := mustSnapshot(t, s)
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	rawSQL(t, path, "DROP TABLE gate_runs; DROP TABLE gate_rows; DROP TABLE gate_blocks")
	s.Store = openAt(t, path)
	got := mustSnapshot(t, s)
	got.store, want.store = nil, nil
	if fingerprint(got) != fingerprint(want) {
		t.Fatalf("records changed on gaining the tables\n got %s\nwant %s", Encode(got), Encode(want))
	}
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, gateRecord("r", fixtureNow()))})
	if runs, rows := gateRunCount(t, s); runs != 1 || rows != 8 {
		t.Errorf("%d runs and %d rows on the gained tables, want 1 and 8", runs, rows)
	}
}
