package control

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// storeAsRows gives a stored run the shape it had before blocks: a row in
// gate_rows for each of its measurements, in its record's order.
func storeAsRows(tx *Tx, repo, run string) {
	rec := tx.GateRecordOf(repo, run)
	stored, _ := tx.GateRunOf(repo, run)
	expires := stored.Stored.Add(gateRowRetention).UTC().Format(timeLayout)
	tx.exec("DELETE FROM gate_rows WHERE repo=? AND run=?", repo, run)
	tx.exec("DELETE FROM gate_blocks WHERE repo=? AND run=?", repo, run)
	put := func(kind, scope string, expiring bool, row any) {
		var at any
		if expiring {
			at = expires
		}
		tx.exec("INSERT INTO gate_rows(repo,run,kind,scope,expires,data) VALUES(?,?,?,?,?,?)", repo, run, kind, scope, at, tx.encode(row))
	}
	for _, l := range rec.Lanes {
		put(gate.KindLane, "", false, l)
	}
	for _, p := range rec.Packages {
		put(gate.KindPackage, "", false, p)
	}
	for _, c := range rec.Tests {
		put(gate.KindTest, "", true, c)
	}
	for _, c := range rec.Coverage {
		put(gate.KindCoverage, c.Scope, c.Scope == gate.ScopeFile, c)
	}
}

// The race detector slows the thousands of individual INSERTs needed to
// rebuild a large fixture. Allow extra time only for that rewrite.
func storeLargeRunsAsRows(t *testing.T, s Service, repo string, runs ...string) {
	t.Helper()
	timeout := s.Store.writeTimeout
	s.Store.writeTimeout = time.Minute
	defer func() { s.Store.writeTimeout = timeout }()
	writeTx(t, s, func(tx *Tx) {
		for _, run := range runs {
			storeAsRows(tx, repo, run)
		}
	})
}

func writeTx(t *testing.T, s Service, fn func(*Tx)) {
	t.Helper()
	if err := s.Store.Write(bg, func(tx *Tx) error { fn(tx); return tx.Err() }); err != nil {
		t.Fatal(err)
	}
}

// rowsWhere is the number of the table's rows that where keeps.
func rowsWhere(t *testing.T, s Service, table, where string) (n int) {
	t.Helper()
	if err := s.Store.writer.QueryRow("SELECT count(*) FROM " + table + " WHERE " + where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// interleaved is gateRecord with a second lane, whose rows alternate with
// the first's in every kind, so no scope's or lane's rows are together.
func interleaved(run string, started time.Time) gate.Record {
	rec := gateRecord(run, started)
	rec.Run.Lanes = "lint,unit,web"
	rec.Lanes = append(rec.Lanes, gate.Lane{Kind: gate.KindLane, Name: "web", Seconds: 9, Result: gate.Pass, Level: gate.LevelCoverage})
	rec.Packages = append(rec.Packages, gate.Package{Kind: gate.KindPackage, Lane: "web", Name: "internal/cli", Seconds: 2, Result: gate.Pass},
		gate.Package{Kind: gate.KindPackage, Lane: "unit", Name: "a \"quoted\"\n<pack> é", Seconds: 1, Result: gate.Skip})
	rec.Tests = append(rec.Tests, gate.Test{Kind: gate.KindTest, Lane: "web", Name: "internal/cli TestOther", Seconds: 3, Result: gate.Pass},
		gate.Test{Kind: gate.KindTest, Lane: "unit", Name: "a \"quoted\"\n<test> é", Seconds: 1e-7, Result: gate.Skip})
	cover := func(scope, name string, covered int) gate.Coverage {
		return gate.Coverage{Kind: gate.KindCoverage, Lane: "web", Scope: scope, Name: name, Unit: gate.UnitLines, Covered: covered, Total: 90}
	}
	rec.Coverage = append(rec.Coverage, cover(gate.ScopeFile, "b.ts", 1), cover(gate.ScopeFile, "a.ts", 2), cover(gate.ScopeTotal, "", 3),
		cover(gate.ScopePackage, "src", 4), cover(gate.ScopeFile, "c.ts", 5), cover(gate.ScopePackage, "lib", 6))
	return rec
}

// generatedGate is gateRecord with n generated tests over their packages, the
// same for the same n: names of real length, and times as JUnit gives them.
func generatedGate(run string, started time.Time, n int) gate.Record {
	words := strings.Fields("accepts account archive batch cancels comment deadline device export filter group history imports invoice keeps ledger member merge order owner page payment permission quota rejects reports retries route sample session skips stores summary sync task thread upload user waits webhook")
	r := rand.New(rand.NewPCG(1, uint64(n)))
	rec := gateRecord(run, started)
	rec.Tests, rec.Packages = nil, nil
	pkg := ""
	for i := range n {
		if i%19 == 0 {
			pkg = fmt.Sprintf("com.example.%s.%s.File%dTest", words[r.IntN(len(words))], words[r.IntN(len(words))], i/19)
			rec.Packages = append(rec.Packages, gate.Package{Kind: gate.KindPackage, Lane: "unit", Name: pkg, Seconds: float64(r.IntN(9000)) / 1000, Result: gate.Pass})
		}
		name := make([]string, 4+r.IntN(9))
		for k := range name {
			name[k] = words[r.IntN(len(words))]
		}
		rec.Tests = append(rec.Tests, gate.Test{Kind: gate.KindTest, Lane: "unit", Name: fmt.Sprintf("%s %s %d", pkg, strings.Join(name, " "), i),
			Seconds: float64(r.IntN(400)) / 1000, Result: gate.Pass})
	}
	return rec
}

// largeGate is how many tests a large gate has. The race detector slows the
// store many times over, so a build with it takes a tenth.
func largeGate() int {
	if raceEnabled {
		return 6000
	}
	return 60000
}

// gateReads is what every reader of a run's rows returns for runs.
func gateReads(t *testing.T, s Service, repo string, runs []string) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := s.Store.Read(bg, func(tx *Tx) error {
		for _, run := range runs {
			out["record "+run] = tx.GateRecordOf(repo, run)
		}
		out["totals"], out["measures"], out["packages"] = tx.GateTotalsOf(repo, runs), tx.GateMeasuresOf(repo, runs), tx.GatePackagesOf(repo, runs)
		for _, c := range [][3]string{{gate.KindLane, "", "unit"}, {gate.KindPackage, "unit", "internal/cli"}, {gate.KindPackage, "web", "internal/cli"},
			{gate.KindTest, "unit", "internal/cli TestOther"}, {gate.KindTest, "web", "internal/cli TestOther"}, {gate.KindTest, "web", "internal/cli TestRun/sub"},
			{gate.KindTest, "unit", "a \"quoted\"\n<test> é"}, {gate.KindPackage, "unit", "a \"quoted\"\n<pack> é"}, {gate.KindTest, "unit", "internal/cli"}} {
			out[fmt.Sprintf("named %q", c)] = tx.GateRowsNamed(repo, runs, c[0], c[1], c[2])
		}
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every reader returns the same rows in the same order whether a run is
// stored as rows or as blocks, and its record is the one submitted.
func TestEveryReaderReadsBlocksAsItReadsRows(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	untested, bare := gateRecord("untested", at), laneOnly("bare", at, 5)
	untested.Tests, untested.Coverage = nil, untested.Coverage[2:]
	records := map[string]gate.Record{"plain": gateRecord("plain", at), "interleaved": interleaved("interleaved", at), "untested": untested,
		"bare": bare, "many": generatedGate("many", at, largeGate())}
	s := service(t)
	var runs []string
	for name, rec := range records {
		runs = append(runs, name)
		putRun(t, s, "r1", rec, at)
	}
	if n := rowsWhere(t, s, "gate_rows", packable); n != 0 {
		t.Fatalf("%d rows a block should hold", n)
	}
	if blocks := rowsWhere(t, s, "gate_blocks", "run='bare'"); blocks != 0 {
		t.Errorf("a run of lanes alone has %d blocks", blocks)
	}
	packed := gateReads(t, s, "r1", runs)
	for name, rec := range records {
		got := packed["record "+name].(gate.Record)
		got.Run = rec.Run
		if !reflect.DeepEqual(got, rec) {
			t.Errorf("%s reads back changed", name)
		}
	}
	storeLargeRunsAsRows(t, s, "r1", runs...)
	if n := rowsWhere(t, s, "gate_blocks", "TRUE"); n != 0 {
		t.Fatalf("%d blocks left", n)
	}
	for name, want := range gateReads(t, s, "r1", runs) {
		if !reflect.DeepEqual(packed[name], want) {
			t.Errorf("%s: blocks and rows read differently", name)
		}
	}
}

// Judgements, report views and their pages are the same over rows, blocks
// and a mix of them.
func TestJudgementsAndReportsReadBlocksAsRows(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	var runs []string
	for i := range 12 {
		started := now.Add(time.Duration(i-20) * 10 * time.Minute)
		rec := interleaved(fmt.Sprintf("run-%02d", i), started)
		rec.Run.Branch = "main"
		rec.Lanes[1].Seconds, rec.Packages[0].Seconds, rec.Tests[0].Seconds = 84, 40, 5
		if i == 11 { // slower, so that it drifts and has stragglers
			rec.Run.Seconds, rec.Run.Branch = 200, "feat/x"
			rec.Lanes[1].Seconds, rec.Packages[0].Seconds, rec.Tests[0].Seconds = 200, 150, 60
		}
		sampled(t, s, started)
		runs = append(runs, rec.Run.Run)
		run := StoredGateRun{Run: rec.Run, RepoID: repo.ID, Arrival: ArrivalSubmitted, Stored: *now}
		if i == 11 {
			run.Task = task.ID
		}
		writeTx(t, s, func(tx *Tx) { tx.PutGateRun(run, rec, now.Add(gateRowRetention)) })
	}
	pages := func() map[string]string {
		out := map[string]string{"gate-runs": string(Encode(call(t, s, op, Request{Op: "gate-runs", ID: repo.ID}).GateRuns))}
		for _, sel := range []GateReportRequest{{}, {View: ReportSlow}, {View: ReportStragglers}, {View: ReportCoverage, DefaultBranch: "main"},
			{View: ReportTrend, Key: "test:unit:internal/cli TestRun/sub"}, {View: ReportTrend, Key: "package:unit:internal/cli"}, {View: ReportTrend, Key: "lane:unit"}} {
			page := report(t, s, repo.ID, sel, 5)
			out[sel.View+" "+sel.Key] = string(Encode(page))
			if sel.Cursor = page.Next; sel.Cursor != "" {
				out[sel.View+" "+sel.Key+" next"] = string(Encode(report(t, s, repo.ID, sel, 5)))
			}
		}
		out["adoption"] = string(Encode(call(t, s, op, Request{Op: "gate-adoption"}).Report))
		return out
	}
	want := pages()
	if !strings.Contains(want["gate-runs"], `"drift":[`) || !strings.Contains(want[ReportCoverage+" "], gate.PackageTimes) {
		t.Fatalf("the fixture shows no drift or no coverage scope: %s", want)
	}
	for name, only := range map[string]func(i int) bool{"half in rows": func(i int) bool { return i%2 == 0 }, "all in rows": func(int) bool { return true }} {
		writeTx(t, s, func(tx *Tx) {
			for i, run := range runs {
				if only(i) {
					storeAsRows(tx, repo.ID, run)
				}
			}
		})
		for page, got := range pages() {
			if got != want[page] {
				t.Errorf("%s: %s reads\n%s\nwant\n%s", name, page, got, want[page])
			}
		}
	}
}

// A block that is damaged, holds another number of rows or holds a row that
// does not decode is an error naming its run, from every reader of it.
func TestAnUnreadableBlockIsAnErrorNamingItsRun(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]string{
		"not compressed": "data=x'00'",
		"cut short":      "data=substr(data,1,length(data)-9)",
		"a row short":    "count=count+1",
		"not JSON":       "data=(SELECT data FROM gate_blocks WHERE kind='junk')",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			putRun(t, s, "r1", gateRecord("run-1", s.now()), s.now())
			writeTx(t, s, func(tx *Tx) {
				tx.putGateBlock(&gateBlock{repo: "r2", run: "x", kind: "junk", count: 1, lines: [][]byte{[]byte(`{"name":"internal/cli"`)}})
				tx.exec("UPDATE gate_blocks SET count=1 WHERE repo='r1' AND " + map[bool]string{true: "TRUE", false: "FALSE"}[name == "not JSON"])
				tx.exec("UPDATE gate_blocks SET " + damage + " WHERE repo='r1'")
			})
			for reader, read := range map[string]func(*Tx){
				"GateRecordOf":   func(tx *Tx) { tx.GateRecordOf("r1", "run-1") },
				"GateMeasuresOf": func(tx *Tx) { tx.GateMeasuresOf("r1", []string{"run-1"}) },
				"GatePackagesOf": func(tx *Tx) { tx.GatePackagesOf("r1", []string{"run-1"}) },
				"GateRowsNamed":  func(tx *Tx) { tx.GateRowsNamed("r1", []string{"run-1"}, gate.KindTest, "unit", "internal/cli") },
			} {
				err := s.Store.Read(bg, func(tx *Tx) error { read(tx); return tx.Err() })
				if !errors.Is(err, errGateBlock) || !strings.Contains(err.Error(), "run-1") {
					t.Errorf("%s: %v", reader, err)
				}
			}
			// What no block holds is still read.
			if err := s.Store.Read(bg, func(tx *Tx) error { tx.GateTotalsOf("r1", []string{"run-1"}); return tx.Err() }); err != nil {
				t.Error(err)
			}
		})
	}
}

// Expiry takes the test and file coverage blocks, a bounded number at a
// time, and leaves the packages. Deleting or replacing a run leaves nothing
// of it behind.
func TestBlocksExpireAndGoWithTheirRun(t *testing.T) {
	t.Parallel()
	s := service(t)
	at := s.now()
	for i := range gateBlockSweepLimit {
		putRun(t, s, "r1", gateRecord(fmt.Sprintf("run-%02d", i), at), at.Add(time.Duration(i)*time.Second))
	}
	sweep := func(now time.Time) (n int) {
		writeTx(t, s, func(tx *Tx) { n = tx.DeleteExpiredGateRows(now, 100) })
		return n
	}
	if n := sweep(at.Add(gateRowRetention)); n != 0 {
		t.Errorf("%d blocks went before they expired", n)
	}
	for i, want := range []int{gateBlockSweepLimit, gateBlockSweepLimit, 0} {
		if n := sweep(at.Add(gateRowRetention + time.Hour)); n != want {
			t.Errorf("sweep %d deleted %d, want %d", i, n, want)
		}
	}
	if left, packages := rowsWhere(t, s, "gate_blocks", "TRUE"), rowsWhere(t, s, "gate_blocks", "kind='package'"); left != gateBlockSweepLimit || packages != left {
		t.Errorf("%d blocks left, %d of packages, want every package block alone", left, packages)
	}
	replaced := gateRecord("run-01", at)
	replaced.Packages, replaced.Tests, replaced.Coverage = nil, nil, nil
	putRun(t, s, "r1", replaced, at)
	writeTx(t, s, func(tx *Tx) { tx.DeleteGateRun("r1", "run-00") })
	if n := rowsWhere(t, s, "gate_blocks", "run IN ('run-00','run-01')") + rowsWhere(t, s, "gate_rows", "run='run-00' OR run='run-01' AND kind<>'lane'"); n != 0 {
		t.Errorf("%d rows and blocks outlive their runs", n)
	}
}

// gateCasesVar sets how many cases TestARunsBlocksTakeASixthOfItsRows
// stores, to measure a gate of real size:
//
//	ENGINE_GATE_CASES=63000 go test ./internal/control -run TestARunsBlocks -v
const gateCasesVar = "ENGINE_GATE_CASES"

// A run's blocks take at most a sixth of the space its rows took, their
// indexes counted.
func TestARunsBlocksTakeASixthOfItsRows(t *testing.T) {
	t.Parallel()
	n := 5000
	if set, err := strconv.Atoi(os.Getenv(gateCasesVar)); err == nil {
		n = set
	}
	s := Service{Store: openAt(t, filepath.Join(t.TempDir(), "control.db")), Now: fixtureNow}
	used := func() (bytes int) {
		var pages, free, size int
		for pragma, v := range map[string]*int{"page_count": &pages, "freelist_count": &free, "page_size": &size} {
			if err := s.Store.writer.QueryRow("PRAGMA " + pragma).Scan(v); err != nil {
				t.Fatal(err)
			}
		}
		return (pages - free) * size
	}
	timed := func(what string, fn func()) {
		begun := time.Now()
		fn()
		t.Logf("%s: %v", what, time.Since(begun).Round(time.Millisecond))
	}
	rec := generatedGate("run", fixtureNow(), n)
	empty := used()
	timed("store the run", func() { putRun(t, s, "r1", rec, fixtureNow()) })
	blocks := used() - empty
	timed("store its rows instead", func() { storeLargeRunsAsRows(t, s, "r1", "run") })
	rows := used() - empty
	timed("convert them", func() { writeTx(t, s, func(tx *Tx) { tx.fail(tx.packGateRun("r1", "run")) }) })
	if after := used() - empty; after > blocks+rows/100 {
		t.Errorf("converted, the run takes %d bytes, not the %d it takes stored in blocks", after, blocks)
	}
	t.Logf("%d cases: %d KiB in blocks, %d KiB in rows, a factor of %.1f", n, blocks>>10, rows>>10, float64(rows)/float64(blocks))
	if blocks*6 > rows {
		t.Errorf("blocks take %d bytes, over a sixth of the rows' %d", blocks, rows)
	}
}

// A block gives back every line in order, the empty places included.
func TestPackingGivesBackEveryLine(t *testing.T) {
	t.Parallel()
	s := service(t)
	b := &gateBlock{repo: "r1", run: "x", kind: gate.KindCoverage, scope: gate.ScopeFile}
	b.skip()
	b.add(`{"a":1}`)
	b.skip()
	b.skip()
	b.add(`{"b":"é"}`)
	b.skip()
	writeTx(t, s, func(tx *Tx) {
		tx.putGateBlock(b)
		tx.gateBlocks("r1", []string{"x"}, "TRUE", func(got *gateBlock) error {
			if !got.same(b) {
				t.Errorf("read back %q, want %q", got.lines, b.lines)
			}
			return nil
		})
	})
	if joined := bytes.Join(b.lines, []byte("|")); string(joined) != `|{"a":1}|||{"b":"é"}|` {
		t.Errorf("lines %s", joined)
	}
}
