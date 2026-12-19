package timings

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Sampling.
const (
	Interval = 2 * time.Second  // between load samples
	TopLoad  = 1.5              // load per CPU above which a sample names the busiest processes
	TopEvery = 10 * time.Second // at most one process snapshot this often
	TopN     = 5
)

// Config is what a recording needs.
type Config struct {
	Dir     string // the host's history; empty records nothing
	Results string // the run's results directory
	Run     Row    // the run row's context: Host, OS, CPUs, Commit, Branch, Dirty, Set, Lanes
	Probe   Probe
	PID     int
	Alive   func(pid int) bool
	Now     func() time.Time // called from the sampler and the caller at once
	Tick    <-chan time.Time // nil samples every Interval
	Warn    io.Writer        // where recording problems go; they never fail the run
}

// Recorder samples load while a run's lanes execute, then writes the run's
// rows. A nil Recorder records nothing.
type Recorder struct {
	cfg     Config
	start   time.Time
	marker  string
	ticker  *time.Ticker
	stop    chan struct{}
	done    chan struct{}
	mu      sync.Mutex
	samples []Row
	lastTop time.Time
	wmu     sync.Mutex
	warned  map[string]bool
}

// Start marks the run as in progress, takes the baseline sample and starts
// sampling. Call it just before the first lane starts.
func Start(cfg Config) *Recorder {
	if cfg.Dir == "" {
		return nil
	}
	r := &Recorder{cfg: cfg, start: cfg.Now().UTC(), stop: make(chan struct{}), done: make(chan struct{}), warned: map[string]bool{}}
	r.cfg.Run.Run = r.start.Format("20060102T150405.000Z") + fmt.Sprintf("-%d", cfg.PID)
	marker, err := mark(cfg.Dir, cfg.PID)
	r.warn("marker", err)
	r.marker = marker
	r.sample(true)
	tick := cfg.Tick
	if tick == nil {
		r.ticker = time.NewTicker(Interval)
		tick = r.ticker.C
	}
	go r.loop(tick)
	return r
}

func (r *Recorder) loop(tick <-chan time.Time) {
	defer close(r.done)
	for {
		select {
		case <-r.stop:
			return
		case <-tick:
			r.sample(false)
		}
	}
}

func (r *Recorder) sample(baseline bool) {
	now := r.cfg.Now().UTC()
	if r.marker != "" {
		// The heartbeat that keeps the marker live; another run may have
		// removed it as stale while this host slept.
		if os.Chtimes(r.marker, now, now) != nil {
			_ = os.WriteFile(r.marker, nil, 0o644)
		}
	}
	load, err := r.cfg.Probe.Load()
	r.warn("load", err)
	s := Row{Kind: KindSample, Time: now, Baseline: baseline, Load1: load,
		OtherRuns: otherRuns(r.cfg.Dir, r.cfg.PID, r.cfg.Alive, now)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.Run.CPUs > 0 && load/float64(r.cfg.Run.CPUs) > TopLoad && now.Sub(r.lastTop) >= TopEvery {
		top, err := r.cfg.Probe.Top(TopN)
		r.warn("processes", err)
		s.Top, r.lastTop = top, now
	}
	r.samples = append(r.samples, s)
}

// warn prints a recording problem once per kind.
func (r *Recorder) warn(what string, err error) {
	if err == nil {
		return
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if r.warned[what] {
		return
	}
	r.warned[what] = true
	fmt.Fprintf(r.cfg.Warn, "dev: timings: %s: %v\n", what, err)
}

// Finish stops sampling and writes the run's rows: the run, its lanes, the Go
// packages and tests a lane left in the results directory, and the samples.
// lanes carry Name, Seconds, CPUSeconds and Result.
func (r *Recorder) Finish(pass bool, lanes []Row) {
	if r == nil {
		return
	}
	end := r.cfg.Now().UTC() // before waiting for a sample in flight
	close(r.stop)
	<-r.done
	if r.ticker != nil {
		r.ticker.Stop()
	}
	if r.marker != "" {
		_ = os.Remove(r.marker)
	}
	run := r.cfg.Run
	run.Kind, run.Time = KindRun, r.start
	run.Seconds = end.Sub(r.start).Seconds()
	run.Result = "fail"
	if pass {
		run.Result = "pass"
	}
	rows := append([]Row{run}, r.children(lanes)...)
	r.warn("results", os.WriteFile(filepath.Join(r.cfg.Results, RunFile), Encode(rows), 0o644))
	r.warn("history", Write(r.cfg.Dir, rows))
}

// children are the run's lane, package, test and sample rows, stamped with
// its id.
func (r *Recorder) children(lanes []Row) []Row {
	var rows []Row
	rows = append(rows, lanes...)
	if data, err := os.ReadFile(filepath.Join(r.cfg.Results, TestsFile)); err == nil {
		tests, err := Decode(data, TestsFile)
		r.warn("go tests", err)
		rows = append(rows, tests...)
	}
	for i := range rows {
		rows[i].Run, rows[i].Time = r.cfg.Run.Run, r.start
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.samples {
		s.Run = r.cfg.Run.Run
		rows = append(rows, s)
	}
	return rows
}
