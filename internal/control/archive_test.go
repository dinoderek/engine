package control

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// blobOf is a file as a host sends it.
func blobOf(t *testing.T, name, content string) ArchiveBlob {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return ArchiveBlob{Name: name, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]), Gzip: buf.Bytes()}
}

// endedAttempt dispatches a new task of the plan and ends its attempt for
// reason.
func endedAttempt(t *testing.T, s Service, repo, plan, reason string) Attempt {
	t.Helper()
	task := newTask(t, s, repo, plan)
	_, out := dispatch(t, s, task)
	editAttempt(t, s.Store, out.Attempt.ID, func(at *Attempt) { at.State, at.Reason = "ended", reason })
	return *out.Attempt
}

// blobs counts the archive's blob files.
func blobs(t *testing.T, s Service) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(s.Store.ArchiveDir(), func(_ string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func archiveDueOf(t *testing.T, s Service, attempt string) (ArchiveDue, bool) {
	t.Helper()
	var d ArchiveDue
	var ok bool
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { d, ok = tx.ArchiveDueOf(attempt); return nil }); err != nil {
		t.Fatal(err)
	}
	return d, ok
}

func TestATaskAttemptsRunIsDueForTheArchiveOnceItEnds(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	_, out := dispatch(t, s, task)
	if due, err := s.ArchivesDue(); err != nil || len(due) != 0 {
		t.Fatalf("a running attempt is due: %+v %v", due, err)
	}
	editAttempt(t, s.Store, out.Attempt.ID, func(at *Attempt) { at.State, at.Reason = "ended", EndVanished })
	done := endedAttempt(t, s, repo.ID, plan.ID, "")
	due, err := s.ArchivesDue()
	if err != nil || len(due) != 2 {
		t.Fatalf("due %+v, %v", due, err)
	}
	if due[0].Attempt != out.Attempt.ID || due[0].Summary || due[0].Run != out.Attempt.RunID || due[0].Host != "devbox" {
		t.Errorf("a dead session's target %+v, want no summary", due[0])
	}
	if due[1].Attempt != done.ID || !due[1].Summary || due[1].Task != done.Item {
		t.Errorf("a released session's target %+v, want its summary", due[1])
	}
	if _, ok, _ := s.ArchiveTargetOf("a999"); ok {
		t.Error("an unknown attempt has a target")
	}
}

func TestRecordArchiveStoresEachContentOnceAndAReuploadChangesNothing(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	one, two := endedAttempt(t, s, repo.ID, plan.ID, ""), endedAttempt(t, s, repo.ID, plan.ID, "")
	gate := TimelineEvent{Source: SourceRun, SourceID: one.ID + "/gate/unit", At: minute(1), End: minute(2), Kind: EventGate, Detail: "unit passed"}
	up := ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "run.json", "{}"), blobOf(t, "pane.log", "screen\n")}, Summary: []TimelineEvent{gate}}
	if err := s.RecordArchive(one.ID, up); err != nil {
		t.Fatal(err)
	}
	events := stored(t, s.Store, one.Item)
	if len(events) != 2 || !strings.Contains(events[0], `"kind":"archived"`) || !strings.Contains(events[1], `"kind":"gate"`) {
		t.Fatalf("events %v", events)
	}
	if _, ok := archiveDueOf(t, s, one.ID); ok {
		t.Error("still due once archived")
	}
	if _, ok, _ := s.ArchiveTargetOf(one.ID); ok {
		t.Error("an archived run is still a target")
	}
	// A re-upload changes nothing, and the same content in another run is
	// kept once.
	if err := s.RecordArchive(one.ID, up); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, s.Store, one.Item); len(got) != len(events) {
		t.Errorf("a re-upload added events: %v", got)
	}
	if err := s.RecordArchive(two.ID, ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "pane.log", "screen\n")}}); err != nil {
		t.Fatal(err)
	}
	if n := blobs(t, s); n != 2 {
		t.Errorf("%d blobs, want 2", n)
	}
	files := call(t, s, op, Request{Op: "archive-list", ID: one.Item}).Archive
	if len(files) != 2 || files[0].File != "pane.log" || files[0].Run != one.RunID || files[0].Attempt != one.ID || files[0].Size != 7 {
		t.Errorf("index %+v", files)
	}
	fleet := call(t, s, op, Request{Op: "host-status"}).Fleet
	if a := fleet.Archive; a == nil || a.Files != 3 || a.Blobs != 2 || a.Size != 2+7+7 || a.Stored <= 0 {
		t.Errorf("total %+v", fleet.Archive)
	}
}

func TestAFailedOrPartialUploadIsAnEventAndRetriedUntilAbandoned(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	at := endedAttempt(t, s, repo.ID, plan.ID, "")
	now := minute(10)
	s.Now = func() time.Time { return now }
	bad := blobOf(t, "pane.log", "screen\n")
	bad.Size++
	if err := s.RecordArchive(at.ID, ArchiveUpload{Files: []ArchiveBlob{bad}}); err != nil {
		t.Fatal(err)
	}
	d, ok := archiveDueOf(t, s, at.ID)
	if !ok || d.Failures != 1 || !d.Due.Equal(now.Add(archiveRetry)) || blobs(t, s) != 0 {
		t.Fatalf("after a bad blob: due %+v %v, %d blobs", d, ok, blobs(t, s))
	}
	if err := s.RecordArchive(at.ID, ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "run.json", "{}")}, Unread: []string{"transcript/s.jsonl: permission denied"}}); err != nil {
		t.Fatal(err)
	}
	events := stored(t, s.Store, at.Item)
	if d, _ = archiveDueOf(t, s, at.ID); d.Failures != 2 || len(events) != 2 || !strings.Contains(events[1], EventArchivePartial) {
		t.Fatalf("after a partial upload: due %+v, events %v", d, events)
	}
	for d.Failures < maxArchiveFailures-1 {
		if err := s.RecordArchive(at.ID, ArchiveUpload{Failure: "host devbox is unreachable"}); err != nil {
			t.Fatal(err)
		}
		d, _ = archiveDueOf(t, s, at.ID)
	}
	if !d.Due.Equal(now.Add(archiveRetryMax)) {
		t.Errorf("the wait grew to %s", d.Due.Sub(now))
	}
	if err := s.RecordArchive(at.ID, ArchiveUpload{Failure: "host devbox is unreachable"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := archiveDueOf(t, s, at.ID); ok {
		t.Error("still due once abandoned")
	}
	if got := stored(t, s.Store, at.Item); !strings.Contains(strings.Join(got, "\n"), `"kind":"`+EventArchiveAbandoned+`"`) {
		t.Errorf("no abandonment in %v", got)
	}
	if err := s.RecordArchive("a999", ArchiveUpload{}); err == nil {
		t.Error("an unknown attempt recorded")
	}
}

func TestArchiveGetReturnsTheOriginalBytesInChunksToTheOperatorOnly(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	at := endedAttempt(t, s, repo.ID, plan.ID, "")
	raw := make([]byte, ArchiveChunkSize*3/2)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(raw)
	content := string(raw)
	if err := s.RecordArchive(at.ID, ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "pane.log", content)}}); err != nil {
		t.Fatal(err)
	}
	var gz []byte
	for {
		chunk := call(t, s, op, Request{Op: "archive-get", ID: at.RunID, Body: "pane.log", After: len(gz)}).Blob
		gz = append(gz, chunk.Gzip...)
		if len(gz) >= chunk.Total {
			break
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(zr)
	if string(got) != content {
		t.Fatalf("got %d bytes back, want the original %d", len(got), len(content))
	}
	if len(gz) <= ArchiveChunkSize {
		t.Fatalf("the blob fit one chunk (%d bytes)", len(gz))
	}
	worker := Actor{Name: at.ID, Role: "worker", Attempt: at.ID}
	reject(t, s, worker, Request{Op: "archive-list", ID: at.Item}, 403)
	reject(t, s, op, Request{Op: "archive-get", ID: at.RunID, Body: "none"}, 404)
	reject(t, s, op, Request{Op: "archive-get", ID: at.RunID, Body: "pane.log", After: len(gz) + 1}, 400)
	reject(t, s, op, Request{Op: "archive-list", ID: "nothing-here"}, 404)
	if files := call(t, s, op, Request{Op: "archive-list", ID: at.RunID}).Archive; len(files) != 1 {
		t.Errorf("by run: %+v", files)
	}
}

func TestBackupIncludesTheArchive(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	at := endedAttempt(t, s, repo.ID, plan.ID, "")
	f := blobOf(t, "pane.log", "screen\n")
	if err := s.RecordArchive(at.ID, ArchiveUpload{Files: []ArchiveBlob{f}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Store.Backup(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(blobPath(BackupArchive(path), f.SHA256))
	if err != nil || !bytes.Equal(got, f.Gzip) {
		t.Fatalf("backup blob %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Backup(t.Context(), path); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a backup over an archive: %v", err)
	}
}

func TestPutBlobRefusesABadName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := putBlob(dir, "../x", 1, nil); err == nil {
		t.Error("a bad name was kept")
	}
	if _, _, err := readBlobRange(dir, "../x", 0, 1); err == nil {
		t.Error("a bad name was read")
	}
	if err := putBlob(dir, strings.Repeat("a", 64), 1, []byte("not gzip")); err == nil {
		t.Error("a blob that is not gzip was kept")
	}
	if err := putBlob(dir, strings.Repeat("a", 64), maxBlobSize+1, nil); err == nil {
		t.Error("a blob over the bound was checked")
	}
	// A blob that holds more than it claims stops being read at its claim.
	f := blobOf(t, "bomb", strings.Repeat("0", 1<<20))
	if err := putBlob(dir, f.SHA256, 10, f.Gzip); err == nil || !strings.Contains(err.Error(), "arrived as 11 bytes") {
		t.Errorf("a blob longer than its claim: %v", err)
	}
}

// archivePlan is a repo and an approved plan whose tasks dispatch.
func archivePlan(t *testing.T, s Service) (Item, Item) {
	t.Helper()
	repo, plan := repoPlan(t, s)
	return repo, approve(t, s, plan)
}

func TestARefusedAttemptIsNeverArchivedAndAMissingRunIsToldOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := archivePlan(t, s)
	refused := endedAttempt(t, s, repo.ID, plan.ID, EndRefused)
	gone := endedAttempt(t, s, repo.ID, plan.ID, EndVanished)
	editAttempt(t, s.Store, gone.ID, func(at *Attempt) { at.APIKeyName = "team" })
	due, err := s.ArchivesDue()
	if err != nil || len(due) != 1 || due[0].Attempt != gone.ID || !due[0].Keyed {
		t.Fatalf("due %+v, %v", due, err)
	}
	if _, ok := archiveDueOf(t, s, refused.ID); ok {
		t.Error("a refused attempt is still due")
	}
	if err := s.RecordArchive(gone.ID, ArchiveUpload{Missing: "no run on host devbox"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := archiveDueOf(t, s, gone.ID); ok {
		t.Error("a missing run is still due")
	}
	if got := stored(t, s.Store, gone.Item); len(got) != 1 || !strings.Contains(got[0], EventArchiveMissing) {
		t.Errorf("events %v", got)
	}
}
