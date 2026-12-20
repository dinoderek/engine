package gatewrite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// UnsentDir is the folder, in the host's engine data directory, of the
	// records the server did not take, each named <run id>.jsonl.
	UnsentDir = "gate-unsent"
	// UnsentAge is how long an unsent record is kept before it is deleted
	// unsent, and MaxUnsent how many are kept at most, the oldest deleted
	// first.
	UnsentAge = 30 * 24 * time.Hour
	MaxUnsent = 200
	// recordExt names a kept record, and worktreeExt the file beside it
	// that names the worktree the record was built in.
	recordExt   = ".jsonl"
	worktreeExt = ".worktree"
)

// runIDPattern is a run ID that is safe as a file name.
var runIDPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`)

// DataDir is the host's engine data directory, the one that holds runs/:
// $XDG_DATA_HOME/engine, else <home>/.local/share/engine. A nil getenv
// reads no variable.
func DataDir(getenv func(string) string, home string) (string, error) {
	if getenv != nil {
		if d := getenv("XDG_DATA_HOME"); d != "" {
			return filepath.Join(d, "engine"), nil
		}
	}
	if home == "" {
		return "", errors.New("neither XDG_DATA_HOME nor a home directory is set")
	}
	return filepath.Join(home, ".local", "share", "engine"), nil
}

// Unsent is the unsent records of a host, kept in Dir until the server
// takes them.
type Unsent struct{ Dir string }

// UnsentIn is the unsent records kept in the engine data directory data.
func UnsentIn(data string) Unsent { return Unsent{Dir: filepath.Join(data, UnsentDir)} }

// Path is where the record of run is kept.
func (u Unsent) Path(run string) string { return filepath.Join(u.Dir, run+recordExt) }

// Keep keeps the encoded record of run, built in worktree, to send again:
// first the file naming the worktree, then the record, each written whole,
// so a kept record always has its worktree.
func (u Unsent) Keep(run, worktree string, data []byte) error {
	if !runIDPattern.MatchString(run) {
		return fmt.Errorf("run ID %q cannot name a file", run)
	}
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return err
	}
	if err := writeWhole(filepath.Join(u.Dir, run+worktreeExt), []byte(resolve(worktree)+"\n")); err != nil {
		return err
	}
	return writeWhole(u.Path(run), data)
}

// writeWhole writes data to path through a temporary file and one rename,
// so no reader sees half of it.
func writeWhole(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Runs are the run IDs of the kept records, oldest first: a run ID starts
// with its run's UTC start. With no folder there are none.
func (u Unsent) Runs() ([]string, error) {
	entries, err := os.ReadDir(u.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []string
	for _, e := range entries {
		if run, ok := strings.CutSuffix(e.Name(), recordExt); ok && e.Type().IsRegular() && runIDPattern.MatchString(run) {
			runs = append(runs, run)
		}
	}
	slices.Sort(runs)
	return runs, nil
}

// Read is the kept record of run.
func (u Unsent) Read(run string) ([]byte, error) { return os.ReadFile(u.Path(run)) }

// Delete deletes the kept record of run and its worktree file; one already
// gone is no error.
func (u Unsent) Delete(run string) error {
	var errs []error
	for _, ext := range []string{recordExt, worktreeExt} {
		if err := os.Remove(filepath.Join(u.Dir, run+ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Prune deletes each kept record, and each worktree file, last changed
// more than UnsentAge before now, then the oldest records past MaxUnsent,
// and returns how many records it deleted.
func (u Unsent) Prune(now time.Time) (int, error) {
	entries, err := os.ReadDir(u.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) <= UnsentAge {
			continue
		}
		if err := os.Remove(filepath.Join(u.Dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		} else if strings.HasSuffix(e.Name(), recordExt) {
			n++
		}
	}
	runs, err := u.Runs()
	errs = append(errs, err)
	for _, run := range runs[:max(0, len(runs)-MaxUnsent)] {
		if err := u.Delete(run); err != nil {
			errs = append(errs, err)
		} else {
			n++
		}
	}
	return n, errors.Join(errs...)
}

// Of are the run IDs, oldest first, of the kept records built in worktree
// whose runs started at or after from and, unless until is zero, before
// until; none of another worktree's.
func (u Unsent) Of(worktree string, from, until time.Time) ([]string, error) {
	runs, err := u.Runs()
	if err != nil {
		return nil, err
	}
	want := resolve(worktree)
	var out []string
	for _, run := range runs {
		started, ok := RunStarted(run)
		if !ok || started.Before(from.Truncate(time.Second)) || !until.IsZero() && !started.Before(until) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(u.Dir, run+worktreeExt))
		if err == nil && strings.TrimSpace(string(data)) == want {
			out = append(out, run)
		}
	}
	return out, nil
}

// runStartLayout is the UTC start a run ID begins with.
const runStartLayout = "20060102T150405Z"

// RunID is the ID of the run that started at started in worktree on host:
// its UTC start, then a hash of host, worktree and exact start, so the same
// run recorded twice has one ID.
func RunID(started time.Time, host, worktree string) string {
	sum := sha256.Sum256([]byte(host + "\x00" + worktree + "\x00" + started.UTC().Format(time.RFC3339Nano)))
	return started.UTC().Format(runStartLayout) + "-" + hex.EncodeToString(sum[:4])
}

// RunStarted is the UTC start, to the second, a run ID begins with.
func RunStarted(run string) (time.Time, bool) {
	if len(run) < len(runStartLayout) {
		return time.Time{}, false
	}
	t, err := time.Parse(runStartLayout, run[:len(runStartLayout)])
	return t, err == nil
}

// resolve is path made absolute, with its symbolic links resolved where
// they can be.
func resolve(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}
