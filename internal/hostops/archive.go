package hostops

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// MaxArchiveFile is the largest file the archive op sends; a larger one is
// skipped, and its reply says so.
const MaxArchiveFile = 64 << 20

// maxResultFiles bounds the files a worktree's gate results add.
const maxResultFiles = 200

// GateResults is the folder of a worktree's gate results, archived under
// the same name.
const GateResults = ".test-ai-results"

// runFiles are the run directory's files the archive takes; nothing else
// there is sent, so the run's credentials never leave the host.
var runFiles = []string{session.RecordFile, session.PaneLog, session.StateFile, session.QuotaFile,
	session.PermissionLog, session.PromptLog, session.TypedLog}

// ArchiveRequest names a run to archive, and whether to read its summary.
type ArchiveRequest struct {
	RunID   string
	Summary bool
}

// Archived is the archive op's reply: a run's files as they are, each
// compressed, and its summary when asked for.
type Archived struct {
	RunID string         `json:"run_id"`
	Files []ArchivedFile `json:"files"`
	// Skipped are the files left out on purpose, each with why: a keyed
	// run's pane log and transcripts, and files over MaxArchiveFile.
	Skipped []string `json:"skipped,omitempty"`
	// Unread are the files that could not be read, each with why: a later
	// call may read them.
	Unread  []string    `json:"unread,omitempty"`
	Summary *RunSummary `json:"summary,omitempty"`
}

// ArchivedFile is one file: its name in the archive, its size and SHA-256
// as it is, and its content compressed with gzip.
type ArchivedFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Gzip   []byte `json:"gzip"`
}

// Archive reads the run's files for the run archive: the run directory's
// own (runFiles), the harness transcript its state names and the reviewer
// subagent transcripts that one names, and the worktree's gate results. A
// keyed run's pane log and transcripts are never read. With Summary it also
// reads the run summary. It changes nothing.
func Archive(d Deps, r ArchiveRequest) (Archived, error) {
	dir, err := session.RunDir(d.Home, r.RunID)
	if err != nil {
		return Archived{}, refuse("%v", err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return Archived{}, refuse("no run %s on this host (%s)", r.RunID, dir)
	}
	rec, _ := session.ReadRecord(dir)
	keyed := rec.APIKeyName != ""
	a := Archived{RunID: r.RunID, Files: []ArchivedFile{}}
	for _, name := range runFiles {
		if keyed && name == session.PaneLog {
			a.Skipped = append(a.Skipped, name+": a keyed run's pane log is not archived")
			continue
		}
		a.add(name, filepath.Join(dir, name), true)
	}
	state, _ := session.ReadHarnessState(dir)
	subagents, subErr := readSubagents(d, rec.Harness, state.Transcript)
	reviewers := reviewersOf(subagents)
	switch {
	case state.Transcript == "":
	case keyed:
		a.Skipped = append(a.Skipped, "transcript: a keyed run's transcripts are not archived")
	default:
		a.add("transcript/"+filepath.Base(state.Transcript), state.Transcript, false)
		for _, s := range reviewers {
			if s.Transcript != "" {
				a.add("transcript/subagents/"+filepath.Base(s.Transcript), s.Transcript, false)
			}
		}
	}
	lanes, gateErr := a.addResults(rec.Worktree)
	if r.Summary {
		a.Summary = summaryOf(lanes, gateErr, reviewers, subErr)
	}
	return a, nil
}

// add reads the file at path into the archive as name. A file that is not
// there is no file to archive when optional, and unread otherwise.
func (a *Archived) add(name, path string, optional bool) {
	f, err := readArchiveFile(name, path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && optional:
	case errors.Is(err, errTooLarge):
		a.Skipped = append(a.Skipped, fmt.Sprintf("%s: %v", name, err))
	case err != nil:
		a.Unread = append(a.Unread, fmt.Sprintf("%s: %v", name, err))
	default:
		a.Files = append(a.Files, f)
	}
}

// errTooLarge is a file over MaxArchiveFile.
var errTooLarge = fmt.Errorf("larger than %d bytes", MaxArchiveFile)

// readArchiveFile reads one file, compressed, with its size and hash.
func readArchiveFile(name, path string) (ArchivedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return ArchivedFile{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxArchiveFile+1))
	if err != nil {
		return ArchivedFile{}, err
	}
	if len(data) > MaxArchiveFile {
		return ArchivedFile{}, errTooLarge
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		return ArchivedFile{}, err
	}
	if err := zw.Close(); err != nil {
		return ArchivedFile{}, err
	}
	sum := sha256.Sum256(data)
	return ArchivedFile{Name: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Gzip: buf.Bytes()}, nil
}

// addResults archives the worktree's gate results, and returns the lanes
// their summary gives, or why it gives none.
func (a *Archived) addResults(worktree string) (GateRun, error) {
	if worktree == "" {
		return GateRun{}, errors.New("the run records no worktree")
	}
	root := filepath.Join(worktree, GateResults)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return GateRun{}, fmt.Errorf("no %s in the worktree", GateResults)
	}
	n := 0
	walkErr := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if n++; n > maxResultFiles {
			a.Skipped = append(a.Skipped, fmt.Sprintf("%s/%s: more than %d result files", GateResults, rel, maxResultFiles))
			return nil
		}
		a.add(GateResults+"/"+filepath.ToSlash(rel), path, false)
		return nil
	})
	if walkErr != nil {
		a.Unread = append(a.Unread, fmt.Sprintf("%s: %v", GateResults, walkErr))
	}
	data, err := os.ReadFile(filepath.Join(root, "summary.md"))
	if err != nil {
		return GateRun{}, err
	}
	return ParseGateSummary(string(data))
}

// readSubagents reads the subagents the transcript started, through the
// run's harness adapter, when it reads them.
func readSubagents(d Deps, name, transcript string) ([]harness.Subagent, error) {
	if transcript == "" {
		return nil, errors.New("the run's harness state names no transcript")
	}
	adapters, err := d.adapters()
	if err != nil {
		return nil, err
	}
	a, err := harness.Lookup(adapters, name)
	if err != nil {
		return nil, err
	}
	r, ok := a.(harness.SubagentReader)
	if !ok {
		return nil, fmt.Errorf("harness %s reads no subagents", a.Name())
	}
	return r.Subagents(transcript)
}

// reviewersOf are the subagents whose name says they review.
func reviewersOf(subagents []harness.Subagent) []harness.Subagent {
	var out []harness.Subagent
	for _, s := range subagents {
		if strings.Contains(strings.ToLower(s.Name), "review") {
			out = append(out, s)
		}
	}
	return out
}
