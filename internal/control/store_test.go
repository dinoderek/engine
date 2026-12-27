package control

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestVacuumRunsUntilTheCallersDeadline(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "copy.db")
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Hour)
		defer cancel()
		slow := func(ctx context.Context, _ string, args ...any) (sql.Result, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Hour):
				return nil, os.WriteFile(args[0].(string), []byte("complete"), 0o600)
			}
		}
		if err := vacuumInto(ctx, path, slow); err != nil {
			t.Fatal(err)
		}
	})
	if data, err := os.ReadFile(path); err != nil || string(data) != "complete" {
		t.Fatalf("backup %q, %v", data, err)
	}
}

func TestCancelledBackupLeavesNoFiles(t *testing.T) {
	t.Parallel()
	s := service(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "copy.db")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Store.Backup(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("backup: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("backup left %v, %v", files, err)
	}
}

func TestCancellationDuringVacuumRemovesThePartialFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	copy := func(ctx context.Context, _ string, args ...any) (sql.Result, error) {
		if err := os.WriteFile(args[0].(string), []byte("partial"), 0o600); err != nil {
			return nil, err
		}
		cancel()
		return nil, ctx.Err()
	}
	if err := vacuumInto(ctx, filepath.Join(dir, "copy.db"), copy); !errors.Is(err, context.Canceled) {
		t.Fatalf("vacuum: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("backup left %v, %v", files, err)
	}
}

// Cancel at the first archive checkpoint after a blob has been copied.
type cancelAfterBlob struct {
	context.Context
	cancel context.CancelFunc
	blob   string
}

func (c cancelAfterBlob) Err() error {
	if _, err := os.Stat(c.blob); err == nil {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCancellationDuringArchiveRemovesBothCopies(t *testing.T) {
	t.Parallel()
	s := service(t)
	if err := os.MkdirAll(s.Store.ArchiveDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.gz", "b.gz"} {
		if err := os.WriteFile(filepath.Join(s.Store.ArchiveDir(), name), []byte("blob"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "copy.db")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	midCopy := cancelAfterBlob{ctx, cancel, filepath.Join(BackupArchive(path), "a.gz")}
	if err := s.Store.Backup(midCopy, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("backup: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("backup left %v, %v", files, err)
	}
}

func TestStoreRestartBackupAndExclusiveOwnership(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	call(t, s, op, Request{Op: "say", ID: plan.ID, Body: "persisted"})
	path := s.Store.path
	if _, err := Open(path); err == nil {
		t.Fatal("second server opened database")
	}
	backup := filepath.Join(t.TempDir(), "copy.db")
	if err := s.Store.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Backup(t.Context(), backup); err == nil {
		t.Fatal("backup overwrote existing file")
	}
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.snapshot(); err == nil {
		t.Fatal("closed store accepted command")
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	st, err := reopened.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if st.Items[repo.ID].Slug != "owner/demo" || len(st.Updates) != 3 {
		t.Fatalf("restart lost state: %+v", st)
	}
	copyStore, err := Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copyStore.Close() }()
	copied, err := copyStore.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if fingerprint(st) != fingerprint(copied) {
		t.Fatal("backup differs")
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("backup is not private")
	}
}

func TestSQLiteFailureRollsBackStateAndHistory(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, plan := repoPlan(t, s)
	before, _ := s.Store.snapshot()
	if _, err := s.Store.writer.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON receipts BEGIN SELECT RAISE(ABORT, 'disk full'); END;"); err != nil {
		t.Fatal(err)
	}
	_, err := s.Execute(op, Request{Op: "say", ID: plan.ID, Body: "not committed", Key: "retry"})
	if err == nil {
		t.Fatal("invalid transaction succeeded")
	}
	if _, err := s.Store.writer.Exec("DROP TRIGGER fail_insert"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Store.snapshot()
	if fingerprint(before) != fingerprint(after) {
		t.Fatal("partial transaction committed")
	}
	call(t, s, op, Request{Op: "say", ID: plan.ID, Body: "not committed", Key: "retry"})
	st, _ := s.Store.snapshot()
	if len(st.Updates) != len(before.Updates)+1 {
		t.Fatal("failed request could not retry")
	}
}

func TestSQLiteValuesCannotBecomeSQLOrDotCommands(t *testing.T) {
	t.Parallel()
	s := service(t)
	text := "quote ' ; DROP TABLE records;\n.shell echo forbidden\n\x00 unicode 🍝"
	item := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: text, Slug: "x/y", Remote: "ssh://example.test/y"}}).Item
	got := call(t, s, op, Request{Op: "get", ID: item.ID}).Item
	if got.Title != text {
		t.Fatalf("text changed: %q", got.Title)
	}
	if len(call(t, s, op, Request{Op: "list"}).Items) != 1 {
		t.Fatal("table destroyed")
	}
}

func TestStoreRefusesUnknownSchemaAndCorruption(t *testing.T) {
	t.Parallel()
	s := service(t)
	path := s.Store.path
	if _, err := s.Store.sql("PRAGMA user_version=999;"); err != nil {
		t.Fatal(err)
	}
	_ = s.Store.Close()
	if _, err := Open(path); err == nil {
		t.Fatal("future schema accepted")
	}
	if _, err := Open(""); err == nil {
		t.Fatal("empty database path accepted")
	}
	invalid := filepath.Join(t.TempDir(), "db")
	if err := os.WriteFile(invalid, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(invalid); err == nil {
		t.Fatal("corrupt database accepted")
	}
}

// A current database made before an index was added gets it on open, and one
// that has it is left as it is. Each index added since is named here.
func TestOpenAddsAnIndexAMadeDatabaseLacks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	added := []string{"attempts_limited", "updates_asked_item", "updates_asked_task", "items_waiting", "attempts_unreleased", "items_dropping", "items_deleted"}
	indexes := func(s *Store) (n int) {
		if err := s.writer.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('attempts_limited','updates_asked_item','updates_asked_task','items_waiting','attempts_unreleased','items_dropping','items_deleted')").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if indexes(s) != len(added) {
		t.Fatal("a new database lacks an index")
	}
	for _, name := range added {
		if _, err = s.writer.Exec("DROP INDEX " + name); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		if indexes(s) != len(added) {
			t.Error("a reopened database lacks an index")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
