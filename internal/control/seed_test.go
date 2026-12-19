package control

import (
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

// seed holds an empty current database, created by the first test that asks
// and kept in memory: every later test opens its own copy instead of
// creating the schema again.
var seed struct {
	sync.Mutex
	db []byte
}

// seededStore opens a new, empty store in the test's own directory and
// closes it when the test ends.
func seededStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control.db")
	if err := seedAt(path); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

// seedAt writes the seed to path, creating the seed there first if no test
// has yet.
func seedAt(path string) error {
	seed.Lock()
	defer seed.Unlock()
	if seed.db != nil {
		return os.WriteFile(path, seed.db, 0o600)
	}
	store, err := Open(path)
	if err != nil {
		return err
	}
	if err = store.Close(); err != nil {
		return err
	}
	seed.db, err = os.ReadFile(path)
	return err
}

// The first seeded store creates the seed; the second copies it. Each holds
// what a store created afresh holds, at the current schema.
func TestASeededStoreIsAFreshDatabase(t *testing.T) {
	t.Parallel()
	fresh, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	want, err := fresh.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	want.store = nil
	for range 2 {
		store := seededStore(t)
		var version int
		if err := store.writer.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
			t.Fatalf("a seeded store is at schema %d, want %d: %v", version, schemaVersion, err)
		}
		got, err := store.snapshot()
		if got.store = nil; err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("a seeded store holds %+v, a fresh one %+v: %v", got, want, err)
		}
	}
}
