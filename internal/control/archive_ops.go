package control

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// The sources of the run archive's and the run summary's timeline events,
// and their kinds. A run summary's gate lanes are EventGate spans.
const (
	SourceArchive = "archive"
	SourceRun     = "run"

	EventArchived         = "archived"
	EventArchivePartial   = "archive-partial"
	EventArchiveFailed    = "archive-failed"
	EventArchiveAbandoned = "archive-abandoned"
	EventArchiveMissing   = "archive-missing"
	EventReviewer         = "reviewer"
	EventRunSummary       = "run-summary"
)

// maxArchiveFailures is how many failed or partial uploads of a run end its
// retries; archiveRetry is the wait after the first, doubling after each to
// at most archiveRetryMax.
const (
	maxArchiveFailures = 10
	archiveRetry       = time.Minute
	archiveRetryMax    = time.Hour
)

// ArchiveChunkSize is the most of a blob one archive-get returns: a reply
// stays within the client's response limit.
const ArchiveChunkSize = 1 << 20

// ArchiveTarget is an attempt whose run to archive: its task, run and
// host, whether the run posts its summary, which a session that died never
// does, and whether it ran on a named API key.
type ArchiveTarget struct {
	Attempt, Task, Run, Host string
	Summary, Keyed           bool
}

// ArchiveUpload is a run's archive as its host sent it, or Failure, why it
// could not be read, or Missing, why its host has no run to send. Summary
// are the run summary's events, and Gates the gate run it names, if any.
type ArchiveUpload struct {
	Files            []ArchiveBlob
	Skipped, Unread  []string
	Failure, Missing string
	Summary          []TimelineEvent
	Gates            *gate.Summary
}

// ArchiveBlob is one file as its host sent it: its name, its size and
// SHA-256 as it is, and its content compressed with gzip.
type ArchiveBlob struct {
	Name   string
	Size   int64
	SHA256 string
	Gzip   []byte
}

// ArchiveChunk is an archive-get's reply: part of a file's compressed
// blob, from Offset, of Total bytes in all.
type ArchiveChunk struct {
	ArchiveFile
	Offset int    `json:"offset"`
	Total  int    `json:"total"`
	Gzip   []byte `json:"gzip"`
}

// died are the reasons an attempt ends at its session's death.
var died = []string{EndVanished, EndEarlyDeath, EndFailed}

// archiveDue makes the run of a task's new attempt due for the archive once
// the attempt ends.
func archiveDue(tx *Tx, item Item, at Attempt) {
	if item.Kind == "task" {
		tx.PutArchiveDue(ArchiveDue{Attempt: at.ID, Task: item.ID, Due: at.Started})
	}
}

// ArchiveTargetOf is the attempt's run to archive, unless it is not a
// task's, is archived already, or waits to be retried after a failure.
func (s Service) ArchiveTargetOf(attempt string) (ArchiveTarget, bool, error) {
	var t ArchiveTarget
	var ok bool
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		t, ok = archiveTarget(tx, attempt)
		if d, due := tx.ArchiveDueOf(attempt); due && d.Failures > 0 && d.Due.After(s.now()) {
			ok = false
		}
		return tx.Err()
	})
	return t, ok, err
}

// archiveTarget is ArchiveTargetOf on tx. A refused attempt has no run:
// its window never opened.
func archiveTarget(tx *Tx, attempt string) (ArchiveTarget, bool) {
	at, ok := tx.Attempt(attempt)
	item, _ := tx.Item(at.Item)
	if !ok || item.Kind != "task" || at.RunID == "" || at.Reason == EndRefused || tx.TimelineHas(at.Item, SourceArchive, at.ID) {
		return ArchiveTarget{}, false
	}
	return ArchiveTarget{Attempt: at.ID, Task: at.Item, Run: at.RunID, Host: at.Host, Summary: !slices.Contains(died, at.Reason),
		Keyed: at.APIKeyName != ""}, true
}

// ArchivesDue are the runs whose archive is due by now, soonest first. A
// due attempt with no run to archive, such as a refused one, stops being
// due.
func (s Service) ArchivesDue() ([]ArchiveTarget, error) {
	var out []ArchiveTarget
	var drop []string
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		for _, d := range tx.ArchiveDueBy(s.now()) {
			if t, ok := archiveTarget(tx, d.Attempt); ok {
				out = append(out, t)
			} else {
				drop = append(drop, d.Attempt)
			}
		}
		return tx.Err()
	})
	if err != nil || len(drop) == 0 {
		return out, err
	}
	return out, s.write(func(tx *Tx) error {
		for _, id := range drop {
			tx.DeleteArchiveDue(id)
		}
		return nil
	})
}

// RecordArchive records the upload of the attempt's run: each file's blob,
// kept once, and its index row, the run summary's events, and the upload's
// own event, and the gate runs it brings (ingestUpload), stored first so
// that each gate span names its run's drift (withGateRun). A failed upload,
// or a partial one, is an event too, and the run is due again later, until
// maxArchiveFailures abandon it; a complete one ends its retries. Blobs are
// kept before the index names them.
func (s Service) RecordArchive(attempt string, up ArchiveUpload) error {
	dir := s.Store.ArchiveDir()
	for _, f := range up.Files {
		if up.Failure != "" {
			break
		}
		if err := putBlob(dir, f.SHA256, f.Size, f.Gzip); err != nil {
			up.Failure = fmt.Sprintf("%s: %v", f.Name, err)
		}
	}
	return s.write(func(tx *Tx) error {
		at, ok := tx.Attempt(attempt)
		if !ok {
			return fmt.Errorf("control: unknown attempt %s", attempt)
		}
		now := s.now()
		if up.Missing != "" {
			tx.AppendTimeline(TimelineEvent{Task: at.Item, Source: SourceArchive, SourceID: at.ID + "/missing", At: now,
				Kind: EventArchiveMissing, Detail: up.Missing, Attempt: at.ID})
			tx.DeleteArchiveDue(at.ID)
			return nil
		}
		if up.Failure != "" {
			archiveFailed(tx, at, EventArchiveFailed, up.Failure, now)
			return nil
		}
		added, bytes := 0, int64(0)
		for _, f := range up.Files {
			if tx.PutArchiveFile(ArchiveFile{Run: at.RunID, File: f.Name, Task: at.Item, Attempt: at.ID, Hash: f.SHA256,
				Size: f.Size, Stored: int64(len(f.Gzip)), At: now}) {
				added, bytes = added+1, bytes+f.Size
			}
		}
		s.ingestUpload(tx, at, up.Files, up.Gates)
		judge := newGateJudge(tx)
		for _, e := range up.Summary {
			e.Task = at.Item
			if checkEvent(e) == nil {
				tx.AppendTimeline(withGateRun(tx, judge, at, e))
			}
		}
		detail := fmt.Sprintf("%d files of run %s, %d stored now (%s)", len(up.Files), at.RunID, added, MemorySize(bytes))
		if len(up.Skipped) > 0 {
			detail += "; skipped " + strings.Join(up.Skipped, "; ")
		}
		if len(up.Unread) > 0 {
			archiveFailed(tx, at, EventArchivePartial, detail+"; not read "+strings.Join(up.Unread, "; "), now)
			return nil
		}
		tx.AppendTimeline(TimelineEvent{Task: at.Item, Source: SourceArchive, SourceID: at.ID, At: now, Kind: EventArchived,
			Detail: detail, Attempt: at.ID})
		tx.DeleteArchiveDue(at.ID)
		return nil
	})
}

// archiveFailed records at's failed or partial upload, and when it is
// retried or that it is abandoned.
func archiveFailed(tx *Tx, at Attempt, kind, detail string, now time.Time) {
	due, ok := tx.ArchiveDueOf(at.ID)
	if !ok {
		due = ArchiveDue{Attempt: at.ID, Task: at.Item}
	}
	due.Failures++
	e := TimelineEvent{Task: at.Item, Source: SourceArchive, SourceID: fmt.Sprintf("%s/failed/%d", at.ID, due.Failures), At: now,
		Kind: kind, Detail: detail, Attempt: at.ID}
	if due.Failures >= maxArchiveFailures {
		tx.AppendTimeline(e)
		tx.AppendTimeline(TimelineEvent{Task: at.Item, Source: SourceArchive, SourceID: at.ID + "/abandoned", At: now,
			Kind: EventArchiveAbandoned, Detail: fmt.Sprintf("run %s not archived whole after %d tries", at.RunID, due.Failures), Attempt: at.ID})
		tx.DeleteArchiveDue(at.ID)
		return
	}
	wait := min(archiveRetry<<(due.Failures-1), archiveRetryMax)
	due.Due = now.Add(wait)
	e.Detail += fmt.Sprintf("; retried after %s", wait)
	tx.AppendTimeline(e)
	tx.PutArchiveDue(due)
}

// readArchive is the operator's archive-list or archive-get read. The
// archive is read only by the operator: no worker, and no dashboard.
func (s Service) readArchive(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if r.Op == "archive-get" {
		return s.archiveGet(tx, r)
	}
	if item, ok := tx.Item(r.ID); ok && item.Kind == "task" {
		return Response{Archive: append([]ArchiveFile{}, tx.ArchiveOfTask(r.ID)...)}, nil
	}
	files := tx.ArchiveOfRun(r.ID)
	if len(files) == 0 {
		return Response{}, problem(404, "no archive of task or run %s", r.ID)
	}
	return Response{Archive: files}, nil
}

// archiveGet is a chunk of one archived file's compressed blob, from
// r.After.
func (s Service) archiveGet(tx *Tx, r Request) (Response, error) {
	f, ok := tx.ArchiveFileOf(r.ID, r.Body)
	if !ok {
		return Response{}, problem(404, "run %s has no archived file %s", r.ID, r.Body)
	}
	return s.blobChunk(f, r.After)
}

func (s Service) blobChunk(f ArchiveFile, offset int) (Response, error) {
	chunk, total, err := readBlobRange(s.Store.ArchiveDir(), f.Hash, offset, ArchiveChunkSize)
	if errors.Is(err, errOffset) {
		return Response{}, problem(400, "offset %d is outside the blob's %d bytes", offset, total)
	}
	if err != nil {
		return Response{}, fmt.Errorf("control: read the blob of %s/%s: %w", f.Run, f.File, err)
	}
	return Response{Blob: &ArchiveChunk{ArchiveFile: f, Offset: offset, Total: total, Gzip: chunk}}, nil
}

// withGateRun is e, a gate span of the attempt's run summary, with the
// stored gate run the attempt brought that started when it did: its
// reference, load and drift (gate.Judgement.Text) are added to its
// detail. Any other event, or a span with no such run, is e as it is.
func withGateRun(tx *Tx, judge *gateJudge, at Attempt, e TimelineEvent) TimelineEvent {
	if e.Source != SourceRun || e.Kind != EventGate {
		return e
	}
	if run, ok := tx.GateRunOfAttempt(at.ID, e.At); ok {
		run = judge.judged(run)
		e.Detail += "; gate run " + run.Run.Run + ": " + run.Judgement.Text(run.Load, 0)
	}
	return e
}
