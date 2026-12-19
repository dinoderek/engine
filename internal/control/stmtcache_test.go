package control

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const counterQuery = "SELECT value FROM counters WHERE name=?"

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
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
	s := openStore(t)
	readCounter(t, s)
	if !cached(s.reads, counterQuery) {
		t.Fatal("a read query was not cached after its transaction")
	}
	prepared := s.reads.prepared
	for range 3 {
		readCounter(t, s)
	}
	if s.reads.prepared != prepared {
		t.Fatalf("repeated reads prepared %d statements, want %d", s.reads.prepared, prepared)
	}
	if cached(s.writes, counterQuery) {
		t.Fatal("a read cached its statement on the writer")
	}
}

// The writer has one connection, held by the transaction: a miss must not
// prepare on it until the transaction ends.
func TestWriteMissesPrepareAfterTheTransaction(t *testing.T) {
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
}

func TestQueryErrorsMatchUnprepared(t *testing.T) {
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

func TestCloseReleasesStatements(t *testing.T) {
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
	s := openStore(t)
	readCounter(t, s)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				err := s.Read(context.Background(), func(tx *Tx) error {
					var n int
					return tx.q.QueryRowContext(tx.ctx, counterQuery, "next").Scan(&n)
				})
				if err != nil {
					return
				}
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := s.Read(context.Background(), func(*Tx) error { return nil }); err == nil {
		t.Fatal("a read after Close succeeded")
	}
}
