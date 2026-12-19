package control

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func loadSamples(t *testing.T, s Service, host string, from, to time.Time) []LoadSample {
	t.Helper()
	var out []LoadSample
	if err := s.Store.Read(context.Background(), func(tx *Tx) error {
		out = tx.LoadSamples(host, from, to)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Samples are stored a host and time each, and read back by host, oldest
// first, within a window that includes both its ends.
func TestLoadSamplesAreReadBackByHostAndWindow(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	busy := LoadSample{Host: "mac", At: t0.Add(time.Minute), Load1: 20, CPUs: 8,
		Top: []LoadProcess{{CPU: 99.5, PID: 42, Command: "go"}, {CPU: 3, PID: 7, Command: "Google Chrome"}}}
	samples := []LoadSample{
		{Host: "mac", At: t0, Load1: 1.5, CPUs: 8},
		{Host: "devbox", At: t0.Add(30 * time.Second), Load1: 0.25, CPUs: 4},
		busy,
		{Host: "mac", At: t0.Add(2 * time.Minute), Load1: 2, CPUs: 8},
	}
	if err := s.SawLoad(samples[:2]); err != nil {
		t.Fatal(err)
	}
	if err := s.SawLoad(samples[2:]); err != nil {
		t.Fatal(err)
	}
	got := loadSamples(t, s, "mac", t0, t0.Add(time.Minute))
	if want := []LoadSample{samples[0], busy}; !reflect.DeepEqual(got, want) {
		t.Errorf("mac's first minute:\n got %+v\nwant %+v", got, want)
	}
	// A window given in another zone is the same window.
	east := time.FixedZone("east", 5*3600)
	if got := loadSamples(t, s, "mac", t0.Add(time.Second).In(east), t0.Add(3*time.Minute).In(east)); len(got) != 2 || got[0].Load1 != 20 || got[1].Load1 != 2 {
		t.Errorf("mac after its first sample: %+v", got)
	}
	if got := loadSamples(t, s, "devbox", t0.Add(-time.Hour), t0.Add(time.Hour)); !reflect.DeepEqual(got, samples[1:2]) {
		t.Errorf("devbox: %+v", got)
	}
	if got := loadSamples(t, s, "elsewhere", t0.Add(-time.Hour), t0.Add(time.Hour)); len(got) != 0 {
		t.Errorf("a host with no samples: %+v", got)
	}
	// A second sample of the same host and time replaces the first.
	if err := s.SawLoad([]LoadSample{{Host: "mac", At: t0, Load1: 3, CPUs: 8}}); err != nil {
		t.Fatal(err)
	}
	if got := loadSamples(t, s, "mac", t0, t0); len(got) != 1 || got[0].Load1 != 3 {
		t.Errorf("a repeated sample: %+v", got)
	}
}

// A sample is deleted once it is fourteen days old, by the next pass's
// store or by any write op.
func TestALoadSampleIsDeletedAfterFourteenDays(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	if err := s.SawLoad([]LoadSample{{Host: "mac", At: t0, Load1: 1, CPUs: 8}, {Host: "devbox", At: t0, Load1: 1, CPUs: 4}}); err != nil {
		t.Fatal(err)
	}
	all := func() int {
		return len(loadSamples(t, s, "mac", t0, *now)) + len(loadSamples(t, s, "devbox", t0, *now))
	}
	*now = t0.Add(14*day - time.Second)
	if err := s.SawLoad([]LoadSample{{Host: "mac", At: *now, Load1: 1, CPUs: 8}}); err != nil {
		t.Fatal(err)
	}
	if n := all(); n != 3 {
		t.Fatalf("%d samples just under fourteen days on, want 3", n)
	}
	*now = t0.Add(14*day + time.Second)
	_, plan := repoPlan(t, s)
	call(t, s, op, Request{Op: "say", ID: plan.ID, Body: "fourteen days on", Key: "fourteen"})
	if got := loadSamples(t, s, "mac", t0.Add(-day), *now); len(got) != 1 || !got[0].At.Equal(t0.Add(14*day-time.Second)) {
		t.Errorf("mac after a write op: %+v", got)
	}
	if got := loadSamples(t, s, "devbox", t0.Add(-day), *now); len(got) != 0 {
		t.Errorf("devbox after a write op: %+v", got)
	}
	*now = t0.Add(28 * day)
	if err := s.SawLoad(nil); err != nil {
		t.Fatal(err)
	}
	if got := loadSamples(t, s, "mac", t0.Add(-day), *now); len(got) != 0 {
		t.Errorf("mac after a pass's store: %+v", got)
	}
}

// The sweep deletes at most its limit, oldest first.
func TestTheLoadSampleSweepIsBounded(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	err := s.Store.Write(context.Background(), func(tx *Tx) error {
		for i := range 5 {
			tx.PutLoadSample(LoadSample{Host: "mac", At: t0.Add(time.Duration(i) * time.Minute), Load1: float64(i), CPUs: 1})
		}
		if n := tx.DeleteLoadSamplesBefore(t0.Add(time.Hour), 2); n != 2 {
			t.Errorf("deleted %d, want 2", n)
		}
		return tx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := loadSamples(t, s, "mac", t0, t0.Add(time.Hour)); len(got) != 3 || got[0].Load1 != 2 {
		t.Errorf("left %+v, want the newest three", got)
	}
}

// A current database from before the load samples' table gains it on open
// and keeps its records.
func TestADatabaseWithoutLoadSamplesGainsTheTable(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	s := Service{Store: openAt(t, path), Now: fixtureNow}
	repoPlan(t, s)
	want := mustSnapshot(t, s)
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	rawSQL(t, path, "DROP TABLE load_samples")
	s.Store = openAt(t, path)
	got := mustSnapshot(t, s)
	got.store, want.store = nil, nil
	if fingerprint(got) != fingerprint(want) {
		t.Fatalf("records changed on gaining the table\n got %s\nwant %s", Encode(got), Encode(want))
	}
	at := fixtureNow()
	if err := s.SawLoad([]LoadSample{{Host: "mac", At: at, Load1: 1, CPUs: 2}}); err != nil {
		t.Fatal(err)
	}
	if got := loadSamples(t, s, "mac", at, at); len(got) != 1 {
		t.Errorf("a sample on the gained table: %+v", got)
	}
}
