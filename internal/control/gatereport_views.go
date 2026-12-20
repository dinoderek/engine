package control

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// reporter builds a gate-report page over its window of runs, newest
// first, reading each kind of row of the window once.
type reporter struct {
	tx     *Tx
	now    time.Time
	q      reportQuery
	window []StoredGateRun
	judge  *gateJudge
	scopes map[string]ReportScope
	lanes  map[string]*gate.Record
}

func newReporter(tx *Tx, now time.Time, q reportQuery, window []StoredGateRun) *reporter {
	return &reporter{tx: tx, now: now, q: q, window: window, judge: newGateJudge(tx), scopes: map[string]ReportScope{}}
}

// page is the page of the view from the query's cursor, its entries and
// the scopes they cite within limit encoded bytes (gateReportPage when 0).
func (r *reporter) page(limit int) GateReport {
	limit = cmp.Or(limit, gateReportPage)
	out := GateReport{Repo: r.q.repo.ID, View: r.q.view, Host: r.q.host, Limit: r.q.limit, Window: len(r.window), Limited: r.limited()}
	offset := 0
	if r.q.cursor != nil {
		offset = r.q.cursor.Offset
	}
	scoped := func(scope string) int { return len(Encode(r.scopes[scope])) + 1 }
	var next int
	switch r.q.view {
	case ReportRuns:
		out.Runs, next, out.Omitted = pageEntries(r.runs(), offset, limit, func(ReportRun) int { return 0 })
	case ReportSlow:
		out.Slow, next, out.Omitted = pageEntries(r.slow(), offset, limit, func(e SlowEntry) int { return scoped(e.Scope) })
		out.Scopes = r.cited(func(yield func(string)) {
			for _, e := range out.Slow {
				yield(e.Scope)
			}
		})
	case ReportTrend:
		out.Key = r.q.key.String()
		out.Trend, next, out.Omitted = pageEntries(r.trend(), offset, limit, func(p TrendPoint) int { return scoped(p.Scope) })
		out.Scopes = r.cited(func(yield func(string)) {
			for _, p := range out.Trend {
				yield(p.Scope)
			}
		})
	case ReportStragglers:
		out.Stragglers, next, out.Omitted = pageEntries(r.stragglers(), offset, limit, func(StragglerEntry) int { return 0 })
	}
	if next > 0 {
		c := reportCursor{Repo: r.q.repo.ID, View: r.q.view, Key: out.Key, Host: r.q.host, Limit: r.q.limit, Offset: next}
		c.Started, c.Run = r.window[0].Run.Started, r.window[0].Run.Run
		if r.q.cursor != nil {
			c.Started, c.Run = r.q.cursor.Started, r.q.cursor.Run
		}
		out.Next = c.encode()
	}
	return out
}

// pageEntries are the entries from offset whose encoded bytes, each with
// its extra bytes, fit in limit, and the offset of the first entry left
// for the next page, 0 when none is. An entry too large for any page is
// left out and counted.
func pageEntries[T any](entries []T, offset, limit int, extra func(T) int) (page []T, next, omitted int) {
	page, size := []T{}, 0
	for i := offset; i < len(entries); i++ {
		n := len(Encode(entries[i])) + 1 + extra(entries[i])
		switch {
		case n > limit:
			omitted++
		case size+n > limit:
			return page, i, omitted
		default:
			page, size = append(page, entries[i]), size+n
		}
	}
	return page, 0, omitted
}

// cited are the scopes the IDs name, each once, in the order first named.
func (r *reporter) cited(ids func(yield func(string))) []ReportScope {
	var out []ReportScope
	seen := map[string]bool{}
	ids(func(id string) {
		if !seen[id] {
			seen[id] = true
			out = append(out, r.scopes[id])
		}
	})
	return out
}

// ids are the window's run IDs.
func (r *reporter) ids() []string {
	out := make([]string, len(r.window))
	for i, run := range r.window {
		out[i] = run.Run.Run
	}
	return out
}

// expired reports whether the run's test rows have passed their retention:
// some or all may be gone.
func (r *reporter) expired(run StoredGateRun) bool {
	return !r.now.Before(run.Stored.Add(gateRowRetention))
}

// detail is why the run's lane lacks detail of a measurement of kind, or
// "" when it has detail: the lane reached level lane, because a report it
// declared was unread or it declared none, or its test rows expired.
func (r *reporter) detail(run StoredGateRun, lane gate.Lane, kind string) string {
	switch {
	case lane.Level == gate.LevelLane && slices.ContainsFunc(run.Run.Unread, func(u gate.Unread) bool { return u.Lane == lane.Name }):
		return DetailReportMissing
	case lane.Level == gate.LevelLane:
		return DetailLaneOnly
	case kind == gate.KindTest && r.expired(run):
		return DetailTestsExpired
	}
	return ""
}

// totals are the window's lane rows and total coverage rows, by run, read
// once.
func (r *reporter) totals() map[string]*gate.Record {
	if r.lanes == nil {
		r.lanes = r.tx.GateTotalsOf(r.q.repo.ID, r.ids())
	}
	return r.lanes
}

// limited counts the window's runs with a lane lacking test detail, by
// reason, in a fixed order. A run counts as lane-only only when no lane of
// it has test detail, as a run built from a run summary: a lane that never
// declares a report, such as a linter's, does not make a run limited.
func (r *reporter) limited() []LimitedDetail {
	totals := r.totals()
	counts := map[string]int{}
	for _, run := range r.window {
		seen, detailed := map[string]bool{}, false
		if rec := totals[run.Run.Run]; rec != nil {
			for _, l := range rec.Lanes {
				reason := r.detail(run, l, gate.KindTest)
				seen[reason] = true
				detailed = detailed || l.Level != gate.LevelLane
			}
		}
		if detailed {
			delete(seen, DetailLaneOnly)
		}
		for reason := range seen {
			counts[reason]++
		}
	}
	var out []LimitedDetail
	for _, reason := range []string{DetailLaneOnly, DetailReportMissing, DetailTestsExpired} {
		if counts[reason] > 0 {
			out = append(out, LimitedDetail{Reason: reason, Runs: counts[reason]})
		}
	}
	return out
}

// scopeOf is the ID of the run's scope, from its package rows, by l's
// counted lanes, which it registers.
func (r *reporter) scopeOf(run StoredGateRun, packages []gate.Package, l gate.Limits) string {
	key := gate.BaselineKey(run.Run.Lanes, packages, l.Lanes)
	sum := sha256.Sum256([]byte(key))
	id := hex.EncodeToString(sum[:6])
	if _, ok := r.scopes[id]; !ok {
		lanes := gate.LaneKey(run.Run.Lanes, l.Lanes)
		s := ReportScope{ID: id, Lanes: lanes}
		names := map[string]map[string]bool{}
		for _, p := range packages {
			if slices.Contains(strings.Split(lanes, ","), p.Lane) {
				if names[p.Lane] == nil {
					names[p.Lane] = map[string]bool{}
				}
				names[p.Lane][p.Name] = true
			}
		}
		for lane, set := range names {
			if s.Packages == nil {
				s.Packages = map[string]int{}
			}
			s.Packages[lane] = len(set)
		}
		r.scopes[id] = s
	}
	return id
}

// perCPU are a run's load facts as a report shows them: its start load
// and peak, per CPU, each nil when unknown.
func perCPU(load gate.Load) (start, peak *float64) {
	if load.Baseline != nil {
		v := load.Baseline.PerCPU()
		start = &v
	}
	if load.End != nil {
		peak = &load.Peak
	}
	return start, peak
}

// runs are the window's runs, judged as gate-runs judges them, with their
// lanes.
func (r *reporter) runs() []ReportRun {
	runs := slices.Clone(r.window)
	r.tx.addOverlaps(runs)
	totals := r.totals()
	out := make([]ReportRun, 0, len(runs))
	for _, run := range runs {
		run = r.judge.judged(run)
		e := ReportRun{Started: run.Run.Started, Run: run.Run.Run, Host: run.Run.Host, Task: run.Task, Result: run.Run.Result,
			Seconds: run.Run.Seconds, Arrival: run.Arrival, Lanes: []ReportLane{}, Sealed: !run.Sealed.IsZero(), Overlaps: run.Overlaps}
		if j := run.Judgement; j != nil {
			e.BaselineRuns, e.Drift = j.Baseline, j.Drift
		}
		e.WarmingUp = run.Run.Result == gate.Pass && e.BaselineRuns < run.Run.Rules.Limits().MinHistory
		if run.Load == nil {
			load := r.judge.load(run)
			run.Load = &load
		}
		e.StartLoad, e.PeakLoad = perCPU(*run.Load)
		if rec := totals[run.Run.Run]; rec != nil {
			for _, l := range rec.Lanes {
				e.Lanes = append(e.Lanes, ReportLane{Name: l.Name, Level: l.Level, Result: l.Result, Seconds: l.Seconds, Detail: r.detail(run, l, gate.KindTest)})
			}
		}
		out = append(out, e)
	}
	return out
}

// measured are the window's passing runs, newest first, each with its
// lane, package and test rows, read in one query, which also seed the
// judge's history reads.
func (r *reporter) measured() ([]StoredGateRun, map[string]gate.Record) {
	rows := r.tx.GateMeasuresOf(r.q.repo.ID, r.ids())
	var runs []StoredGateRun
	recs := map[string]gate.Record{}
	for _, run := range r.window {
		if run.Run.Result != gate.Pass {
			continue
		}
		rec := gate.Record{Run: run.Run}
		if got := rows[run.Run.Run]; got != nil {
			rec.Lanes, rec.Packages, rec.Tests = got.Lanes, got.Packages, got.Tests
		}
		r.judge.rows[r.q.repo.ID+"\x00"+run.Run.Run] = rows[run.Run.Run]
		runs, recs[run.Run.Run] = append(runs, run), rec
	}
	return runs, recs
}

// slowKey groups the slow view's observations: one measurement on one
// host in one scope.
type slowKey struct {
	key         gate.Key
	host, scope string
}

// slow ranks, for lanes, packages and tests in turn, the SlowTop
// measurements with the highest median seconds among the window's passing
// runs' passing observations, by host and scope, as drift counts them.
// Ties go by key, host and scope.
func (r *reporter) slow() []SlowEntry {
	runs, recs := r.measured()
	values := map[slowKey][]float64{}
	for _, run := range runs {
		rec, l := recs[run.Run.Run], run.Run.Rules.Limits()
		scope := r.scopeOf(run, rec.Packages, l)
		for key, v := range gate.Measures(rec, l) {
			if key.Kind != gate.KindRun {
				k := slowKey{key: key, host: run.Run.Host, scope: scope}
				values[k] = append(values[k], v)
			}
		}
	}
	byKind := map[string][]SlowEntry{}
	for k, v := range values {
		_, known := r.scopes[k.scope].Packages[k.key.Name]
		byKind[k.key.Kind] = append(byKind[k.key.Kind], SlowEntry{Key: k.key.String(), Kind: k.key.Kind, Lane: k.key.Lane, Name: k.key.Name,
			Host: k.host, Scope: k.scope, LaneOnly: k.key.Kind == gate.KindLane && !known, Median: gate.Median(v), Samples: len(v)})
	}
	var out []SlowEntry
	for _, kind := range []string{gate.KindLane, gate.KindPackage, gate.KindTest} {
		entries := byKind[kind]
		slices.SortFunc(entries, func(a, b SlowEntry) int {
			return cmp.Or(cmp.Compare(b.Median, a.Median), cmp.Compare(a.Key, b.Key), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Scope, b.Scope))
		})
		out = append(out, entries[:min(len(entries), SlowTop)]...)
	}
	return out
}

// laneOfKey is the lane the key measures in, "" for the run.
func laneOfKey(k gate.Key) string {
	if k.Kind == gate.KindLane {
		return k.Name
	}
	return k.Lane
}

// trend follows the key through the window's runs that ran its lane (every
// run for the run's key), oldest first: each with the measurement's
// seconds and result, or null seconds and why.
func (r *reporter) trend() []TrendPoint {
	ids, k := r.ids(), r.q.key
	lanes := r.totals()
	packages := r.tx.GatePackagesOf(r.q.repo.ID, ids)
	var rows map[string]gate.Record
	if k.Kind == gate.KindPackage || k.Kind == gate.KindTest {
		rows = r.tx.GateRowsNamed(r.q.repo.ID, ids, k.Kind, k.Lane, k.Name)
	}
	out := []TrendPoint{}
	for _, run := range slices.Backward(r.window) {
		p := TrendPoint{Started: run.Run.Started, Run: run.Run.Run, Host: run.Run.Host, Task: run.Task, RunResult: run.Run.Result}
		var pkgs []gate.Package
		if got := packages[run.Run.Run]; got != nil {
			pkgs = got.Packages
		}
		p.Scope = r.scopeOf(run, pkgs, run.Run.Rules.Limits())
		if k.Kind == gate.KindRun {
			p.Seconds, p.Result = &run.Run.Seconds, run.Run.Result
		} else if !r.trendPoint(&p, run, lanes[run.Run.Run], rows[run.Run.Run]) {
			continue
		}
		if n := len(out); n > 0 && (out[n-1].Scope != p.Scope || out[n-1].Host != p.Host) {
			p.ScopeChanged = true
		}
		out = append(out, p)
	}
	return out
}

// trendPoint fills p from the run's lane rows and its rows of the key,
// and reports false when the run did not run the key's lane.
func (r *reporter) trendPoint(p *TrendPoint, run StoredGateRun, lanes *gate.Record, row gate.Record) bool {
	k := r.q.key
	if lanes == nil {
		return false
	}
	i := slices.IndexFunc(lanes.Lanes, func(l gate.Lane) bool { return l.Name == laneOfKey(k) })
	if i < 0 {
		return false
	}
	lane := lanes.Lanes[i]
	switch {
	case k.Kind == gate.KindLane:
		p.Seconds, p.Result = &lane.Seconds, lane.Result
	case len(row.Packages) > 0:
		p.Seconds, p.Result = &row.Packages[0].Seconds, row.Packages[0].Result
	case len(row.Tests) > 0:
		p.Seconds, p.Result = &row.Tests[0].Seconds, row.Tests[0].Result
	default:
		p.Detail = cmp.Or(r.detail(run, lane, k.Kind), DetailNotMeasured)
	}
	return true
}

// stragglers are each passing window run's stragglers, newest run first:
// its passing measurements far above the lower quartile of the same
// measurement in its own baseline runs, chosen as drift chooses them.
func (r *reporter) stragglers() []StragglerEntry {
	runs, recs := r.measured()
	r.tx.addOverlaps(runs)
	out := []StragglerEntry{}
	for _, run := range runs {
		l := run.Run.Rules.Limits()
		history := r.judge.measures(r.q.repo.ID, r.judge.history(run, l), l)
		found := gate.Stragglers(gate.Measures(recs[run.Run.Run], l), history, l)
		if len(found) == 0 {
			continue
		}
		start, peak := perCPU(r.judge.load(run))
		for _, s := range found {
			out = append(out, StragglerEntry{Key: s.String(), Kind: s.Kind, Lane: s.Lane, Name: s.Name, Run: run.Run.Run, Started: run.Run.Started,
				Host: run.Run.Host, Task: run.Task, Seconds: s.Seconds, Reference: s.Reference, Samples: s.Runs, StartLoad: start, PeakLoad: peak, Overlaps: run.Overlaps})
		}
	}
	return out
}
