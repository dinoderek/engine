package control

import (
	"github.com/dinoderek/engine/internal/gate"
)

const gateSealLimit = 100

// Cache package keys and measurements shared by runs in one transaction.
type gateJudge struct {
	tx       *Tx
	packages map[string][]gate.Package
	rows     map[string]*gate.Record
}

func newGateJudge(tx *Tx) *gateJudge {
	return &gateJudge{tx: tx, packages: map[string][]gate.Package{}, rows: map[string]*gate.Record{}}
}

func (g *gateJudge) judged(run StoredGateRun) StoredGateRun {
	if !run.Sealed.IsZero() {
		return run
	}
	r := run.Run
	load := g.load(run)
	l := r.Rules.Limits()
	history := g.history(run, l)
	j := gate.Judgement{Baseline: len(history)}
	if r.Result == gate.Pass {
		rec := g.tx.GateRecordOf(run.RepoID, r.Run)
		rec.Run = r
		j = gate.Judge(rec, g.measures(run.RepoID, history, l), l)
	}
	run.Load, run.Judgement = &load, &j
	return run
}

// load is the run's load facts: as sealed, else from the host's samples.
func (g *gateJudge) load(run StoredGateRun) gate.Load {
	if !run.Sealed.IsZero() && run.Load != nil {
		return *run.Load
	}
	r := run.Run
	return gate.LoadOf(r, samplesOf(g.tx.LoadSamples(r.Host, r.Started.Add(-gate.BaselineAge), gate.End(r))))
}

// Page past unrelated lane and package sets until the window is full.
func (g *gateJudge) history(run StoredGateRun, l gate.Limits) []StoredGateRun {
	lanes := gate.LaneKey(run.Run.Lanes, l.Lanes)
	if lanes == "" {
		return nil
	}
	g.readPackages(run.RepoID, []StoredGateRun{run})
	key := g.baselineKey(run, l)
	var out []StoredGateRun
	const batch = 200
	for offset := 0; ; offset += batch {
		page := g.tx.GateRunsBefore(run.RepoID, run.Run.Host, run.Run.Started, batch, offset)
		var matching []StoredGateRun
		for _, o := range page {
			if gate.LaneKey(o.Run.Lanes, l.Lanes) == lanes {
				matching = append(matching, o)
			}
		}
		g.readPackages(run.RepoID, matching)
		for _, o := range matching {
			if g.baselineKey(o, l) == key {
				out = append(out, o)
			}
			if len(out) == l.History {
				return out
			}
		}
		if len(page) < batch {
			return out
		}
	}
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
