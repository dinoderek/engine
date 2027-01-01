package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Store allows one server process per database. The OS releases its process
// lock on a crash. Reads run in WAL read transactions on a small read-only
// pool, beside the one writer connection (Store.Read, Store.Write).
type Store struct {
	knowledge  knowledgeDB
	mergeCalls sync.Map // task ID to mergeCall for the lifetime of a host call
	// mu guards lock and the handles against a concurrent Close.
	mu      sync.RWMutex
	path    string
	lock    *os.File
	writer  *sql.DB
	readers *sql.DB
	// writes and reads cache the prepared statements of writer and readers.
	writes, reads *stmtCache
	commit        func(*sql.Tx) error
	// trace, when set, sees every query (Trace).
	trace func(query string, args []any)
	// writeTimeout bounds each Store.Write.
	writeTimeout time.Duration
	observations *observationCache
}

// Open creates a private database and refuses a database already owned by a
// server. It migrates an older schema (migrate) and refuses a newer one; a
// current database opens without reading any record once its indexes exist.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("a database path is required")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("database already owned: %w", err)
	}
	s := &Store{path: path, lock: f, commit: (*sql.Tx).Commit, writeTimeout: writeTimeout}
	s.observations = &observationCache{dir: s.ObservationDir()}
	if err = s.openDatabases(); err == nil {
		err = s.initialize()
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) initialize() error {
	var version int
	if err := s.writer.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("control database schema %d is newer than this server's %d", version, schemaVersion)
	}
	if version == schemaVersion {
		// A database made before an index or table was added to the version
		// gets it.
		_, err := s.writer.Exec(currentAdditions)
		return err
	}
	var records int
	if err := s.writer.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='records'").Scan(&records); err != nil {
		return err
	}
	if records > 0 {
		return s.migrate(version)
	}
	if version != 0 {
		return fmt.Errorf("control database schema %d has no records table", version)
	}
	return s.transaction(func(tx *sql.Tx) error {
		_, err := tx.Exec(schema + telegramSchema + fmt.Sprintf("PRAGMA user_version=%d;", schemaVersion))
		return err
	})
}

// Close releases this process's ownership. It must follow HTTP and coordinator shutdown.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	err := errors.Join(s.knowledge.close(), s.closeDatabases(), s.lock.Close())
	s.lock = nil
	return err
}

// Backup takes a transactionally consistent SQLite copy, then copies the
// run archive's blobs to path's archive directory (BackupArchive); it never
// overwrites a file. The caller bounds both copies.
func (s *Store) Backup(ctx context.Context, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return errors.New("store is closed")
	}
	archive := BackupArchive(path)
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup archive %s already exists", archive)
	}
	if err := vacuumInto(ctx, path, s.writer.ExecContext); err != nil {
		return err
	}
	if err := copyArchive(ctx, s.ArchiveDir(), archive); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// BackupArchive is where a backup at path keeps the archive's blobs.
func BackupArchive(path string) string { return path + "." + ArchiveDirName }

// vacuumInto writes an owner-only copy of the database to path, published
// whole or not at all, and refuses to replace any existing file.
func vacuumInto(ctx context.Context, path string, exec func(context.Context, string, ...any) (sql.Result, error)) error {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".engine-backup-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	tmp := filepath.Join(dir, "control.db")
	if _, err = exec(ctx, "VACUUM INTO ?", tmp); err != nil {
		return err
	}
	if err = os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Linking publishes atomically and refuses to replace any existing target.
	return os.Link(tmp, path)
}

func (s *Store) privateFile() error {
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err = f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return nil
}
