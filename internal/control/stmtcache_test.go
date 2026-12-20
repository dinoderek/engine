package control

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"testing"
	"time"
)

const counterQuery = "SELECT value FROM counters WHERE name=?"

func openStore(t *testing.T) *Store {
	t.Helper()
	return seededStore(t)
}

// readCounter reads the counter twice in one Read.
func readCounter(t *testing.T, s *Store) {
	t.Helper()
	err := s.Read(context.Background(), func(tx *Tx) error {
		for range 2 {
			var n int
			if err := tx.q.QueryRowContext(tx.ctx, counterQuery, "next").Scan(&n); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func cached(c *stmtCache, query string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stmts[query] != nil
}

func TestRepeatedQueryPreparesOnce(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	readCounter(t, s)
	if !cached(s.reads, counterQuery) {
		t.Fatal("a read query was not cached after its transaction")
	}
	prepared, hits := s.reads.prepared, s.reads.hits.Load()
	for range 3 {
		readCounter(t, s)
	}
	if s.reads.prepared != prepared {
		t.Fatalf("repeated reads prepared %d statements, want %d", s.reads.prepared, prepared)
	}
	// Each read runs the snapshot query and the counter twice.
	if got := s.reads.hits.Load() - hits; got != 9 {
		t.Fatalf("repeated reads ran %d queries on cached statements, want 9", got)
	}
	if cached(s.writes, counterQuery) {
		t.Fatal("a read cached its statement on the writer")
	}
}

// The writer has one connection, held by the transaction: a miss must not
// prepare on it until the transaction ends.
func TestWriteMissesPrepareAfterTheTransaction(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	s.writeTimeout = 2 * time.Second
	const update = "UPDATE counters SET value=value WHERE name=?"
	for range 3 {
		if err := s.Write(context.Background(), func(tx *Tx) error {
			tx.exec(update, "next")
			tx.exec(update, "next")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if !cached(s.writes, update) || s.writes.prepared != 1 {
		t.Fatalf("writes prepared %d statements, want the update once", s.writes.prepared)
	}
	if got := s.writes.hits.Load(); got != 4 {
		t.Fatalf("the later writes ran %d updates on cached statements, want 4", got)
	}
}

// A cached read runs in its transaction: it sees the records as they were
// when the Read began, not a write committed since.
func TestCachedReadKeepsItsSnapshot(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	readCounter(t, s)
	ctx := context.Background()
	err := s.Read(ctx, func(tx *Tx) error {
		var before, after int
		if err := tx.q.QueryRowContext(tx.ctx, counterQuery, "next").Scan(&before); err != nil {
			return err
		}
		if err := s.Write(ctx, func(w *Tx) error {
			w.exec("UPDATE counters SET value=value+1 WHERE name='next'")
			return nil
		}); err != nil {
			return err
		}
		if err := tx.q.QueryRowContext(tx.ctx, counterQuery, "next").Scan(&after); err != nil {
			return err
		}
		if before != after {
			t.Errorf("a cached read saw a later commit: %d then %d", before, after)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.reads.hits.Load() < 3 {
		t.Fatal("the reads did not run on cached statements")
	}
}

// A query run again while its own rows are open runs as text, so the outer
// scan still reads every row.
func TestQueryInsideItsOwnScan(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	const each = "SELECT value FROM json_each(?)"
	var scan func(tx *Tx, nested bool) []int
	scan = func(tx *Tx, nested bool) []int {
		var got []int
		tx.rows(func(rows *sql.Rows) error {
			var v int
			if err := rows.Scan(&v); err != nil {
				return err
			}
			got = append(got, v)
			if nested {
				if inner := scan(tx, false); len(inner) != 3 {
					t.Errorf("the inner scan read %v", inner)
				}
			}
			return nil
		}, each, "[1,2,3]")
		return got
	}
	for range 2 {
		err := s.Read(context.Background(), func(tx *Tx) error {
			if got := scan(tx, true); !slices.Equal(got, []int{1, 2, 3}) {
				t.Errorf("the outer scan read %v", got)
			}
			return tx.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !cached(s.reads, each) {
		t.Fatal("the scanned query was not cached")
	}
}

func TestQueryErrorsMatchUnprepared(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	const bad = "SELECT nope FROM counters WHERE name=?"
	for range 2 {
		err := s.Read(context.Background(), func(tx *Tx) error {
			var n int
			return tx.q.QueryRowContext(tx.ctx, bad, "next").Scan(&n)
		})
		if err == nil {
			t.Fatal("a bad query succeeded")
		}
	}
	if cached(s.reads, bad) {
		t.Fatal("a query that fails to prepare was cached")
	}
}

// A query that fails as it runs fails the same way on its cached statement.
func TestRunErrorsMatchUncached(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	const insert = "INSERT INTO counters(name, value) VALUES(?, ?)"
	var errs []string
	for range 2 {
		err := s.Write(context.Background(), func(tx *Tx) error {
			tx.exec(insert, "next", 1)
			return nil
		})
		if err == nil {
			t.Fatal("a duplicate counter was inserted")
		}
		errs = append(errs, err.Error())
	}
	if s.writes.hits.Load() != 1 {
		t.Fatal("the second insert did not run on its cached statement")
	}
	if errs[0] != errs[1] {
		t.Fatalf("uncached and cached errors differ: %q and %q", errs[0], errs[1])
	}
}

func TestCloseReleasesStatements(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	readCounter(t, s)
	s.reads.mu.Lock()
	stmt := s.reads.stmts[counterQuery]
	s.reads.mu.Unlock()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(s.reads.stmts) != 0 || len(s.writes.stmts) != 0 {
		t.Fatal("Close kept cached statements")
	}
	var n int
	if err := stmt.QueryRow("next").Scan(&n); err == nil || err.Error() != "sql: statement is closed" {
		t.Fatalf("a cached statement outlived Close: %v", err)
	}
	if err := s.Read(context.Background(), func(*Tx) error { return nil }); err == nil || err.Error() != "store is closed" {
		t.Fatalf("a read after Close: %v", err)
	}
	// A prepare that finishes after Close keeps nothing.
	s.reads.prepare(context.Background(), []string{counterQuery})
	if cached(s.reads, counterQuery) {
		t.Fatal("a prepare after Close cached a statement")
	}
}

func TestConcurrentReadsAndClose(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	readCounter(t, s)
	var wg sync.WaitGroup
	// Close waits until every reader has read once, so it races reads in
	// flight rather than readers yet to start.
	var started sync.WaitGroup
	for range 8 {
		started.Add(1)
		wg.Go(func() {
			first := true
			for {
				err := s.Read(context.Background(), func(tx *Tx) error {
					var n int
					return tx.q.QueryRowContext(tx.ctx, counterQuery, "next").Scan(&n)
				})
				if first {
					started.Done()
					first = false
				}
				if err != nil {
					return
				}
			}
		})
	}
	started.Wait()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := s.Read(context.Background(), func(*Tx) error { return nil }); err == nil {
		t.Fatal("a read after Close succeeded")
	}
}
