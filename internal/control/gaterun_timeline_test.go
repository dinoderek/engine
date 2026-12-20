package control

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// uploadWithGate is an upload of a run summary whose gate run started at
// started, with a gate span for its unit lane, and the records given as
// the archive's gate-runs files.
func uploadWithGate(t *testing.T, at Attempt, started time.Time, unit float64, records ...gate.Record) ArchiveUpload {
	t.Helper()
	detail := fmt.Sprintf("unit passed in %.1fs", unit)
	up := ArchiveUpload{
		Summary: []TimelineEvent{{Source: SourceRun, SourceID: at.ID + "/gate/unit", At: started, End: started.Add(time.Duration(unit) * time.Second),
			Kind: EventGate, Detail: detail, Attempt: at.ID}},
		Gates: &gate.Summary{Started: started, Lanes: []gate.SummaryLane{{Lane: "lint", Passed: true, Seconds: 3.1}, {Lane: "unit", Passed: true, Seconds: unit}}},
	}
	for _, rec := range records {
		up.Files = append(up.Files, blobOf(t, GateRunDir+rec.Run.Run+".jsonl", encoded(t, rec)))
	}
	return up
}

// gateDetail is the detail of the task's stored gate span.
func gateDetail(t *testing.T, s Service, task string) string {
	t.Helper()
	for _, e := range stored(t, s.Store, task) {
		if strings.Contains(e, `"kind":"gate"`) {
			return e
		}
	}
	t.Fatalf("no gate span stored for %s", task)
	return ""
}

// A run summary's gate span names, in its detail, the stored run its
// attempt brought that started when it did: its reference, peak load, and drift. With no such run the detail is the lane's alone, and
// posting the summary again changes no event.
func TestAGateSpanCarriesItsStoredRunsLoadAndDrift(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := archivePlan(t, s)
	t0 := now.Add(-3 * time.Hour)
	for i := range 5 {
		started := t0.Add(time.Duration(i) * 10 * time.Minute)
		sampled(t, s, started)
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, judgedRecord(fmt.Sprintf("base-%d", i), started, 100+float64(i)))})
	}
	archived := func(run string, started time.Time, unit float64, edit func(*gate.Record)) (Attempt, ArchiveUpload) {
		at := endedAttempt(t, s, repo.ID, plan.ID, "")
		rec := judgedRecord(run, started, unit)
		if edit != nil {
			edit(&rec)
		}
		up := uploadWithGate(t, at, started, unit, rec)
		if err := s.RecordArchive(at.ID, up); err != nil {
			t.Fatal(err)
		}
		return at, up
	}
	steadyStart, slowStart, busyStart := t0.Add(50*time.Minute), t0.Add(60*time.Minute), t0.Add(70*time.Minute)
	for _, at := range []time.Time{steadyStart, slowStart, busyStart} {
		sampled(t, s, at)
	}
	steady, steadyUp := archived("steady", steadyStart, 101, nil)
	slow, _ := archived("slow", slowStart, 150, nil)
	busy, _ := archived("busy", busyStart, 100, func(r *gate.Record) { r.Run.Load1 = 9 })
	for _, c := range []struct {
		name, task string
		want       []string
	}{
		{"steady", steady.Item, []string{`"detail":"unit passed in 101.0s; gate run steady: no drift; load 0.10 per CPU at peak, 0.10 at the start"`}},
		{"drift", slow.Item, []string{`"detail":"unit passed in 150.0s; gate run slow: drift: run +`, ", lane unit +"}},
		{"high load", busy.Item, []string{`"detail":"unit passed in 100.0s; gate run busy: no drift; load 4.50 per CPU at peak`}},
	} {
		got := gateDetail(t, s, c.task)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: the gate span %s lacks %q", c.name, got, w)
			}
		}
	}

	// A record of that start on the attempt's host, which the attempt did
	// not bring, builds no run from the summary and leaves the detail as it
	// was.
	alone := endedAttempt(t, s, repo.ID, plan.ID, "")
	elsewhere := judgedRecord("operator", t0.Add(80*time.Minute), 100)
	elsewhere.Run.Host = alone.Host
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, elsewhere)})
	if err := s.RecordArchive(alone.ID, uploadWithGate(t, alone, elsewhere.Run.Started, 100)); err != nil {
		t.Fatal(err)
	}
	if got := gateDetail(t, s, alone.Item); !strings.Contains(got, `"detail":"unit passed in 100.0s",`) {
		t.Errorf("with no stored run of the attempt: %s", got)
	}

	before, _ := gateRunCount(t, s)
	events := stored(t, s.Store, steady.Item)
	*now = now.Add(time.Hour)
	if err := s.RecordArchive(steady.ID, steadyUp); err != nil {
		t.Fatal(err)
	}
	after, _ := gateRunCount(t, s)
	again := stored(t, s.Store, steady.Item)
	again = slices.DeleteFunc(again, func(e string) bool { return strings.Contains(e, `"kind":"archived"`) })
	events = slices.DeleteFunc(events, func(e string) bool { return strings.Contains(e, `"kind":"archived"`) })
	if after != before || !slices.Equal(again, events) {
		t.Errorf("posting again: %d runs, was %d; events\n%q\nwere\n%q", after, before, again, events)
	}
}

func TestTimelineReadsLegacyGateDetailsWithoutChangingEvents(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	start := now.Add(-time.Hour)
	rec := judgedRecord("legacy", start, 100)
	edit(t, s.Store, func(tx *Tx) {
		tx.PutGateRun(StoredGateRun{RepoID: repo.ID, Run: rec.Run, Attempt: "a1", Task: task.ID, Stored: *now}, rec, now.Add(time.Hour))
		for i, detail := range []string{"legacy: quiet, drift: run +50%, lane unit +50%", "legacy: contended (overlaps 1 other gate run(s) on the host), no drift", "gone: unjudged (no load sample), no drift"} {
			tx.AppendTimeline(TimelineEvent{Task: task.ID, Source: SourceRun, SourceID: fmt.Sprint(i), Kind: EventGate, At: start, End: start.Add(100 * time.Second), Attempt: "a1", Detail: "unit passed; gate run " + detail})
		}
	})
	before := stored(t, s.Store, task.ID)
	var details []string
	for _, e := range call(t, s, op, Request{Op: "timeline", ID: task.ID}).Timeline.Events {
		if e.Kind == EventGate {
			details = append(details, e.Detail)
		}
	}
	want := []string{"unit passed; gate run legacy: drift: run +50%, lane unit +50%; load 0.10 per CPU at peak", "unit passed; gate run legacy: no drift; load 0.10 per CPU at peak", "unit passed; gate run gone: no drift"}
	if !slices.Equal(details, want) || !slices.Equal(before, stored(t, s.Store, task.ID)) {
		t.Errorf("details %q or stored events changed", details)
	}
}
