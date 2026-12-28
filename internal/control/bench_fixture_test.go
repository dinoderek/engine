package control

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Both serial gates start from the same closed database. Retain just one
// read-only image for the process, never a Store or a test's temporary path.
var fullFixture = fixtureCopies(func(t *testing.T) string {
	return buildFixture(t, fullSize())
})

func fixtureCopies(build func(*testing.T) string) func(*testing.T) string {
	var once sync.Once
	var image []byte
	var err error
	return func(t *testing.T) string {
		t.Helper()
		once.Do(func() {
			// Fatal in build also completes the Once.
			err = errors.New("fixture construction did not finish")
			image, err = fixtureImage(build(t))
		})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "control.db")
		if err := os.WriteFile(path, image, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
}

// A successful last Close checkpoints the WAL. Refuse to copy just the
// main file if the WAL remains or we cannot tell whether it does.
func fixtureImage(path string) ([]byte, error) {
	if _, err := os.Lstat(path + "-wal"); err == nil {
		return nil, fmt.Errorf("fixture %s still has a WAL", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.ReadFile(path)
}

func TestFixtureImageRequiresACheckpointedDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	if _, err := fixtureImage(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing database: %v", err)
	}
	store := openAt(t, path)
	if data, err := fixtureImage(path); err == nil || data != nil {
		t.Fatal("accepted a database with a live WAL")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := fixtureImage(path); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureCopiesSurviveIndependentWritesGrowthAndCleanup(t *testing.T) {
	t.Parallel()
	z := fixtureSize{items: 12, attempts: 20, updates: 100, receipts: 10}
	var builds int
	var source, first string
	copyFixture := fixtureCopies(func(t *testing.T) string {
		builds++
		source = buildFixture(t, z)
		return source
	})
	// Run synchronously so both temporary directories are gone before reuse.
	t.Run("grow", func(t *testing.T) {
		first = copyFixture(t)
		store := openAt(t, first)
		checkFixtureRows(t, store, z, 0)
		if err := store.Write(t.Context(), func(tx *Tx) error {
			a := tx.attempt("a600")
			a.Seen++
			tx.PutAttempt(a)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		addHistory(t, first, z.updates+1, 9*z.updates)
		grown := z
		grown.updates *= 10
		checkFixtureRows(t, openAt(t, first), grown, 1)
	})
	for _, path := range []string{source, first} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cleanup of %s: %v", path, err)
		}
	}
	checkFixtureRows(t, openAt(t, copyFixture(t)), z, 0)
	if builds != 1 {
		t.Fatalf("built %d databases for two copies", builds)
	}
}

func checkFixtureRows(t *testing.T, store *Store, want fixtureSize, seen int) {
	t.Helper()
	if err := store.Read(t.Context(), func(tx *Tx) error {
		var got fixtureSize
		err := tx.q.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM items), (SELECT count(*) FROM attempts),
 (SELECT count(*) FROM updates), (SELECT count(*) FROM receipts)`).Scan(
			&got.items, &got.attempts, &got.updates, &got.receipts)
		if err != nil {
			return err
		}
		if got != want {
			t.Errorf("counts %+v, want %+v", got, want)
		}
		if a, ok := tx.Attempt("a600"); !ok || a.Item != "t3" || a.Seen != seen {
			t.Errorf("first attempt %+v, want t3 seen %d", a, seen)
		}
		if task, ok := tx.Item("t3"); !ok || task.Attempt != "a616" || task.State != "running" {
			t.Errorf("live task %+v", task)
		}
		if u, ok := tx.Update(want.updates); !ok || u.ID != want.updates || u.Kind != "say" {
			t.Errorf("last update %+v", u)
		}
		if r, ok := tx.Receipt(fmt.Sprintf("%064d", 90)); !ok || len(r.Response.Updates) != 1 || r.Response.Updates[0].ID != 91 {
			t.Errorf("last receipt %+v", r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
