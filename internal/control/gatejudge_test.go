package control

import (
	"context"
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

// A run is judged from the samples stored around it. Once sealed, deleting
// the samples leaves its verdict as it was, and only a run ingested later
// that overlaps it turns it contended.
func TestASealedVerdictOutlivesItsSamples(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	started := now.Add(-time.Hour)
	sampled(t, s, started)
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("run-1", started, 110))})
	before := gateRun(t, s, repo.ID, "run-1")
	if j := before.Judgement; j == nil || j.Verdict != gate.Quiet || before.Load.Samples != 2 || !before.Sealed.IsZero() {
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
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("run-2", started.Add(time.Minute), 110))})
	late := gateRun(t, s, repo.ID, "run-1")
	if j := late.Judgement; j.Verdict != gate.Contended || len(j.Reasons) != 1 || !strings.Contains(j.Reasons[0], "overlaps 1 other gate run") {
		t.Errorf("after an overlapping run: %+v", j)
	}
	if string(Encode(late.Load)) != string(Encode(before.Load)) || !late.Sealed.Equal(*now) {
		t.Errorf("the overlap changed more than the verdict: %+v", late)
	}
}

// A run that ended less than five minutes ago is not sealed yet, and one
// stored with no sample before it is unjudged for good, before and after
// it is sealed.
func TestSealingWaitsFiveMinutesAndKeepsUnjudged(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	recent := now.Add(-6 * time.Minute)
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("recent", recent, 110))})
	sampled(t, s, recent)
	if got := gateRun(t, s, repo.ID, "recent"); got.Judgement.Verdict != gate.Unjudged || got.Load.Samples != 2 {
		t.Errorf("an unsealed run stored with no sample before it, samples stored later: %+v %+v", got.Judgement, got.Load)
	}
	if n, _ := s.SealGateRuns(); n != 0 {
		t.Fatalf("sealed %d runs that ended four minutes ago", n)
	}
	*now = now.Add(time.Minute)
	if n, _ := s.SealGateRuns(); n != 1 {
		t.Fatalf("sealed %d runs that ended five minutes ago", n)
	}
	if got := gateRun(t, s, repo.ID, "recent"); got.Judgement.Verdict != gate.Unjudged || got.Sealed.IsZero() {
		t.Errorf("an unjudged run once sealed: %+v", got)
	}
}

// A quiet, passing run's drift is against the quiet, passing runs of its
// repository, host, lane set and packages before it: a contended, failed,
// differently laned or narrowed run joins no baseline, and a narrowed run's
// baseline is runs of its packages only.
func TestDriftIsAgainstQuietPassingRunsOfTheSameLanesAndPackages(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	t0 := now.Add(-3 * time.Hour)
	submit := func(run string, started time.Time, unit float64, edit func(*gate.Record)) StoredGateRun {
		sampled(t, s, started)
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
	submit("busy", t0.Add(70*time.Minute), 100, func(r *gate.Record) { r.Run.Load1 = 9 })
	narrowed := submit("narrowed", t0.Add(75*time.Minute), 60, func(r *gate.Record) { r.Packages[0].Name = "internal/gate" })
	if narrowed.Judgement.Verdict != gate.Quiet || narrowed.Judgement.Baseline != 0 {
		t.Errorf("a run of other packages after four full runs: %+v", narrowed.Judgement)
	}
	few := submit("few", t0.Add(80*time.Minute), 150, nil)
	if few.Judgement.Verdict != gate.Quiet || few.Judgement.Baseline != 4 || few.Judgement.Drift != nil {
		t.Errorf("with four baseline runs: %+v", few.Judgement)
	}
	slow := submit("slow", t0.Add(90*time.Minute), 150, nil)
	want := []gate.Drift{{Kind: gate.KindRun, Seconds: 150, Baseline: 102, Runs: 5}, {Kind: gate.KindLane, Name: "unit", Seconds: 150, Baseline: 102, Runs: 5}}
	if slow.Judgement.Verdict != gate.Quiet || slow.Judgement.Baseline != 5 || !reflect.DeepEqual(slow.Judgement.Drift, want) {
		t.Errorf("with the slow run among five baseline runs: %+v, want drift %+v", slow.Judgement, want)
	}
	if got := gateRun(t, s, repo.ID, "busy").Judgement; got.Verdict != gate.Contended {
		t.Errorf("a run that peaked at 4.5 per CPU: %+v", got)
	}
}

// A busy start is excused by a quiet run on the host that ended within the
// load average's lag before it, at least as loaded as it ended; one less
// loaded excuses nothing.
func TestABusyStartJustAfterAQuietRun(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		end  float64
		want string
	}{{"as loaded", 1.8, gate.Quiet}, {"less loaded", 1.2, gate.Contended}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, now := retentionClock(t)
			repo, _ := repoPlan(t, s)
			first := now.Add(-time.Hour)
			sampled(t, s, first)
			rec := judgedRecord("first", first, 100)
			rec.Run.Load1 = c.end
			call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, rec)})
			second := first.Add(130 * time.Second)
			if err := s.SawLoad([]LoadSample{{Host: "mac", At: second.Add(-20 * time.Second), Load1: 1.6, CPUs: 2},
				{Host: "mac", At: second.Add(50 * time.Second), Load1: 0.4, CPUs: 2}}); err != nil {
				t.Fatal(err)
			}
			call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord("second", second, 60))})
			if got := gateRun(t, s, repo.ID, "second").Judgement; got.Verdict != c.want {
				t.Errorf("a start at load 1.6, 30 s after a quiet run that ended at %.1f: %+v, want %s", c.end, got, c.want)
			}
		})
	}
}
