package control

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// judgedRecord is a passing run of owner/demo on mac, 2 CPUs, its unit
// lane, its longest, taking unit seconds, that ended at load 0.2.
func judgedRecord(run string, started time.Time, unit float64) gate.Record {
	rec := gateRecord(run, started)
	rec.Run.Seconds, rec.Run.Load1, rec.Run.Top, rec.Run.Rules = unit, 0.2, nil, gate.Rules{}
	rec.Lanes[1].Seconds = unit
	return rec
}

// sampled stores a calm sample of mac 30 s before started, and 50 and 100 s
// after.
func sampled(t *testing.T, s Service, started time.Time) {
	t.Helper()
	var samples []LoadSample
	for _, at := range []time.Duration{-30, 50, 100} {
		samples = append(samples, LoadSample{Host: "mac", At: started.Add(at * time.Second), Load1: 0.2, CPUs: 2})
	}
	for _, sample := range samples {
		if err := s.SawLoad([]LoadSample{sample}); err != nil {
			t.Fatal(err)
		}
	}
}

// gateRun is the repository's run as a gate-runs read returns it.
func gateRun(t *testing.T, s Service, repo, run string) StoredGateRun {
	t.Helper()
	for _, r := range call(t, s, op, Request{Op: "gate-runs", ID: repo}).GateRuns {
		if r.Run.Run == run {
			return r
		}
	}
	t.Fatalf("no run %s in the read", run)
	return StoredGateRun{}
}

// facts are a run's load facts and judgement, encoded.
func facts(run StoredGateRun) string {
	return string(Encode([]any{run.Load, run.Judgement}))
}

func TestSealedFactsOutliveSamplesAndLateOverlap(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	started := now.Add(-time.Hour)
	sampled(t, s, started)
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("run-1", started, 110))})
	before := gateRun(t, s, repo.ID, "run-1")
	if j := before.Judgement; j == nil || before.Load.Samples != 2 || !before.Sealed.IsZero() {
		t.Fatalf("an unsealed run from its samples: %+v, load %+v", before.Judgement, before.Load)
	}
	if n, err := s.SealGateRuns(); err != nil || n != 1 {
		t.Fatalf("sealed %d, %v; want 1", n, err)
	}
	if err := s.Store.Write(context.Background(), func(tx *Tx) error {
		tx.DeleteLoadSamplesBefore(now.Add(time.Hour), 100)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	sealed := gateRun(t, s, repo.ID, "run-1")
	if !sealed.Sealed.Equal(*now) || facts(sealed) != facts(before) {
		t.Errorf("sealed, without its samples:\n got %s\nwant %s", facts(sealed), facts(before))
	}
	if n, _ := s.SealGateRuns(); n != 0 {
		t.Errorf("a second pass sealed %d", n)
	}
	raw := func() string {
		var data string
		if err := s.Store.Read(context.Background(), func(tx *Tx) error {
			return tx.q.QueryRowContext(tx.ctx, "SELECT data FROM gate_runs WHERE repo=? AND run='run-1'", repo.ID).Scan(&data)
		}); err != nil {
			t.Fatal(err)
		}
		return data
	}
	row := raw()
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("run-2", started.Add(time.Minute), 110))})
	late := gateRun(t, s, repo.ID, "run-1")
	if late.Overlaps != 1 || gateRun(t, s, repo.ID, "run-2").Overlaps != 1 || row != raw() || strings.Contains(row, "overlaps") || facts(late) != facts(before) {
		t.Errorf("late overlap: %+v", late)
	}
}

func TestSealingWaitsFiveMinutesAndIncludesLateSamples(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	recent := now.Add(-6 * time.Minute)
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("recent", recent, 110))})
	sampled(t, s, recent)
	if got := gateRun(t, s, repo.ID, "recent"); got.Load.Baseline == nil || got.Load.Samples != 2 {
		t.Errorf("an unsealed run stored with no sample before it, samples stored later: %+v %+v", got.Judgement, got.Load)
	}
	if n, _ := s.SealGateRuns(); n != 0 {
		t.Fatalf("sealed %d runs that ended four minutes ago", n)
	}
	*now = now.Add(time.Minute)
	if n, _ := s.SealGateRuns(); n != 1 {
		t.Fatalf("sealed %d runs that ended five minutes ago", n)
	}
	if got := gateRun(t, s, repo.ID, "recent"); got.Load.Baseline == nil || got.Sealed.IsZero() {
		t.Errorf("a run once sealed: %+v", got)
	}
}

func TestDriftIsAgainstPassingRunsOfTheSameLanesAndPackages(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repoPlan(t, s)
	t0 := now.Add(-3 * time.Hour)
	submit := func(run string, started time.Time, unit float64, edit func(*gate.Record)) StoredGateRun {
		rec := judgedRecord(run, started, unit)
		if edit != nil {
			edit(&rec)
		}
		return *call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)}).Gate
	}
	for i := range 4 {
		submit("base-"+string(rune('a'+i)), t0.Add(time.Duration(i)*10*time.Minute), 100+float64(i), nil)
	}
	submit("failed", t0.Add(50*time.Minute), 100, func(r *gate.Record) { r.Run.Result = gate.Fail })
	submit("other-lanes", t0.Add(60*time.Minute), 100, func(r *gate.Record) { r.Run.Lanes, r.Lanes = "unit", r.Lanes[1:] })

	narrowed := submit("narrowed", t0.Add(75*time.Minute), 60, func(r *gate.Record) { r.Packages[0].Name = "internal/gate" })
	if narrowed.Judgement.Baseline != 0 {
		t.Errorf("a run of other packages after four full runs: %+v", narrowed.Judgement)
	}
	few := submit("few", t0.Add(80*time.Minute), 150, nil)
	if few.Judgement.Baseline != 4 || few.Judgement.Drift != nil {
		t.Errorf("with four baseline runs: %+v", few.Judgement)
	}
	slow := submit("slow", t0.Add(90*time.Minute), 150, nil)
	want := []gate.Drift{{Kind: gate.KindRun, Seconds: 150, Baseline: 101, Runs: 5}, {Kind: gate.KindLane, Name: "unit", Seconds: 150, Baseline: 101, Runs: 5}}
	if slow.Judgement.Baseline != 5 || !reflect.DeepEqual(slow.Judgement.Drift, want) {
		t.Errorf("with the slow run among five baseline runs: %+v, want drift %+v", slow.Judgement, want)
	}
	busy := submit("busy", t0.Add(91*time.Minute), 150, func(r *gate.Record) { r.Run.Load1 = 9 })
	missing := submit("missing", t0.Add(100*time.Minute), 150, func(r *gate.Record) { r.Run.CPUs, r.Run.Load1 = 0, 0 })
	failed := submit("failure", t0.Add(110*time.Minute), 150, func(r *gate.Record) { r.Run.Result = gate.Fail })
	later := submit("later", t0.Add(120*time.Minute), 100, nil)
	if busy.Overlaps != 1 || busy.Load.Peak != 4.5 || len(busy.Judgement.Drift) == 0 || missing.Load.End != nil || len(missing.Judgement.Drift) == 0 || len(failed.Judgement.Drift) != 0 || later.Judgement.Baseline != 8 {
		t.Errorf("busy %v missing %v failed %v later %v", facts(busy), facts(missing), facts(failed), facts(later))
	}
}

func TestReadLegacySealedRun(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/db"
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Write(context.Background(), func(tx *Tx) error {
		tx.exec(`INSERT INTO gate_runs(repo,run,started,attempt,data) VALUES('r','id','','',?)`, `{"no_baseline":true,"sealed":"2026-01-01T00:00:00Z","load":{"peak":2},"judgement":{"verdict":"quiet","reasons":["old"],"baseline_runs":6,"drift":[{"kind":"run"}]}}`)
		return tx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err = db.Read(context.Background(), func(tx *Tx) error {
		run, ok := tx.GateRunOf("r", "id")
		got := newGateJudge(tx).judged(run)
		data := string(Encode(got))
		if !ok || got.Judgement.Baseline != 6 || len(got.Judgement.Drift) != 1 || strings.Contains(data, "verdict") || strings.Contains(data, "reasons") || strings.Contains(data, "no_baseline") {
			t.Errorf("read %s", data)
		}
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryPagesPastOtherKeysAndOverlapIgnoresRepository(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	start := now.Add(-time.Hour)
	if err := s.Store.Write(context.Background(), func(tx *Tx) error {
		put := func(id string, rec gate.Record) {
			tx.PutGateRun(StoredGateRun{RepoID: id, Run: rec.Run, Stored: *now}, rec, now.Add(time.Hour))
		}
		put(repo.ID, judgedRecord("base", start.Add(-time.Hour), 100))
		for i := range 201 {
			rec := judgedRecord(fmt.Sprint(i), start.Add(-10*time.Minute), 100)
			rec.Packages[0].Name = "different"
			put(repo.ID, rec)
		}
		put("another", judgedRecord("same", start, 100))
		put("another", judgedRecord("adjacent", start.Add(100*time.Second), 100))
		other := judgedRecord("other-host", start, 100)
		other.Run.Host = "linux"
		put("another", other)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	got := call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("same", start, 100))}).Gate
	if got.Overlaps != 1 || got.Judgement.Baseline != 1 {
		t.Errorf("overlaps %d judgement %+v", got.Overlaps, got.Judgement)
	}
}
