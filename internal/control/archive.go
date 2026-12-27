package control

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// ArchiveFile is one file of a run's archive: its index row. Its content is
// the blob named by Hash, the SHA-256 of the file as it was; Size is its
// size then and Stored the blob's, compressed.
type ArchiveFile struct {
	Run     string    `json:"run"`
	File    string    `json:"file"`
	Task    string    `json:"task"`
	Attempt string    `json:"attempt"`
	Hash    string    `json:"hash"`
	Size    int64     `json:"size"`
	Stored  int64     `json:"stored"`
	At      time.Time `json:"at"`
}

// ArchiveDue is an attempt whose run is still to archive: due from Due once
// the attempt has ended, after Failures failed or partial uploads.
type ArchiveDue struct {
	Attempt  string    `json:"attempt"`
	Task     string    `json:"task"`
	Due      time.Time `json:"due"`
	Failures int       `json:"failures,omitempty"`
}

// ArchiveTotal is the whole archive's size: its index rows and their sizes
// as they were, and its distinct blobs and their sizes on disk.
type ArchiveTotal struct {
	Files  int   `json:"files"`
	Size   int64 `json:"size"`
	Blobs  int   `json:"blobs"`
	Stored int64 `json:"stored"`
}

// archiveSchema creates the archive's tables when absent. Neither is ever
// swept: archives never expire, and a due row goes once its run is archived
// or abandoned.
const archiveSchema = `CREATE TABLE IF NOT EXISTS archive (
 run TEXT NOT NULL, file TEXT NOT NULL, task TEXT NOT NULL, hash TEXT NOT NULL, data TEXT NOT NULL,
 PRIMARY KEY(run, file)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS archive_task ON archive(task);
CREATE INDEX IF NOT EXISTS archive_hash ON archive(hash);
CREATE TABLE IF NOT EXISTS archive_due (attempt TEXT PRIMARY KEY, due TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS archive_due_at ON archive_due(due);
`

// maxBlobSize is the largest file a blob may hold: the archive op's own
// bound on one file.
const maxBlobSize = 64 << 20

// ArchiveDirName is the archive's directory, beside the database.
const ArchiveDirName = "archive"

// ArchiveDir is where the store keeps the archive's blobs.
func (s *Store) ArchiveDir() string { return filepath.Join(filepath.Dir(s.path), ArchiveDirName) }

// PutArchiveFile stores f's index row, replacing the run's earlier row for
// the file, and reports whether it changed anything: a row of the same
// content changes nothing.
func (t *Tx) PutArchiveFile(f ArchiveFile) bool {
	t.mustWrite()
	if old, ok := fetch[ArchiveFile](t, "SELECT data FROM archive WHERE run=? AND file=?", f.Run, f.File); ok && old.Hash == f.Hash {
		return false
	}
	f.At = f.At.UTC()
	t.exec("INSERT OR REPLACE INTO archive(run,file,task,hash,data) VALUES(?,?,?,?,?)", f.Run, f.File, f.Task, f.Hash, t.encode(f))
	return t.err == nil
}

// ArchiveOfTask are the index rows of the task's runs, by run then file.
func (t *Tx) ArchiveOfTask(task string) []ArchiveFile {
	return fetchAll[ArchiveFile](t, "SELECT data FROM archive WHERE task=? ORDER BY run, file", task)
}

// ArchiveOfRun are the run's index rows, by file.
func (t *Tx) ArchiveOfRun(run string) []ArchiveFile {
	return fetchAll[ArchiveFile](t, "SELECT data FROM archive WHERE run=? ORDER BY file", run)
}

// ArchiveFileOf is the run's index row for file, if it has one.
func (t *Tx) ArchiveFileOf(run, file string) (ArchiveFile, bool) {
	return fetch[ArchiveFile](t, "SELECT data FROM archive WHERE run=? AND file=?", run, file)
}

// HasBlob reports whether any index row names the blob hash.
func (t *Tx) HasBlob(hash string) bool {
	var n int
	if t.err == nil {
		t.fail(t.q.QueryRowContext(t.ctx, "SELECT count(*) FROM (SELECT 1 FROM archive WHERE hash=? LIMIT 1)", hash).Scan(&n))
	}
	return n > 0
}

// ArchiveTotal is the archive's size.
func (t *Tx) ArchiveTotal() ArchiveTotal {
	var a ArchiveTotal
	if t.err != nil {
		return a
	}
	t.fail(t.q.QueryRowContext(t.ctx, "SELECT count(*), coalesce(sum(json_extract(data,'$.size')),0) FROM archive").Scan(&a.Files, &a.Size))
	if t.err == nil {
		t.fail(t.q.QueryRowContext(t.ctx, "SELECT count(*), coalesce(sum(s),0) FROM "+
			"(SELECT max(json_extract(data,'$.stored')) AS s FROM archive GROUP BY hash)").Scan(&a.Blobs, &a.Stored))
	}
	return a
}

// ArchiveDueBy are the ended attempts whose archive is due by now, soonest
// first.
func (t *Tx) ArchiveDueBy(now time.Time) []ArchiveDue {
	return fetchAll[ArchiveDue](t, "SELECT d.data FROM archive_due d JOIN attempts a ON a.id=d.attempt"+
		" WHERE d.due<=? AND a.state='ended' ORDER BY d.due", now.UTC().Format(timeLayout))
}

// ArchiveDueOf is the attempt's pending archive, if it has one.
func (t *Tx) ArchiveDueOf(attempt string) (ArchiveDue, bool) {
	return fetch[ArchiveDue](t, "SELECT data FROM archive_due WHERE attempt=?", attempt)
}

// PutArchiveDue stores the attempt's pending archive.
func (t *Tx) PutArchiveDue(d ArchiveDue) {
	t.mustWrite()
	d.Due = d.Due.UTC()
	t.exec("INSERT OR REPLACE INTO archive_due(attempt,due,data) VALUES(?,?,?)", d.Attempt, d.Due.Format(timeLayout), t.encode(d))
}

// DeleteArchiveDue removes the attempt's pending archive.
func (t *Tx) DeleteArchiveDue(attempt string) {
	t.mustWrite()
	t.exec("DELETE FROM archive_due WHERE attempt=?", attempt)
}

// hashPattern is a blob's name: a SHA-256 in lower-case hex.
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// blobPath is where the blob hash is kept under dir.
func blobPath(dir, hash string) string { return filepath.Join(dir, hash[:2], hash+".gz") }

// putBlob keeps gz, a file compressed with gzip, under dir as the blob of
// hash, once it has checked that the file it holds has that hash and size.
// A blob already kept is left as it is.
func putBlob(dir, hash string, size int64, gz []byte) error {
	if !hashPattern.MatchString(hash) {
		return fmt.Errorf("blob name %q is not a SHA-256", hash)
	}
	if size < 0 || size > maxBlobSize {
		return fmt.Errorf("blob %s claims %d bytes, more than %d", hash, size, maxBlobSize)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return fmt.Errorf("blob %s: %w", hash, err)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(zr, size+1))
	if err != nil {
		return fmt.Errorf("blob %s: %w", hash, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != hash || n != size {
		return fmt.Errorf("blob %s arrived as %d bytes with hash %s, not %d bytes", hash, n, got, size)
	}
	path := blobPath(dir, hash)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".blob-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err = tmp.Write(gz); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// errOffset is a read from outside a blob.
var errOffset = errors.New("offset outside the blob")

// readBlobRange is at most n bytes of the compressed blob of hash under
// dir, from offset, and the blob's size.
func readBlobRange(dir, hash string, offset, n int) ([]byte, int, error) {
	if !hashPattern.MatchString(hash) {
		return nil, 0, fmt.Errorf("blob name %q is not a SHA-256", hash)
	}
	f, err := os.Open(blobPath(dir, hash))
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	total := int(info.Size())
	if offset < 0 || offset > total {
		return nil, total, errOffset
	}
	buf := make([]byte, min(n, total-offset))
	if _, err := f.ReadAt(buf, int64(offset)); err != nil && !errors.Is(err, io.EOF) {
		return nil, total, err
	}
	return buf, total, nil
}

// copyArchive copies the archive's blobs under dir to to, linking each
// where it can: a blob never changes once kept. An archive with no blobs
// copies nothing.
func copyArchive(ctx context.Context, dir, to string) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return ctx.Err()
	}
	// Own the destination before removing it on failure.
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if e.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !e.Type().IsRegular() || filepath.Ext(path) != ".gz" {
			return nil
		}
		if os.Link(path, target) == nil {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return errors.Join(err, os.RemoveAll(to))
	}
	return nil
}
