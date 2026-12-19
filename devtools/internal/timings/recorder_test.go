package timings

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeProbe struct {
	loads []float64
	err   error
	tops  int
}

func (p *fakeProbe) Load() (float64, error) {
	if p.err != nil {
		return 0, p.err
	}
	v := p.loads[0]
	if len(p.loads) > 1 {
		p.loads = p.loads[1:]
	}
	return v, nil
}

func (p *fakeProbe) Top(int) ([]string, error) {
	p.tops++
	return []string{"300% 9 java"}, p.err
}

// clock returns a Now, safe for concurrent use, that advances by step on
// every call.
func clock(step time.Duration) func() time.Time {
	var mu sync.Mutex
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(step)
		return now
	}
}

func recorderConfig(t *testing.T, probe Probe, tick chan time.Time) (Config, *bytes.Buffer) {
	t.Helper()
	var warn bytes.Buffer
	return Config{
		Dir: filepath.Join(t.TempDir(), "history"), Results: t.TempDir(),
		Run:   Row{Host: "h", CPUs: 2, Set: "full", Lanes: "unit"},
		Probe: probe, PID: 42, Alive: func(int) bool { return true },
		Now: clock(6 * time.Second), Tick: tick, Warn: &warn,
	}, &warn
}

func TestStartWithoutDirRecordsNothing(t *testing.T) {
	r := Start(Config{})
	if r != nil {
		t.Fatal("Start without a dir returned a recorder")
	}
	r.Finish(true, nil) // a nil recorder is safe
}

func TestRecorderWritesTheRun(t *testing.T) {
	tick := make(chan time.Time)
	probe := &fakeProbe{loads: []float64{1, 8, 8, 1}}
	cfg, warn := recorderConfig(t, probe, tick)
	if _, err := mark(cfg.Dir, 7); err != nil {
		t.Fatal(err)
	}
	tests := Encode([]Row{{Kind: KindTest, Name: "m TestX", Seconds: 0.5, Result: "pass"}})
	if err := os.WriteFile(filepath.Join(cfg.Results, TestsFile), tests, 0o644); err != nil {
		t.Fatal(err)
	}
	r := Start(cfg)
	// Another run removes this run's marker as stale; the next beat restores it.
	if err := os.Remove(filepath.Join(cfg.Dir, "active", "42")); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		tick <- time.Time{}
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir, "active", "42")); err != nil {
		t.Errorf("the heartbeat did not restore the marker: %v", err)
	}
	r.Finish(false, []Row{{Kind: KindLane, Name: "unit", Seconds: 3, CPUSeconds: 9, Result: "pass"}})

	if _, err := os.Stat(filepath.Join(cfg.Dir, "active", "42")); !os.IsNotExist(err) {
		t.Errorf("the run's marker survived: %v", err)
	}
	local, err := os.ReadFile(filepath.Join(cfg.Results, RunFile))
	if err != nil {
		t.Fatal(err)
	}
	history := historyRows(t, cfg.Dir)
	if string(Encode(history)) != string(local) {
		t.Fatal("history differs from the run's file")
	}
	kinds := map[string]int{}
	for _, row := range history {
		kinds[row.Kind]++
		if row.Run != history[0].Run || !strings.HasSuffix(row.Run, "-42") {
			t.Errorf("row %+v has run %q", row, row.Run)
		}
	}
	if kinds[KindRun] != 1 || kinds[KindLane] != 1 || kinds[KindTest] != 1 || kinds[KindSample] != 4 {
		t.Errorf("kinds = %v", kinds)
	}
	run := history[0]
	if run.Result != "fail" || run.Seconds <= 0 || run.Host != "h" {
		t.Errorf("run row = %+v", run)
	}
	samples := history[len(history)-4:]
	if !samples[0].Baseline || samples[1].Baseline || samples[0].OtherRuns != 1 {
		t.Errorf("samples = %+v", samples)
	}
	// Load 8 on 2 CPUs is high twice, 6 s apart: one snapshot, then too soon.
	if probe.tops != 1 || len(samples[1].Top) != 1 || len(samples[2].Top) != 0 {
		t.Errorf("tops %d, samples %+v", probe.tops, samples)
	}
	if warn.Len() != 0 {
		t.Errorf("warnings: %s", warn.String())
	}
}

func TestRecorderWarnsOnceAndNeverFails(t *testing.T) {
	tick := make(chan time.Time)
	cfg, warn := recorderConfig(t, &fakeProbe{err: errors.New("no sysctl")}, tick)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.Dir = filepath.Join(blocker, "history") // cannot be created
	cfg.Results = filepath.Join(blocker, "results")
	r := Start(cfg)
	tick <- time.Time{}
	r.Finish(true, nil)
	for _, want := range []string{"timings: marker:", "timings: load: no sysctl", "timings: results:", "timings: history:"} {
		if strings.Count(warn.String(), want) != 1 {
			t.Errorf("warning %q not printed exactly once:\n%s", want, warn.String())
		}
	}
}

func TestRecorderReportsBadTestTimings(t *testing.T) {
	cfg, warn := recorderConfig(t, &fakeProbe{loads: []float64{0}}, make(chan time.Time))
	if err := os.WriteFile(filepath.Join(cfg.Results, TestsFile), []byte("nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	Start(cfg).Finish(true, nil)
	if !strings.Contains(warn.String(), "timings: go tests:") {
		t.Errorf("warnings: %s", warn.String())
	}
}

func TestRecorderSamplesOnItsOwnTicker(t *testing.T) {
	cfg, _ := recorderConfig(t, &fakeProbe{loads: []float64{0}}, nil)
	cfg.Tick = nil
	Start(cfg).Finish(true, nil)
	if rows := historyRows(t, cfg.Dir); len(rows) < 2 {
		t.Errorf("rows = %+v", rows)
	}
}
