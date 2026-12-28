package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// How a gate run reached the server: its record submitted by gate-submit,
// its record found in its run's archive, or built from its attempt's run
// summary.
const (
	ArrivalSubmitted = "submitted"
	ArrivalArchived  = "archived"
	ArrivalSummary   = "summary"
)

// StoredGateRun is a stored gate run: its record's run row, the repository the
// server knows it by, how it arrived, when the server stored it and, when
// known, the task and attempt whose credential or archive brought it.
// Once
// sealed it carries its load facts and judgement, and when; until then a
// reply computes them. A gate-runs read adds its lane rows and total
// coverage rows.
type StoredGateRun struct {
	Run       gate.Run        `json:"run"`
	RepoID    string          `json:"repo_id"`
	Arrival   string          `json:"arrival"`
	Task      string          `json:"task,omitempty"`
	Attempt   string          `json:"attempt,omitempty"`
	Stored    time.Time       `json:"stored"`
	Overlaps  int             `json:"overlaps"`
	Sealed    time.Time       `json:"sealed,omitzero"`
	Load      *gate.Load      `json:"load,omitempty"`
	Judgement *gate.Judgement `json:"judgement,omitempty"`
	Lanes     []gate.Lane     `json:"lanes,omitempty"`
	Coverage  []gate.Coverage `json:"coverage,omitempty"`
}

// gateRunSchema creates the gate runs' tables when absent: a row a run,
// keyed by repository and run, and a row a measurement, in its record's
// order, for lanes, total coverage and package coverage; a block holds the
// rest (gateBlockSchema). A run stored before blocks has a row for each of
// those too until it is converted (RunGatePacking). A test row or a file
// coverage row carries the time it expires; no other row does, so retention
// deletes only those. A run's host, read from its data, keys the runs on a
// host; the unsealed runs have their own index.
const gateRunSchema = `CREATE TABLE IF NOT EXISTS gate_runs (
 repo TEXT NOT NULL, run TEXT NOT NULL, started TEXT NOT NULL, attempt TEXT NOT NULL, data TEXT NOT NULL,
 PRIMARY KEY(repo, run)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS gate_runs_task ON gate_runs(json_extract(data,'$.task'),json_extract(data,'$.run.seconds')) WHERE json_extract(data,'$.run.result')='pass';
CREATE INDEX IF NOT EXISTS gate_runs_started ON gate_runs(repo, started, run);
CREATE INDEX IF NOT EXISTS gate_runs_attempt ON gate_runs(attempt, started);
CREATE INDEX IF NOT EXISTS gate_runs_host ON gate_runs(json_extract(data, '$.run.host'), started);
CREATE INDEX IF NOT EXISTS gate_runs_unsealed ON gate_runs(started) WHERE json_extract(data, '$.sealed') IS NULL;
CREATE TABLE IF NOT EXISTS gate_rows (
 repo TEXT NOT NULL, run TEXT NOT NULL, kind TEXT NOT NULL, scope TEXT NOT NULL, expires TEXT, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS gate_rows_run ON gate_rows(repo, run);
CREATE INDEX IF NOT EXISTS gate_rows_expires ON gate_rows(expires) WHERE expires IS NOT NULL;
` + gateBlockSchema

// PutGateRun stores run and its record's rows, replacing any run of the
// same repository and run ID. Its package, test and file coverage rows go
// into a block each. The record's test rows and file coverage rows expire at
// expires.
func (t *Tx) PutGateRun(run StoredGateRun, rec gate.Record, expires time.Time) {
	t.mustWrite()
	t.DeleteGateRun(run.RepoID, run.Run.Run)
	run.Stored, run.Run.Started = run.Stored.UTC(), run.Run.Started.UTC()
	run.Lanes, run.Coverage, run.Sealed, run.Load, run.Judgement = nil, nil, time.Time{}, nil, nil
	t.exec("INSERT INTO gate_runs(repo,run,started,attempt,data) VALUES(?,?,?,?,?)",
		run.RepoID, run.Run.Run, run.Run.Started.Format(timeLayout), run.Attempt, t.gateData(run))
	until := expires.UTC().Format(timeLayout)
	put := func(kind, scope string, row any) {
		t.exec("INSERT INTO gate_rows(repo,run,kind,scope,data) VALUES(?,?,?,?,?)", run.RepoID, run.Run.Run, kind, scope, t.encode(row))
	}
	packages, tests, files := newGateBlocks(run.RepoID, run.Run.Run)
	tests.expires, files.expires = until, until
	for _, l := range rec.Lanes {
		l.Kind = gate.KindLane
		put(gate.KindLane, "", l)
	}
	for _, p := range rec.Packages {
		p.Kind = gate.KindPackage
		packages.add(t.encode(p))
	}
	for _, c := range rec.Tests {
		c.Kind = gate.KindTest
		tests.add(t.encode(c))
	}
	for _, c := range rec.Coverage {
		c.Kind = gate.KindCoverage
		if c.Scope == gate.ScopeFile {
			files.add(t.encode(c))
			continue
		}
		files.skip()
		put(gate.KindCoverage, c.Scope, c)
	}
	for _, b := range []*gateBlock{packages, tests, files} {
		t.putGateBlock(b)
	}
}

// DeleteGateRun deletes the repository's run, its rows and its blocks.
func (t *Tx) DeleteGateRun(repo, run string) {
	t.mustWrite()
	t.exec("DELETE FROM gate_blocks WHERE repo=? AND run=?", repo, run)
	t.exec("DELETE FROM gate_rows WHERE repo=? AND run=?", repo, run)
	t.exec("DELETE FROM gate_runs WHERE repo=? AND run=?", repo, run)
}

// gateData excludes the live overlap count from storage, even when zero.
func (t *Tx) gateData(run StoredGateRun) string {
	return t.encode(struct {
		StoredGateRun
		Overlaps *int `json:"overlaps,omitempty"`
	}{StoredGateRun: run})
}

// UpdateGateRun seals a run without changing its measurement rows.
func (t *Tx) UpdateGateRun(run StoredGateRun) {
	t.mustWrite()
	run.Lanes, run.Coverage = nil, nil
	t.exec("UPDATE gate_runs SET data=? WHERE repo=? AND run=?", t.gateData(run), run.RepoID, run.Run.Run)
}

// addOverlaps reads intervals once per host across all repositories. For
// each run count starts before its end less ends at or before its start.
func (t *Tx) addOverlaps(runs []StoredGateRun) {
	hosts := map[string][]int{}
	for i, r := range runs {
		hosts[r.Run.Host] = append(hosts[r.Run.Host], i)
	}
	for host, indices := range hosts {
		var starts, ends []time.Time
		t.rows(func(rows *sql.Rows) error {
			var at string
			var seconds float64
			if err := rows.Scan(&at, &seconds); err != nil {
				return err
			}
			start, err := time.Parse(timeLayout, at)
			if err != nil {
				return err
			}
			end := gate.End(gate.Run{Started: start, Seconds: seconds})
			if end.After(start) {
				starts = append(starts, start)
				ends = append(ends, end)
			}
			return nil
		}, `SELECT started,json_extract(data,'$.run.seconds') FROM gate_runs INDEXED BY gate_runs_host
 WHERE json_extract(data,'$.run.host')=? ORDER BY started`, host)
		slices.SortFunc(ends, time.Time.Compare)
		for _, i := range indices {
			start, end := runs[i].Run.Started, gate.End(runs[i].Run)
			if end.After(start) {
				runs[i].Overlaps = sort.Search(len(starts), func(k int) bool { return !starts[k].Before(end) }) - sort.Search(len(ends), func(k int) bool { return ends[k].After(start) }) - 1
			}
		}
	}
}

// GateRunsBefore are up to limit of the repository's passing runs on host that
// started before before, newest first.
func (t *Tx) GateRunsBefore(repo, host string, before time.Time, limit, offset int) []StoredGateRun {
	return fetchAll[StoredGateRun](t, `SELECT data FROM gate_runs INDEXED BY gate_runs_host
 WHERE json_extract(data, '$.run.host')=? AND started<? AND repo=? AND json_extract(data,'$.run.result')='pass' ORDER BY started DESC, run DESC LIMIT ? OFFSET ?`,
		host, before.UTC().Format(timeLayout), repo, limit, offset)
}

// UnsealedGateRuns are up to limit runs not yet sealed that started before
// before, oldest first.
func (t *Tx) UnsealedGateRuns(before time.Time, limit int) []StoredGateRun {
	return fetchAll[StoredGateRun](t, `SELECT data FROM gate_runs INDEXED BY gate_runs_unsealed
 WHERE json_extract(data, '$.sealed') IS NULL AND started<? ORDER BY started LIMIT ?`, before.UTC().Format(timeLayout), limit)
}

// GateRunOf is the repository's run with this ID, if stored.
func (t *Tx) GateRunOf(repo, run string) (StoredGateRun, bool) {
	return fetch[StoredGateRun](t, "SELECT data FROM gate_runs WHERE repo=? AND run=?", repo, run)
}

// GateRunOfAttempt is a run the attempt brought that started at started,
// if one is stored.
func (t *Tx) GateRunOfAttempt(attempt string, started time.Time) (StoredGateRun, bool) {
	return fetch[StoredGateRun](t, "SELECT data FROM gate_runs WHERE attempt=? AND started=? LIMIT 1", attempt, started.UTC().Format(timeLayout))
}

// GateRunsStartedAt are the repository's runs that started at started. It
// names its index: with no statistics, SQLite would walk the repository's
// runs by key instead.
func (t *Tx) GateRunsStartedAt(repo string, started time.Time) []StoredGateRun {
	return fetchAll[StoredGateRun](t, "SELECT data FROM gate_runs INDEXED BY gate_runs_started WHERE repo=? AND started=?", repo, started.UTC().Format(timeLayout))
}

// GateRunsOf are the repository's newest limit runs, newest first.
func (t *Tx) GateRunsOf(repo string, limit int) []StoredGateRun {
	return fetchAll[StoredGateRun](t, "SELECT data FROM gate_runs WHERE repo=? AND "+liveRun+" ORDER BY started DESC, run DESC LIMIT ?", repo, limit)
}

// GateRunWindow are up to limit of the repository's runs, newest first by
// start then run ID, on host unless host is empty, and, unless through is
// zero, none newer than the run through started at with ID run.
func (t *Tx) GateRunWindow(repo, host string, through time.Time, run string, limit int) []StoredGateRun {
	at := "~" // after every stored start: timeLayout begins with a digit
	if !through.IsZero() {
		at = through.UTC().Format(timeLayout)
	}
	return fetchAll[StoredGateRun](t, `SELECT data FROM gate_runs INDEXED BY gate_runs_started
 WHERE repo=? AND (started,run)<=(?,?) AND (?='' OR json_extract(data,'$.run.host')=?) AND `+liveRun+` ORDER BY started DESC, run DESC LIMIT ?`,
		repo, at, run, host, host, limit)
}

// GateRowsNamed are the lane, package or test rows, as kind says, of the
// repository's runs that measure name, in lane unless kind is lane, by run.
func (t *Tx) GateRowsNamed(repo string, runs []string, kind, lane, name string) map[string]gate.Record {
	out := map[string]gate.Record{}
	if len(runs) == 0 {
		return out
	}
	t.gateRows(func(run, rowKind string, data []byte) error {
		rec := out[run]
		err := addGateRow(&rec, rowKind, data)
		out[run] = rec
		return err
	}, `SELECT run, kind, data FROM gate_rows WHERE repo=? AND run IN (SELECT value FROM json_each(?)) AND kind=?
 AND json_extract(data,'$.name')=? AND (kind='lane' OR json_extract(data,'$.lane')=?) ORDER BY rowid`,
		repo, idList(runs), kind, name, lane)
	add := func(b *gateBlock) error {
		if err := b.named(lane, name); err != nil || len(b.lines) == 0 {
			return err
		}
		rec := out[b.run]
		err := b.addTo(&rec)
		out[b.run] = rec
		return err
	}
	switch kind {
	case gate.KindPackage:
		t.gateBlocks(repo, runs, "kind='package'", add)
	case gate.KindTest:
		t.gateBlocks(repo, runs, "kind='test'", add)
	}
	return out
}

// GateRecordOf is the record of the repository's run as stored: its rows
// in their record's order, and no run row, which GateRunOf reads.
func (t *Tx) GateRecordOf(repo, run string) gate.Record {
	if rec := t.gateRecords(repo, []string{run}, "TRUE", "TRUE")[run]; rec != nil {
		return *rec
	}
	return gate.Record{}
}

// GateTotalsOf are the lane rows and total coverage rows of the
// repository's runs, by run, in their records' order.
func (t *Tx) GateTotalsOf(repo string, runs []string) map[string]*gate.Record {
	return t.gateRecords(repo, runs, "kind='lane' OR scope='total'", "")
}

// GateMeasuresOf are the lane, package and test rows of the repository's
// runs, by run, in their records' order.
func (t *Tx) GateMeasuresOf(repo string, runs []string) map[string]*gate.Record {
	return t.gateRecords(repo, runs, "kind<>'coverage'", "kind<>'coverage'")
}

// GatePackagesOf are the package rows of the repository's runs, by run, in
// their records' order.
func (t *Tx) GatePackagesOf(repo string, runs []string) map[string]*gate.Record {
	return t.gateRecords(repo, runs, "kind='package'", "kind='package'")
}

// gateRecords are the rows of the repository's runs, by run, in their
// records' order: those of gate_rows that rows keeps and those of the blocks
// that blocks keeps, both constant conditions, blocks empty for none. A
// condition that keeps the file coverage block keeps every coverage row,
// among which its rows are placed.
func (t *Tx) gateRecords(repo string, runs []string, rows, blocks string) map[string]*gate.Record {
	out := map[string]*gate.Record{}
	if len(runs) == 0 {
		return out
	}
	of := func(run string) *gate.Record {
		if out[run] == nil {
			out[run] = &gate.Record{}
		}
		return out[run]
	}
	t.gateRows(func(run, kind string, data []byte) error { return addGateRow(of(run), kind, data) },
		"SELECT run, kind, data FROM gate_rows WHERE repo=? AND run IN (SELECT value FROM json_each(?)) AND ("+rows+") ORDER BY rowid",
		repo, idList(runs))
	if blocks != "" {
		t.gateBlocks(repo, runs, blocks, func(b *gateBlock) error { return b.addTo(of(b.run)) })
	}
	return out
}

// gateRows runs add on the run, kind and data of each row query finds.
func (t *Tx) gateRows(add func(run, kind string, data []byte) error, query string, args ...any) {
	t.rows(func(rows *sql.Rows) error {
		var run, kind, data string
		if err := rows.Scan(&run, &kind, &data); err != nil {
			return err
		}
		return add(run, kind, []byte(data))
	}, query, args...)
}

// addGateRow decodes one stored row into rec by its kind.
func addGateRow(rec *gate.Record, kind string, data []byte) error {
	switch kind {
	case gate.KindLane:
		return appendRow(&rec.Lanes, data)
	case gate.KindPackage:
		return appendRow(&rec.Packages, data)
	case gate.KindTest:
		return appendRow(&rec.Tests, data)
	case gate.KindCoverage:
		return appendRow(&rec.Coverage, data)
	}
	return fmt.Errorf("control: a gate row of kind %q", kind)
}

func appendRow[T any](rows *[]T, data []byte) error {
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*rows = append(*rows, v)
	return nil
}

// DeleteExpiredGateRows deletes the test and file coverage rows that
// expired before now, soonest expired first: up to limit of those not packed
// and up to gateBlockSweepLimit blocks. It returns how many rows and blocks
// it deleted.
func (t *Tx) DeleteExpiredGateRows(now time.Time, limit int) int {
	t.mustWrite()
	at := now.UTC().Format(timeLayout)
	return t.deleted("DELETE FROM gate_rows WHERE rowid IN (SELECT rowid FROM gate_rows WHERE expires IS NOT NULL AND expires<? ORDER BY expires LIMIT ?)", at, limit) +
		t.deleted("DELETE FROM gate_blocks WHERE rowid IN (SELECT rowid FROM gate_blocks WHERE expires IS NOT NULL AND expires<? ORDER BY expires LIMIT ?)", at, gateBlockSweepLimit)
}

// deleted runs the delete query and returns how many rows it deleted.
func (t *Tx) deleted(query string, args ...any) int {
	if t.err != nil {
		return 0
	}
	res, err := t.q.ExecContext(t.ctx, query, args...)
	t.fail(err)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}
