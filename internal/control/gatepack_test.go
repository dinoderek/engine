package control

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// unpacked is a service whose repository r1 has n runs stored as rows
// alone, what every reader returns for them, and their IDs, oldest first.
func unpacked(t *testing.T, n int) (s Service, runs []string, want map[string]any) {
	t.Helper()
	s = service(t)
	for i := range n {
		runs = append(runs, fmt.Sprintf("run-%02d", i))
		at := s.now().Add(time.Duration(i-n) * time.Hour)
		putRun(t, s, "r1", interleaved(runs[i], at), at)
		writeTx(t, s, func(tx *Tx) { storeAsRows(tx, "r1", runs[i]) })
	}
	return s, runs, gateReads(t, s, "r1", runs)
}

// packer is s's conversion without its pauses, and the lines it logs.
func packer(s Service) (*gatePacker, func() []string) {
	var mu sync.Mutex
	var logged []string
	s.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	return &gatePacker{s: s, kept: map[gateRunKey]bool{}}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), logged...)
	}
}

// wantPacked fails unless every run reads as it did and is stored once: in
// blocks when packed says so, else in rows.
func wantPacked(t *testing.T, s Service, runs []string, want map[string]any, packed func(i int) bool) {
	t.Helper()
	for i, run := range runs {
		where := "run='" + run + "'"
		rows, blocks := rowsWhere(t, s, "gate_rows", where+" AND "+packable), rowsWhere(t, s, "gate_blocks", where)
		if (blocks == 3) != packed(i) || (rows == 0) != packed(i) || rows > 0 && blocks > 0 {
			t.Errorf("%s has %d rows to pack and %d blocks", run, rows, blocks)
		}
	}
	for name, got := range gateReads(t, s, "r1", runs) {
		if !reflect.DeepEqual(got, want[name]) {
			t.Errorf("%s reads differently", name)
		}
	}
}

func every(int) bool { return true }

// The conversion packs every run and ends. It passes over what is packed,
// runs of lanes alone included, and writes nothing once done.
func TestStoredRunsAreConverted(t *testing.T) {
	t.Parallel()
	s, runs, want := unpacked(t, 5)
	putRun(t, s, "r0", laneOnly("bare", s.now(), 5), s.now())
	putRun(t, s, "r2", gateRecord("packed", s.now()), s.now())
	p, logged := packer(s)
	p.run(t.Context())
	wantPacked(t, s, runs, want, every)
	if n := rowsWhere(t, s, "gate_blocks", "kind<>'package' AND expires IS NULL OR kind='package' AND expires IS NOT NULL"); n != 0 {
		t.Errorf("%d blocks expire otherwise than their rows", n)
	}
	wrote := false
	s.Store.trace = func(query string, _ []any) { wrote = wrote || !strings.HasPrefix(query, "SELECT") }
	p.run(t.Context())
	if wrote || len(logged()) > 0 {
		t.Errorf("a second run wrote %v, logged %q", wrote, logged())
	}
}

// The conversion runs beside submitted runs, deletions and reads: a read
// sees each run whole throughout, and every run ends stored once.
func TestTheConversionRunsBesideOtherWork(t *testing.T) {
	t.Parallel()
	s, runs, want := unpacked(t, 12)
	p, logged := packer(s)
	done := make(chan struct{})
	go func() { defer close(done); p.run(t.Context()) }()
	added := 0
	for converting := true; converting || added < 5; added++ {
		id := fmt.Sprintf("new-%03d", added)
		putRun(t, s, "r2", interleaved(id, s.now()), s.now())
		if added%2 == 1 {
			writeTx(t, s, func(tx *Tx) { tx.DeleteGateRun("r2", id) })
		}
		for name, got := range gateReads(t, s, "r1", runs) {
			if !reflect.DeepEqual(got, want[name]) {
				t.Fatalf("%s reads differently while runs are converted", name)
			}
		}
		select {
		case <-done:
			converting = false
		default:
		}
	}
	<-done
	wantPacked(t, s, runs, want, every)
	if n, want := rowsWhere(t, s, "gate_blocks", "repo='r2'"), 3*((added+1)/2); n != want || len(logged()) > 0 {
		t.Errorf("%d blocks of the runs submitted meanwhile, want %d; logged %q", n, want, logged())
	}
}

// Stopped between two runs or within one, the conversion leaves each run
// whole, in rows or in blocks, and a restart ends with every run once.
func TestAnInterruptedConversionCarriesOn(t *testing.T) {
	t.Parallel()
	for name, stopAt := range map[string]string{
		"between runs":               "SELECT repo, started, run",
		"with the blocks written":    "SELECT run, kind, scope, count",
		"as the rows are deleted":    "DELETE FROM gate_rows",
		"as the first rows are read": "SELECT kind, scope",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, runs, want := unpacked(t, 4)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			seen := 0
			s.Store.trace = func(query string, _ []any) {
				if strings.HasPrefix(query, stopAt) {
					if seen++; seen == 3 {
						stop()
					}
				}
			}
			p, logged := packer(s)
			p.run(ctx)
			s.Store.trace = nil
			if ctx.Err() == nil || len(logged()) > 0 {
				t.Fatalf("not interrupted, or logged %q", logged())
			}
			wantPacked(t, s, runs, want, func(i int) bool { return i < 2 })
			p, _ = packer(s)
			p.run(t.Context())
			wantPacked(t, s, runs, want, every)
		})
	}
}

// A run whose rows do not come back as they are keeps them, is logged once
// and holds up no other run.
func TestARunThatDoesNotMatchKeepsItsRows(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{
		"a row over two lines":  `data=replace(data,'{"kind":"test",','{"kind":"test",'||char(10))`,
		"an empty row":          "data=''",
		"rows expiring apart":   "expires='2027-01-01'",
		"an unexpected no-date": "expires=NULL",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, runs, _ := unpacked(t, 3)
			writeTx(t, s, func(tx *Tx) {
				tx.exec("UPDATE gate_rows SET " + edit + " WHERE rowid=(SELECT max(rowid) FROM gate_rows WHERE run='run-01' AND kind='test')")
			})
			before := rowsWhere(t, s, "gate_rows", "run='run-01'")
			p, logged := packer(s)
			p.run(t.Context())
			p.pass(t.Context())
			for i, run := range runs {
				rows, blocks := rowsWhere(t, s, "gate_rows", "run='"+run+"' AND "+packable), rowsWhere(t, s, "gate_blocks", "run='"+run+"'")
				if kept := i == 1; kept != (rows > 0) || kept != (blocks == 0) {
					t.Errorf("%s has %d rows to pack and %d blocks", run, rows, blocks)
				}
			}
			if after := rowsWhere(t, s, "gate_rows", "run='run-01'"); after != before {
				t.Errorf("run-01 has %d rows, had %d", after, before)
			}
			if got := logged(); len(got) != 1 || !strings.HasPrefix(got[0], "gate run run-01 of r1 stays unpacked: ") {
				t.Errorf("logged %q", got)
			}
		})
	}
}

// A database that fails a run is logged once while it fails the same way,
// passes on to the next run, and is tried again.
func TestAFailedConversionIsTriedAgain(t *testing.T) {
	t.Parallel()
	s, runs, want := unpacked(t, 4)
	writeTx(t, s, func(tx *Tx) {
		tx.exec("CREATE TRIGGER full BEFORE INSERT ON gate_blocks WHEN NEW.run<>'run-03' BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	})
	p, logged := packer(s)
	if !p.pass(t.Context()) {
		t.Error("a pass that failed runs asks for no other")
	}
	wantPacked(t, s, runs, want, func(i int) bool { return i == 3 })
	if got := logged(); len(got) != 1 || !strings.Contains(got[0], "disk full") {
		t.Errorf("logged %q", got)
	}
	writeTx(t, s, func(tx *Tx) { tx.exec("DROP TRIGGER full") })
	p.run(t.Context())
	wantPacked(t, s, runs, want, every)
}
