package control

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// mixedLanes are a mixed gate's lanes: a and b in parallel, 8 s and 5 s,
// then c alone for 4 s, all passing.
func mixedLanes() []gate.SummaryLane {
	return []gate.SummaryLane{{Lane: "a", Passed: true, Seconds: 8}, {Lane: "b", Passed: true, Seconds: 5}, {Lane: "c", Passed: true, Seconds: 4}}
}

// mixedRecord is a passing record of owner/demo on mac of the mixed gate,
// lasting seconds, which ended at load 0.2 on 2 CPUs.
func mixedRecord(run string, started time.Time, seconds float64) gate.Record {
	rec := gate.Record{Run: gate.Run{Run: run, Repo: "owner/demo", Host: "mac", OS: "linux", CPUs: 2, Lanes: "a,b,c", Started: started,
		Seconds: seconds, Result: gate.Pass, Load1: 0.2, Writer: "test"}}
	for _, l := range mixedLanes() {
		rec.Lanes = append(rec.Lanes, gate.Lane{Name: l.Lane, Seconds: l.Seconds, Result: gate.Pass, Level: gate.LevelLane})
	}
	return rec
}

// A run's measured wall time, not its longest lane, bounds it: a sample
// and a concurrent run in its last four seconds belong to the 12 s run
// and not to the 8 s one, its sealing waits for its true end, and the
// gate-runs read (engine gate runs) and the runs and trend views (engine
// timings and the dashboard) all give the stored seconds.
func TestAMeasuredRunsWallTimeBoundsItsLoadOverlapsAndSealing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		seconds  float64
		peak     float64
		overlaps int
		sealed   int
	}{{12, 3, 1, 0}, {8, 0.1, 0, 1}} {
		s, now := retentionClock(t)
		repo, _ := repoPlan(t, s)
		started := now.Add(-gate.SealAfter - 10*time.Second)
		for _, sample := range []LoadSample{{Host: "mac", At: started.Add(-30 * time.Second), Load1: 0.2, CPUs: 2},
			{Host: "mac", At: started.Add(10 * time.Second), Load1: 6, CPUs: 2}} {
			if err := s.SawLoad([]LoadSample{sample}); err != nil {
				t.Fatal(err)
			}
		}
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, mixedRecord("main", started, c.seconds))})
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, mixedRecord("beside", started.Add(10*time.Second), 12))})
		got := gateRun(t, s, repo.ID, "main")
		if got.Run.Seconds != c.seconds || got.Load.Peak != c.peak || got.Overlaps != c.overlaps {
			t.Errorf("%vs: seconds %v, peak %v, overlaps %d; want peak %v, overlaps %d", c.seconds, got.Run.Seconds, got.Load.Peak, got.Overlaps, c.peak, c.overlaps)
		}
		if n, err := s.SealGateRuns(); err != nil || n != c.sealed {
			t.Errorf("%vs: sealed %d, %v; want %d", c.seconds, n, err, c.sealed)
		}
		runs := report(t, s, repo.ID, GateReportRequest{Host: "mac"}, 0).Runs
		trend := report(t, s, repo.ID, GateReportRequest{View: ReportTrend, Key: "run"}, 0).Trend
		lane := report(t, s, repo.ID, GateReportRequest{View: ReportTrend, Key: "lane:a"}, 0).Trend
		if len(runs) != 2 || runs[1].Run != "main" || runs[1].Seconds != c.seconds || len(trend) != 2 || *trend[0].Seconds != c.seconds || *lane[0].Seconds != 8 {
			t.Errorf("%vs: the runs view %+v, the run's trend %+v, lane a's %+v", c.seconds, runs, trend, lane)
		}
	}
}

// An attempt's run summary builds its run with the measured wall time and
// the outer failure it states, once however often it is posted, until its
// record replaces it; an older host's summary keeps the longest lane; a
// summary no run can be is logged and skipped; and a summary beside its
// archived record builds nothing.
func TestASummaryBuiltRunTakesItsElapsedTimeAndResult(t *testing.T) {
	t.Parallel()
	s := service(t)
	var mu sync.Mutex
	var logged []string
	s.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, out := dispatch(t, s, task)
	at := *out.Attempt
	t0 := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	elapsed, short := 12.0, 7.0
	upload := func(up ArchiveUpload) {
		t.Helper()
		if err := s.RecordArchive(at.ID, up); err != nil {
			t.Fatal(err)
		}
	}
	measured := &gate.Summary{Started: t0, Lanes: mixedLanes(), Elapsed: &elapsed, Result: gate.Fail}
	upload(ArchiveUpload{Gates: measured})
	upload(ArchiveUpload{Gates: measured})
	upload(ArchiveUpload{Gates: &gate.Summary{Started: t0.Add(time.Minute), Lanes: mixedLanes()}})
	upload(ArchiveUpload{Gates: &gate.Summary{Started: t0.Add(2 * time.Minute), Lanes: mixedLanes(), Elapsed: &short}})
	archived := mixedRecord("archived", t0.Add(3*time.Minute), 12)
	upload(ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "gate-runs/archived.jsonl", encoded(t, archived))},
		Gates: &gate.Summary{Started: archived.Run.Started, Lanes: mixedLanes(), Elapsed: &elapsed}})

	built, rows, ok := storedGate(t, s, repo.ID, summaryRunID(at.ID, t0))
	if !ok || built.Run.Seconds != 12 || built.Run.Result != gate.Fail || len(rows.Lanes) != 3 || rows.Lanes[0].Result != gate.Pass {
		t.Errorf("the measured summary's run: %+v, lanes %+v", built.Run, rows.Lanes)
	}
	if legacy, _, ok := storedGate(t, s, repo.ID, summaryRunID(at.ID, t0.Add(time.Minute))); !ok || legacy.Run.Seconds != 8 || legacy.Run.Result != gate.Pass {
		t.Errorf("the older host's summary's run: %+v", legacy.Run)
	}
	if _, _, ok := storedGate(t, s, repo.ID, summaryRunID(at.ID, t0.Add(2*time.Minute))); ok {
		t.Error("a summary shorter than its longest lane built a run")
	}
	if got, _, ok := storedGate(t, s, repo.ID, "archived"); !ok || got.Arrival != ArrivalArchived || got.Run.Seconds != 12 {
		t.Errorf("the archived record: %+v", got)
	}
	if runs, _ := gateRunCount(t, s); runs != 3 {
		t.Errorf("%d runs, want the measured, the older and the archived", runs)
	}
	mu.Lock()
	if all := strings.Join(logged, "\n"); !strings.Contains(all, "skipped: the run elapsed 7s is shorter than its longest lane, 8s") {
		t.Errorf("the log:\n%s", all)
	}
	mu.Unlock()

	rec := mixedRecord("submitted", t0, 12)
	rec.Run.Result = gate.Fail
	call(t, s, worker, Request{Op: "gate-submit", Body: encoded(t, rec)})
	if _, _, ok := storedGate(t, s, repo.ID, summaryRunID(at.ID, t0)); ok {
		t.Error("the summary-built run outlived its record")
	}
	if got, _, ok := storedGate(t, s, repo.ID, "submitted"); !ok || got.Run.Seconds != 12 || got.Run.Result != gate.Fail || got.Attempt != at.ID {
		t.Errorf("the record: %+v", got)
	}
}

// gate-submit refuses a record shorter than one of its lanes, or passing
// with a failed lane, and stores nothing.
func TestASubmittedRecordCannotHideItsLanes(t *testing.T) {
	t.Parallel()
	s := service(t)
	repoPlan(t, s)
	started := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	short := mixedRecord("short", started, 7)
	hidden := mixedRecord("hidden", started, 12)
	hidden.Lanes[1].Result = gate.Fail
	for _, rec := range []gate.Record{short, hidden} {
		reject(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)}, 400)
	}
	if runs, _ := gateRunCount(t, s); runs != 0 {
		t.Errorf("%d runs stored", runs)
	}
}
