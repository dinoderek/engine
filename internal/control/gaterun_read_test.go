package control

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// gate-runs lists a repository's runs, named by ID or slug, newest first,
// each with its lane rows and total coverage rows only, up to its limit.
func TestGateRunsListsARepositorysRunsNewestFirst(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	second := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Second", Slug: "owner/second", Remote: "git@example.test:owner/second.git"}}).Item
	t0 := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	for i, id := range []string{"middle", "newest", "oldest"} {
		started := map[int]time.Time{0: t0, 1: t0.Add(time.Hour), 2: t0.Add(-time.Hour)}[i]
		call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, gateRecord(id, started))})
	}
	elsewhere := gateRecord("elsewhere", t0)
	elsewhere.Run.Repo = second.Slug
	call(t, s, op, Request{Op: "gate-submit", Body: encoded(t, elsewhere)})
	ids := func(runs []StoredGateRun) string {
		var out []string
		for _, r := range runs {
			out = append(out, r.Run.Run)
		}
		return strings.Join(out, ",")
	}
	byID := call(t, s, op, Request{Op: "gate-runs", ID: repo.ID}).GateRuns
	if got := ids(byID); got != "newest,middle,oldest" {
		t.Errorf("runs by repository ID: %s", got)
	}
	if got := ids(call(t, s, op, Request{Op: "gate-runs", ID: "owner/demo", Limit: 2}).GateRuns); got != "newest,middle" {
		t.Errorf("runs by slug, at most two: %s", got)
	}
	rec := gateRecord("newest", t0.Add(time.Hour))
	if !reflect.DeepEqual(byID[0].Lanes, rec.Lanes) || !reflect.DeepEqual(byID[0].Coverage, rec.Coverage[:1]) {
		t.Errorf("the newest run's lanes %+v and coverage %+v", byID[0].Lanes, byID[0].Coverage)
	}
	if got := ids(call(t, s, op, Request{Op: "gate-runs", ID: second.ID}).GateRuns); got != "elsewhere" {
		t.Errorf("the second repository's runs: %s", got)
	}
	reject(t, s, op, Request{Op: "gate-runs", ID: "owner/unknown"}, 404)
	reject(t, s, op, Request{Op: "gate-runs", ID: plan.ID}, 404)
	reject(t, s, op, Request{Op: "gate-runs", ID: repo.ID, Limit: MaxGateRunsLimit + 1}, 400)
	reject(t, s, op, Request{Op: "gate-runs", ID: repo.ID, Limit: -1}, 400)
	reject(t, s, op, Request{Op: "list", Limit: 3}, 400)
	task := newTask(t, s, repo.ID, approve(t, s, plan).ID)
	worker, _ := dispatch(t, s, task)
	reject(t, s, worker, Request{Op: "gate-runs", ID: repo.ID}, 403)
}

// Each gate accessor that selects by a key is one indexed query.
func TestEveryGateAccessorIsAnIndexedQuery(t *testing.T) {
	t.Parallel()
	store := openAt(t, fixtureDB(t))
	e := &explaining{t: t, db: store.readers}
	tx := &Tx{ctx: context.Background(), q: e}
	at := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		read  func()
		index string
	}{
		"GateRunOf":         {func() { tx.GateRunOf("r1", "x") }, "PRIMARY KEY"},
		"GateRunOfAttempt":  {func() { tx.GateRunOfAttempt("a4", at) }, "gate_runs_attempt"},
		"GateRunsOf":        {func() { tx.GateRunsOf("r1", 300) }, "gate_runs_started"},
		"GateRunsStartedAt": {func() { tx.GateRunsStartedAt("r1", at) }, "gate_runs_started"},
		"GateRecordOf":      {func() { tx.GateRecordOf("r1", "x") }, "gate_rows_run"},
		"GateTotalsOf":      {func() { tx.GateTotalsOf("r1", []string{"x", "y"}) }, "gate_rows_run"},
		"GatePackagesOf":    {func() { tx.GatePackagesOf("r1", []string{"x", "y"}) }, "gate_rows_run"},
		"GateRunWindow":     {func() { tx.GateRunWindow("r1", "mac", at, "x", 20) }, "gate_runs_started"},
		"GateRowsNamed":     {func() { tx.GateRowsNamed("r1", []string{"x", "y"}, "test", "unit", "a") }, "gate_rows_run"},
		"blocks":            {func() { tx.gateBlocks("r1", []string{"x", "y"}, "kind='test'", nil) }, "sqlite_autoindex_gate_blocks_1"},
		"unpacked":          {func() { tx.nextUnpackedGateRun(gateRunKey{}) }, "gate_runs_started"},
	} {
		e.plans = nil
		c.read()
		if tx.err != nil {
			t.Fatalf("%s: %v", name, tx.err)
		}
		for _, step := range e.plans {
			if strings.HasPrefix(step, "SCAN ") && !scansOnlyWhatIsBounded(step) {
				t.Errorf("%s scans: %v", name, e.plans)
			}
		}
		if plans := strings.Join(e.plans, " ") + " "; !strings.Contains(plans, "INDEX "+c.index+" ") && !strings.Contains(plans, "USING "+c.index+" ") {
			t.Errorf("%s does not search %s: %v", name, c.index, e.plans)
		}
	}
	for _, table := range []string{"gate_rows", "gate_blocks"} {
		if plans := explainExpiry(t, store, table); !strings.Contains(plans, table+"_expires") {
			t.Errorf("the sweep of %s does not search its index: %s", table, plans)
		}
	}
}

// explainExpiry is the query plan of the gate row sweep's selection in table.
func explainExpiry(t *testing.T, store *Store, table string) string {
	t.Helper()
	rows, err := store.readers.QueryContext(context.Background(),
		"EXPLAIN QUERY PLAN SELECT rowid FROM "+table+" WHERE expires IS NOT NULL AND expires<? ORDER BY expires LIMIT ?", "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, detail)
	}
	return strings.Join(out, "; ")
}

// A run summary of one passing lane builds a valid, passing record whose
// ID derives from its attempt and start.
func TestASummaryRecordIsValid(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	at := Attempt{ID: "a4", Host: "devbox"}
	rec, err := summaryRecord(Item{Slug: "owner/demo"}, at, gate.Summary{Started: started, Lanes: []gate.SummaryLane{{Lane: "unit", Passed: true, Seconds: 2}}})
	if err != nil || rec.Run.Result != gate.Pass || rec.Run.Run != "summary-a4-20261107T080000.000000000Z" {
		t.Errorf("a passing summary's record: %+v, %v", rec.Run, err)
	}
}

// emptyGateReads checks that a store without gate runs reads none for its
// repository, and an empty report, not an error, and marks the reads
// checked.
func emptyGateReads(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: "gate-runs", ID: "owner/demo"}).GateRuns; len(got) != 0 {
		t.Errorf("the migrated store shows gate runs: %+v", got)
	}
	ops["gate-runs"] = true
	if got := call(t, s, op, Request{Op: "gate-report", ID: "owner/demo", Report: &GateReportRequest{View: ReportSlow}}).Report; got == nil || len(got.Slow) != 0 || got.Window != 0 {
		t.Errorf("the migrated store shows a gate report: %+v", got)
	}
	ops["gate-report"] = true
	if got := call(t, s, op, Request{Op: "gate-adoption"}).Report; got == nil || len(got.Adoption) == 0 || len(got.Adoption[0].Routes) != 0 {
		t.Errorf("migrated adoption: %+v", got)
	}
	ops["gate-adoption"] = true
}
