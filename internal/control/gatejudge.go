package control

import (
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

const (
	// maxGateSpan bounds how long before another run's start a run on the
	// same host may have started and still overlap it: longer gate runs
	// are not checked for overlap.
	maxGateSpan = 24 * time.Hour
	// gateHistoryScan bounds the earlier runs of a repository on a host
	// read to find a run's baseline runs.
	gateHistoryScan = 200
	// gateSealLimit caps the runs one coordinator pass seals.
	gateSealLimit = 100
)

// gateJudge judges stored gate runs within one transaction, remembering
// each run it judged, the package rows read of each run it keyed, and the
// rows read of each baseline run: a run's verdict depends on the verdicts
// of the runs before it on its host, and one run is a baseline run of many.
type gateJudge struct {
	tx       *Tx
	done     map[string]*gateVerdict
	packages map[string][]gate.Package
	rows     map[string]*gate.Record
}

// gateVerdict is a run's load facts and judgement.
type gateVerdict struct {
	load gate.Load
	j    gate.Judgement
}

func newGateJudge(tx *Tx) *gateJudge {
	return &gateJudge{tx: tx, done: map[string]*gateVerdict{}, packages: map[string][]gate.Package{}, rows: map[string]*gate.Record{}}
}

// judged is run with its load facts and judgement: those sealing stored,
// or computed now from what the server holds.
func (g *gateJudge) judged(run StoredGateRun) StoredGateRun {
	v := g.verdict(run)
	run.Load, run.Judgement = &v.load, &v.j
	return run
}

// verdict is the run's load facts and judgement. A sealed run's are as
// stored; any other run's are computed from the host's load samples (none
// before its start when it was stored with none), the stored runs on its
// host, and its record.
func (g *gateJudge) verdict(run StoredGateRun) gateVerdict {
	if !run.Sealed.IsZero() && run.Load != nil && run.Judgement != nil {
		return gateVerdict{load: *run.Load, j: *run.Judgement}
	}
	key := run.RepoID + "\x00" + run.Run.Run
	if v, ok := g.done[key]; ok {
		return *v
	}
	// A run depends only on runs before it; this guards a cycle anyway.
	g.done[key] = &gateVerdict{j: gate.Judgement{Verdict: gate.Unjudged}}
	l := run.Run.Rules.Limits()
	start, end := run.Run.Started, gate.End(run.Run)
	from := start.Add(-gate.BaselineAge)
	if run.NoBaseline {
		from = start.Add(time.Nanosecond)
	}
	load := gate.LoadOf(run.Run, samplesOf(g.tx.LoadSamples(run.Run.Host, from, end)))
	n := g.neighbours(run, l)
	history := g.history(run, l)
	for _, h := range history {
		n.Peaks = append(n.Peaks, g.verdict(h).load.Peak)
	}
	rec := gate.Record{Run: run.Run}
	var measures []map[gate.Key]float64
	if verdict, _ := gate.Contention(run.Run, load, n, l); verdict == gate.Quiet && run.Run.Result == gate.Pass {
		rec = g.tx.GateRecordOf(run.RepoID, run.Run.Run)
		rec.Run = run.Run
		measures = g.measures(run.RepoID, history, l)
	}
	v := &gateVerdict{load: load, j: gate.Judge(rec, load, n, measures, l)}
	v.j.Baseline = len(history)
	g.done[key] = v
	return *v
}

// neighbours are how many other stored runs on the run's host overlap it,
// and the quiet ones that ended within the load average's lag before it
// started, with their end loads.
func (g *gateJudge) neighbours(run StoredGateRun, l gate.Limits) gate.Neighbours {
	var n gate.Neighbours
	start, end := run.Run.Started, gate.End(run.Run)
	for _, o := range g.tx.GateRunsOnHost(run.Run.Host, start.Add(-maxGateSpan-l.LoadLag), end) {
		if sameGateRun(o, run) {
			continue
		}
		oEnd := gate.End(o.Run)
		switch {
		case overlaps(o.Run, run.Run):
			n.Overlaps++
		case !oEnd.After(start) && start.Sub(oEnd) < l.LoadLag:
			if v := g.verdict(o); v.j.Verdict == gate.Quiet && v.load.End != nil {
				n.Before = append(n.Before, gate.Ended{At: oEnd, Load1: v.load.End.Load1})
			}
		}
	}
	return n
}

// sameGateRun reports whether a and b are one run: of one repository, with
// one ID.
func sameGateRun(a, b StoredGateRun) bool {
	return a.RepoID == b.RepoID && a.Run.Run == b.Run.Run
}

// overlaps reports whether two runs' times overlap.
func overlaps(a, b gate.Run) bool {
	return a.Started.Before(gate.End(b)) && b.Started.Before(gate.End(a))
}

// history is the run's baseline runs: up to l.History quiet, passing runs
// of its repository and host, with its baseline key, that started before
// it, newest first.
func (g *gateJudge) history(run StoredGateRun, l gate.Limits) []StoredGateRun {
	lanes := gate.LaneKey(run.Run.Lanes, l.Lanes)
	if lanes == "" {
		return nil
	}
	var laned []StoredGateRun
	for _, o := range g.tx.GateRunsBefore(run.RepoID, run.Run.Host, run.Run.Started, gateHistoryScan) {
		if o.Run.Result == gate.Pass && gate.LaneKey(o.Run.Lanes, l.Lanes) == lanes {
			laned = append(laned, o)
		}
	}
	g.readPackages(run.RepoID, append(laned, run))
	key := g.baselineKey(run, l)
	var out []StoredGateRun
	for _, o := range laned {
		if len(out) == l.History {
			break
		}
		if g.baselineKey(o, l) == key && g.verdict(o).j.Verdict == gate.Quiet {
			out = append(out, o)
		}
	}
	return out
}

// baselineKey is the run's baseline key by l's counted lanes, from its
// package rows as readPackages read them.
func (g *gateJudge) baselineKey(run StoredGateRun, l gate.Limits) string {
	return gate.BaselineKey(run.Run.Lanes, g.packages[run.RepoID+"\x00"+run.Run.Run], l.Lanes)
}

// readPackages reads the package rows of the repository's runs it has not
// read yet.
func (g *gateJudge) readPackages(repo string, runs []StoredGateRun) {
	key := func(run string) string { return repo + "\x00" + run }
	var unread []string
	for _, r := range runs {
		if _, ok := g.packages[key(r.Run.Run)]; !ok {
			unread = append(unread, r.Run.Run)
		}
	}
	read := g.tx.GatePackagesOf(repo, unread)
	for _, run := range unread {
		var rows []gate.Package
		if r := read[run]; r != nil {
			rows = r.Packages
		}
		g.packages[key(run)] = rows
	}
}

// measures are each baseline run's measures, by the judged run's limits,
// in history's order. It reads the rows of the runs it has not read yet.
func (g *gateJudge) measures(repo string, history []StoredGateRun, l gate.Limits) []map[gate.Key]float64 {
	key := func(run string) string { return repo + "\x00" + run }
	var unread []string
	for _, h := range history {
		if _, ok := g.rows[key(h.Run.Run)]; !ok {
			unread = append(unread, h.Run.Run)
		}
	}
	read := g.tx.GateMeasuresOf(repo, unread)
	for _, run := range unread {
		g.rows[key(run)] = read[run]
	}
	out := make([]map[gate.Key]float64, len(history))
	for i, h := range history {
		rec := gate.Record{Run: h.Run}
		if r := g.rows[key(h.Run.Run)]; r != nil {
			rec.Lanes, rec.Packages, rec.Tests = r.Lanes, r.Packages, r.Tests
		}
		out[i] = gate.Measures(rec, l)
	}
	return out
}

// samplesOf are stored load samples as the judge reads them.
func samplesOf(stored []LoadSample) []gate.Sample {
	out := make([]gate.Sample, len(stored))
	for i, s := range stored {
		out[i] = gate.Sample{At: s.At, Load1: s.Load1, CPUs: s.CPUs}
		for _, p := range s.Top {
			out[i].Top = append(out[i].Top, gate.Process{PID: p.PID, Command: p.Command, CPU: p.CPU})
		}
	}
	return out
}

// markOverlaps turns contended each sealed run on run's host that run
// overlaps: the only change a sealed run's verdict takes.
func markOverlaps(tx *Tx, run StoredGateRun) {
	for _, o := range tx.GateRunsOnHost(run.Run.Host, run.Run.Started.Add(-maxGateSpan), gate.End(run.Run)) {
		if o.Sealed.IsZero() || o.Judgement == nil || sameGateRun(o, run) || !overlaps(o.Run, run.Run) {
			continue
		}
		n := 0
		for _, p := range tx.GateRunsOnHost(o.Run.Host, o.Run.Started.Add(-maxGateSpan), gate.End(o.Run)) {
			if !sameGateRun(p, o) && overlaps(p.Run, o.Run) {
				n++
			}
		}
		j := o.Judgement.WithOverlaps(n)
		o.Judgement = &j
		tx.UpdateGateRun(o)
	}
}

// SealGateRuns seals the stored runs that ended more than gate.SealAfter
// ago, oldest first, at most gateSealLimit of them: each run's load facts
// and judgement are stored on it, so deleting load samples never changes
// them. It returns how many it sealed.
func (s Service) SealGateRuns() (int, error) {
	now, sealed := s.now(), 0
	err := s.write(func(tx *Tx) error {
		g := newGateJudge(tx)
		for _, run := range tx.UnsealedGateRuns(now.Add(-gate.SealAfter), gateSealLimit) {
			if gate.End(run.Run).Add(gate.SealAfter).After(now) {
				continue
			}
			run = g.judged(run)
			run.Sealed = now
			tx.UpdateGateRun(run)
			sealed++
		}
		return tx.Err()
	})
	if err != nil {
		return 0, err
	}
	return sealed, nil
}
