package control

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"
)

const (
	OpFilePut       = "initiative-file-put"
	OpFileGet       = "initiative-file-get"
	OpFileList      = "initiative-file-list"
	OpFileRemove    = "initiative-file-rm"
	OpFileRestore   = "initiative-file-restore"
	OpMeasureAdd    = "initiative-measure-add"
	OpMeasureList   = "initiative-measure-list"
	OpMeasureTarget = "initiative-measure-target"

	InitiativeFileLimit  = 32 << 20
	InitiativeBytesLimit = 2 << 30
	filePartLifetime     = 24 * time.Hour
)

// InitiativeFile is one immutable version. A name is hidden or visible as a whole.
type InitiativeFile struct {
	Name    string    `json:"name"`
	Version int       `json:"version"`
	Size    int64     `json:"size"`
	Hash    string    `json:"hash"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
}

// InitiativeFileRequest names a file. A put carries one part of the original
// bytes, with the size and hash of the whole file and a client-chosen upload ID.
type InitiativeFileRequest struct {
	Name   string `json:"name"`
	Upload string `json:"upload,omitempty"`
	Hash   string `json:"hash,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

func recordFields(r Request) error {
	if r.RecordAfter != nil && r.Op != OpFileList && r.Op != OpMeasureList && r.Op != OpInitiative {
		return problem(400, "unexpected initiative cursor")
	}
	switch r.Op {
	case OpFilePut, OpFileGet, OpFileRemove, OpFileRestore:
		if r.File == nil || !validFileName(r.File.Name) {
			return problem(400, "a file name must be a relative path without .. or control characters")
		}
	case OpMeasureAdd, OpMeasureTarget:
		if r.Measure == nil {
			return problem(400, "a measurement is required")
		}
	}
	if r.File != nil && r.Op != OpFilePut && r.Op != OpFileGet && r.Op != OpFileRemove && r.Op != OpFileRestore {
		return problem(400, "unexpected file")
	}
	if r.Measure != nil && r.Op != OpMeasureAdd && r.Op != OpMeasureTarget {
		return problem(400, "unexpected measurement")
	}
	return nil
}

func validFileName(name string) bool {
	if name == "" || len(name) > 1024 || path.IsAbs(name) || path.Clean(name) != name || name == "." ||
		strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == ".." || strings.TrimSpace(part) == "" {
			return false
		}
	}
	return true
}

func (s Service) initiativeFile(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role != "worker" || r.Op == OpFileRestore {
		if err := operator(a); err != nil {
			return Response{}, err
		}
	}
	if r.Op == OpFileList {
		files, next := tx.initiativeFiles(r.ID, r.recordCursor())
		return Response{Files: files, RecordNext: next}, nil
	}
	name := r.File.Name
	latest, hidden := tx.initiativeFile(r.ID, name, 0)
	if r.Op == OpFilePut {
		if hidden {
			return Response{}, problem(409, "%q is hidden, restore it before putting another version", name)
		}
		return s.putInitiativeFile(tx, a, r, latest.Version+1)
	}
	if latest.Version == 0 || hidden != (r.Op == OpFileRestore) {
		return Response{}, problem(404, "no such file %q", name)
	}
	if r.Op == OpFileGet {
		if r.Version != 0 {
			latest, _ = tx.initiativeFile(r.ID, name, r.Version)
			if latest.Version == 0 {
				return Response{}, problem(404, "no version %d of %q", r.Version, name)
			}
		}
		out, err := s.blobChunk(ArchiveFile{Run: r.ID, File: name, Hash: latest.Hash, Size: latest.Size, At: latest.At}, r.After)
		out.Files = []InitiativeFile{latest}
		return out, err
	}
	tx.hideInitiativeFile(r.ID, name, !hidden)
	return Response{Files: []InitiativeFile{latest}}, nil
}

func (s Service) putInitiativeFile(tx *Tx, a Actor, r Request, version int) (Response, error) {
	f := r.File
	if f.Size > InitiativeFileLimit {
		return Response{}, problem(413, "file is %d bytes, over the 32 MiB file limit", f.Size)
	}
	if f.Size < 0 || !hashPattern.MatchString(f.Hash) || f.Upload == "" || len(f.Upload) > 200 ||
		r.After < 0 || int64(r.After) > f.Size || r.After%ArchiveChunkSize != 0 ||
		int64(len(f.Data)) != min(ArchiveChunkSize, f.Size-int64(r.After)) {
		return Response{}, problem(400, "invalid file upload or part")
	}
	// Bind every part to its author, initiative and intended content.
	upload := fingerprint([]any{a.Name, a.Attempt, r.ID, f.Name, f.Upload, f.Hash, f.Size})
	if tx.partBytes(upload) != int64(r.After) {
		return Response{}, problem(409, "file parts must arrive in order, restart the upload")
	}
	used := tx.initiativeBytes(r.ID) + tx.stagedBytes(r.ID) - int64(r.After)
	if used+f.Size > InitiativeBytesLimit {
		return Response{}, problem(413, "initiative would hold %d bytes, over the 2 GiB initiative limit", used+f.Size)
	}
	if int64(r.After+len(f.Data)) < f.Size {
		tx.addFilePart(r.ID, upload, r.After, f.Data, s.now())
		return Response{}, nil
	}
	data := append(tx.fileParts(upload), f.Data...)
	if int64(len(data)) != f.Size || digest(data) != f.Hash {
		return Response{}, problem(400, "file size or hash does not match the upload")
	}
	if err := s.storeInitiativeBlob(f, data); err != nil {
		return Response{}, err
	}
	tx.clearFileParts(upload)
	file := InitiativeFile{Name: f.Name, Version: version, Size: f.Size, Hash: f.Hash, By: a.Name, At: s.now()}
	tx.addInitiativeFile(r.ID, file)
	return Response{Files: []InitiativeFile{file}}, nil
}

func (s Service) storeInitiativeBlob(f *InitiativeFileRequest, data []byte) error {
	var gz bytes.Buffer
	writer := gzip.NewWriter(&gz)
	if _, err := writer.Write(data); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	if err := putBlob(s.Store.ArchiveDir(), f.Hash, f.Size, gz.Bytes()); err != nil {
		return fmt.Errorf("keep initiative file: %w", err)
	}
	return nil
}
