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
	"regexp"
	"strings"
	"syscall"

	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// MaxArchiveFile is the largest file the archive op sends; a larger one is
// skipped, and its reply says so.
const MaxArchiveFile = 64 << 20

// maxResultFiles bounds the entries a worktree's gate results walk,
// maxReviewerTranscripts the reviewer transcripts, and MaxArchiveReply the
// compressed bytes of one reply: the rest are skipped, so no run can make
// the reply outgrow the coordinator's memory.
const (
	maxResultFiles         = 200
	maxReviewerTranscripts = 20
	MaxArchiveReply        = 128 << 20
)

// GateResults is the folder of a worktree's gate results, archived under
// the same name.
const GateResults = gate.ResultsDir

// runFiles are the run directory's files the archive takes; nothing else
// there is sent, so the run's credentials never leave the host.
var runFiles = []string{session.RecordFile, session.PaneLog, session.StateFile, session.QuotaFile,
	session.PermissionLog, session.PromptLog, session.TypedLog}

// ArchiveRequest names a run to archive, whether to read its summary, and
// whether the server knows it as keyed.
type ArchiveRequest struct {
	RunID   string
	Summary bool
	Keyed   bool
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
	// sent are the compressed bytes so far; secrets the run directory's
	// credentials, which no file may be.
	sent    int
	secrets []os.FileInfo
}

// ArchivedFile is one file: its name in the archive, its size and SHA-256
// as it is, and its content compressed with gzip.
type ArchivedFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Gzip   []byte `json:"gzip"`
}

// NoRun is the start of the archive op's refusal of a run this host has
// no directory of: nothing later will find one.
const NoRun = "no run "

// IsNoRun reports whether err is the archive op's refusal of a run this
// host has no directory of.
func IsNoRun(err error) bool {
	var r *RefusedError
	return errors.As(err, &r) && strings.HasPrefix(r.Reason, NoRun)
}

// Archive reads the run's files for the run archive: the run directory's
// own (runFiles), the harness transcript its state names and the reviewer
// subagent transcripts that one names, the worktree's gate results, and
// the gate records built in that worktree that the server did not take. A
// keyed run's pane log and transcripts are never read, nor any run's whose
// run.json cannot be read. Only regular files with one link are read,
// never through a symbolic link, and never the run's credentials; a
// transcript must be a .jsonl file outside every run directory. With
// Summary it also reads the run summary. It changes nothing.
func Archive(d Deps, r ArchiveRequest) (Archived, error) {
	dir, err := session.RunDir(d.Home, r.RunID)
	if err != nil {
		return Archived{}, refuse("%v", err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return Archived{}, refuse(NoRun+"%s on this host (%s)", r.RunID, dir)
	}
	a := Archived{RunID: r.RunID, Files: []ArchivedFile{}}
	for _, name := range []string{ServerTokenFile, session.PaneKeyFile} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil {
			a.secrets = append(a.secrets, info)
		}
	}
	rec, recErr := session.ReadRecord(dir)
	keyed := ""
	switch {
	case r.Keyed || rec.APIKeyName != "":
		keyed = "a keyed run's"
	case recErr != nil:
		keyed = "with run.json unreadable, the run's"
	}
	for _, name := range runFiles {
		if keyed != "" && name == session.PaneLog {
			a.Skipped = append(a.Skipped, name+": "+keyed+" pane log is not archived")
			continue
		}
		a.add(name, filepath.Join(dir, name), true)
	}
	state, _ := session.ReadHarnessState(dir)
	subagents, subErr := readSubagents(d, rec.Harness, state.Transcript)
	reviewers := reviewersOf(subagents)
	switch {
	case state.Transcript == "":
	case keyed != "":
		a.Skipped = append(a.Skipped, "transcript: "+keyed+" transcripts are not archived")
	default:
		a.addTranscripts(filepath.Join(d.Home, session.RunsDir), state.Transcript, reviewers)
	}
	lanes, gateErr := a.addResults(rec.Worktree)
	a.addUnsent(d, rec)
	if r.Summary {
		a.Summary = summaryOf(lanes, gateErr, reviewers, subErr)
	}
	return a, nil
}

// addTranscripts adds the session's transcript and its reviewers', each a
// .jsonl file outside the runs directory.
func (a *Archived) addTranscripts(runs, transcript string, reviewers []harness.Subagent) {
	a.addTranscript("transcript/"+filepath.Base(transcript), transcript, runs)
	n := 0
	for _, s := range reviewers {
		if s.Transcript == "" {
			continue
		}
		if n++; n > maxReviewerTranscripts {
			a.Skipped = append(a.Skipped, fmt.Sprintf("transcript/subagents: more than %d reviewer transcripts", maxReviewerTranscripts))
			return
		}
		a.addTranscript("transcript/subagents/"+filepath.Base(s.Transcript), s.Transcript, runs)
	}
}

// addTranscript adds the transcript at path as name, unless it is not a
// .jsonl file or lies in a run directory.
func (a *Archived) addTranscript(name, path, runs string) {
	resolved, err := filepath.EvalSymlinks(path)
	switch {
	case err != nil:
		a.Unread = append(a.Unread, fmt.Sprintf("%s: %v", name, err))
	case !filepath.IsAbs(path) || filepath.Ext(path) != ".jsonl":
		a.Skipped = append(a.Skipped, name+": a transcript is an absolute path to a .jsonl file")
	case within(resolved, runs) || within(resolved, evalOr(runs)):
		a.Skipped = append(a.Skipped, name+": a transcript is never in a run directory")
	default:
		a.add(name, path, false)
	}
}

// within reports whether path is dir or below it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// evalOr is path with its symbolic links resolved, or path when they
// cannot be.
func evalOr(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}

// add reads the file at path into the archive as name. A file that is not
// there is no file to archive when optional, and unread otherwise; one
// over a limit, or that would take the reply over MaxArchiveReply, is
// skipped.
func (a *Archived) add(name, path string, optional bool) {
	f, err := readArchiveFile(path, a.secrets)
	a.take(name, optional, f, err)
}

// take adds f, read as name, or says why it was not read.
func (a *Archived) take(name string, optional bool, f ArchivedFile, err error) {
	if err == nil && a.sent+len(f.Gzip) > MaxArchiveReply {
		err = fmt.Errorf("%w: the reply would pass %d compressed bytes", errSkipped, MaxArchiveReply)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist) && optional:
	case errors.Is(err, errSkipped):
		a.Skipped = append(a.Skipped, fmt.Sprintf("%s: %v", name, err))
	case err != nil:
		a.Unread = append(a.Unread, fmt.Sprintf("%s: %v", name, err))
	default:
		f.Name = name
		a.sent += len(f.Gzip)
		a.Files = append(a.Files, f)
	}
}

// errSkipped is a file the archive leaves out for good.
var errSkipped = errors.New("not archived")

// readArchiveFile reads one file, compressed, with its size and hash: a
// regular file with one link, not reached through a symbolic link, and not
// one of secrets.
func readArchiveFile(path string, secrets []os.FileInfo) (ArchivedFile, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return ArchivedFile{}, fmt.Errorf("%w: a symbolic link", errSkipped)
	}
	if err != nil {
		return ArchivedFile{}, err
	}
	return readOpened(f, secrets)
}

// readRootFile is readArchiveFile for rel inside root, which it never
// leaves, whatever the files below it are swapped for meanwhile.
func readRootFile(root *os.Root, rel string, secrets []os.FileInfo) (ArchivedFile, error) {
	if info, err := root.Lstat(rel); err != nil {
		return ArchivedFile{}, err
	} else if info.Mode()&fs.ModeSymlink != 0 {
		return ArchivedFile{}, fmt.Errorf("%w: a symbolic link", errSkipped)
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return ArchivedFile{}, fmt.Errorf("%w: a symbolic link", errSkipped)
	}
	if err != nil {
		return ArchivedFile{}, err
	}
	return readOpened(f, secrets)
}

// readOpened reads f, which it closes, as readArchiveFile does.
func readOpened(f *os.File, secrets []os.FileInfo) (ArchivedFile, error) {
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return ArchivedFile{}, err
	}
	if err := plainFile(info, secrets); err != nil {
		return ArchivedFile{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxArchiveFile+1))
	if err != nil {
		return ArchivedFile{}, err
	}
	if len(data) > MaxArchiveFile {
		return ArchivedFile{}, fmt.Errorf("%w: larger than %d bytes", errSkipped, MaxArchiveFile)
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
	return ArchivedFile{Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Gzip: buf.Bytes()}, nil
}

// plainFile refuses a file that is not regular, has another link, or is one
// of secrets.
func plainFile(info os.FileInfo, secrets []os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", errSkipped)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && uint64(st.Nlink) != 1 {
		return fmt.Errorf("%w: a file with more than one link", errSkipped)
	}
	for _, s := range secrets {
		if os.SameFile(info, s) {
			return fmt.Errorf("%w: a credential of the run", errSkipped)
		}
	}
	return nil
}

// addResults archives the worktree's gate results, and returns the lanes
// their summary gives, or why it gives none.
func (a *Archived) addResults(worktree string) (gate.Summary, error) {
	if worktree == "" {
		return gate.Summary{}, errors.New("the run records no worktree")
	}
	dir := filepath.Join(worktree, GateResults)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return gate.Summary{}, fmt.Errorf("no %s in the worktree", GateResults)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return gate.Summary{}, err
	}
	defer func() { _ = root.Close() }()
	n := 0
	walkErr := fs.WalkDir(root.FS(), ".", func(rel string, e fs.DirEntry, err error) error {
		if err != nil || rel == "." {
			return err
		}
		// Every entry counts, so no tree of directories or links walks on.
		if n++; n > maxResultFiles {
			a.Skipped = append(a.Skipped, fmt.Sprintf("%s: more than %d result entries", GateResults, maxResultFiles))
			return fs.SkipAll
		}
		if !e.Type().IsRegular() {
			return nil
		}
		f, err := readRootFile(root, rel, a.secrets)
		a.take(GateResults+"/"+rel, false, f, err)
		return nil
	})
	if walkErr != nil {
		a.Unread = append(a.Unread, fmt.Sprintf("%s: %v", GateResults, walkErr))
	}
	summary, err := readRootFile(root, "summary.md", a.secrets)
	if err != nil {
		return gate.Summary{}, err
	}
	data, err := gunzip(summary.Gzip)
	if err != nil {
		return gate.Summary{}, err
	}
	return gate.ParseSummary(string(data))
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

// gunzip is gz's content.
func gunzip(gz []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

// reviewWord is "review" starting a word, as in "Review the diff" or
// "reviewer", never "preview".
var reviewWord = regexp.MustCompile(`(?i)\breview`)

// reviewersOf are the subagents that review: those whose name says so, or
// whose prompt starts them in the build skill's review mode.
func reviewersOf(subagents []harness.Subagent) []harness.Subagent {
	var out []harness.Subagent
	for _, s := range subagents {
		prompt := strings.ToLower(s.Prompt)
		if reviewWord.MatchString(s.Name) || strings.Contains(prompt, "`review` mode") || strings.Contains(prompt, "review mode") {
			out = append(out, s)
		}
	}
	return out
}
