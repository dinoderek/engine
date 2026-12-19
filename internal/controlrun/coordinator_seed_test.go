package controlrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

var coordinatorSeed struct {
	once sync.Once
	data []byte
	err  error
}

func fixtureTime() time.Time { return time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC) }

func setup(t *testing.T) (*Coordinator, *host, control.Item, control.Item, control.Item) {
	t.Helper()
	return setupAt(t, filepath.Join(t.TempDir(), "db"))
}

// setupAt opens a private copy of the common repo, plan and task. Only the
// closed database's bytes are shared, so the first test's cleanup can remove
// the seed file without affecting later tests or repeated runs.
func setupAt(t *testing.T, path string) (*Coordinator, *host, control.Item, control.Item, control.Item) {
	t.Helper()
	coordinatorSeed.once.Do(func() {
		coordinatorSeed.data, coordinatorSeed.err = buildCoordinatorSeed(filepath.Join(t.TempDir(), "seed"))
	})
	if coordinatorSeed.err != nil || len(coordinatorSeed.data) == 0 {
		t.Fatalf("initialize coordinator seed: %v", coordinatorSeed.err)
	}
	if err := os.WriteFile(path, coordinatorSeed.data, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var repo, plan, task control.Item
	inTx(t, store, func(tx *control.Tx) {
		repo, _ = tx.Item("r1")
		plan, _ = tx.Item("p2")
		task, _ = tx.Item("t3")
	})
	if repo.ID == "" || plan.ID == "" || task.ID == "" {
		t.Fatal("coordinator seed is missing its repo, plan or task")
	}
	c, h := coordinatorOn(t, store)
	return c, h, repo, plan, task
}

func buildCoordinatorSeed(path string) ([]byte, error) {
	store, err := control.Open(path)
	if err != nil {
		return nil, err
	}
	svc := control.Service{Store: store, Now: fixtureTime}
	if err := errors.Join(seedCoordinatorRecords(svc), store.Close()); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func seedCoordinatorRecords(svc control.Service) error {
	// Keep the normal service history and ID sequence in the fixture.
	for _, req := range []control.Request{
		{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "ssh://example.test/demo"}},
		{Op: "create", Item: control.Item{Kind: "plan", Title: "Feature", Repo: "r1", Body: "Requirements"}},
		{Op: "create", Item: control.Item{Kind: "task", Title: "Task", Repo: "r1", Plan: "p2", Body: "## Outcome\nWorks\n## Tests\nProve it"}},
		{Op: "approve", ID: "p2", Version: 1},
		{Op: "run", ID: "p2", Version: 2},
	} {
		req.Key = control.Secret()
		if _, err := svc.Execute(control.Actor{Name: "operator", Role: "operator"}, req); err != nil {
			return fmt.Errorf("seed %s: %w", req.Op, err)
		}
	}
	return nil
}

// restartStore closes and reopens a test store. A Git child from another
// parallel test can briefly hold the close-on-exec lock descriptor between
// fork and exec, so wait for ownership to become available after closing.
func restartStore(t *testing.T, store *control.Store, path string) *control.Store {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	retry := time.NewTicker(10 * time.Millisecond)
	defer retry.Stop()
	for {
		reopened, err := control.Open(path)
		if err == nil {
			t.Cleanup(func() { _ = reopened.Close() })
			return reopened
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatal(err)
		}
		select {
		case <-retry.C:
		case <-deadline.C:
			t.Fatalf("reopen test store after close: %v", err)
		}
	}
}

func TestCoordinatorSeedCopiesAreIndependent(t *testing.T) {
	t.Parallel()
	first, _, _, _, task := setup(t)
	second, _, _, _, _ := setup(t)
	mutate(t, first.Service.Store, func(tx *control.Tx) error {
		task.Title = "Changed in one copy"
		tx.PutItem(task)
		return nil
	})
	third, _, _, _, _ := setup(t)
	for _, c := range []*Coordinator{first, second, third} {
		want := "Task"
		if c == first {
			want = task.Title
		}
		inTx(t, c.Service.Store, func(tx *control.Tx) {
			got, _ := tx.Item(task.ID)
			if got.Title != want {
				t.Errorf("task title = %q, want %q", got.Title, want)
			}
		})
	}
}
