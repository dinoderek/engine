package keys

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Modes a key's files must have: its directories private to the account,
// its login owner-only.
const (
	dirMode  fs.FileMode = 0o700
	fileMode fs.FileMode = 0o600
)

// fault is what is wrong with one path.
type fault struct {
	path, why string
}

func (f *fault) Error() string { return f.path + ": " + f.why }

// reason is err without the path a *fs.PathError repeats.
func reason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// missing reports whether err is a path that does not exist.
func missing(err error) bool {
	var f *fault
	return errors.As(err, &f) && f.why == "missing"
}

// FleetReason describes a failed local readiness check for remote readers.
// The local key command can give filesystem details. Fleet output carries
// no path or subprocess output.
func FleetReason(err error) string {
	if missing(err) || errors.Is(err, fs.ErrNotExist) {
		return "the local key login is missing"
	}
	var f *fault
	if errors.As(err, &f) {
		return "the local key login or its directories failed file, ownership or permission checks"
	}
	return "the local key login is unusable; run engine key status on the host for details"
}

// checkPath checks, without following a symlink, that path is a directory
// (dir) or a regular file with the mode want, owned by uid.
func checkPath(path string, dir bool, want fs.FileMode, uid int) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &fault{path, "missing"}
	case err != nil:
		return &fault{path, reason(err)}
	case info.Mode()&fs.ModeSymlink != 0:
		return &fault{path, "a symlink, not the file itself"}
	case dir && !info.IsDir():
		return &fault{path, "not a directory"}
	case !dir && !info.Mode().IsRegular():
		return &fault{path, "not a regular file"}
	case info.Mode().Perm() != want:
		return &fault{path, fmt.Sprintf("mode %04o, want %04o", info.Mode().Perm(), want)}
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != uid {
		return &fault{path, fmt.Sprintf("owned by uid %d, not this account (uid %d)", st.Uid, uid)}
	}
	return nil
}

// place is one key home on this host: where its login lives.
type place struct {
	home, file string
}

func (p place) parent() string { return filepath.Dir(p.home) }
func (p place) login() string  { return filepath.Join(p.home, p.file) }

// check checks the key home's parent, the home and its login, in that order,
// and returns the first fault.
func (p place) check(uid int) error {
	if err := checkPath(p.parent(), true, dirMode, uid); err != nil {
		return err
	}
	if err := checkPath(p.home, true, dirMode, uid); err != nil {
		return err
	}
	return checkPath(p.login(), false, fileMode, uid)
}

// prepare makes the key home's parent and the home when missing, each 0700,
// and refuses a path that is there with a fault. A login already there must
// pass too: provisioning never writes through a path it would report.
func (p place) prepare(uid int) error {
	if err := os.MkdirAll(p.parent(), dirMode); err != nil {
		return err
	}
	if err := checkPath(p.parent(), true, dirMode, uid); err != nil {
		return err
	}
	if err := os.Mkdir(p.home, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := checkPath(p.home, true, dirMode, uid); err != nil {
		return err
	}
	if err := checkPath(p.login(), false, fileMode, uid); err != nil && !missing(err) {
		return err
	}
	return nil
}

// stagePrefix starts the name of the key called name's stage directories,
// beside the key homes.
func stagePrefix(name string) string { return "." + name + ".stage-" }

// clearStages removes stage directories a crashed rotation left. A second
// provision of the same key at the same moment removes the first's live
// stage too: the first then fails, and the home keeps whichever login it had.
func (p place) clearStages() error {
	stale, err := filepath.Glob(filepath.Join(p.parent(), stagePrefix(filepath.Base(p.home))+"*"))
	if err != nil {
		return err
	}
	for _, s := range stale {
		if err := os.RemoveAll(s); err != nil {
			return err
		}
	}
	return nil
}

// swapIn moves the staged login over the home's in one rename, which a
// crash leaves either before or after, after making the staged file durable.
func (p place) swapIn(staged string) error {
	if err := syncPath(staged); err != nil {
		return err
	}
	if err := os.Rename(staged, p.login()); err != nil {
		return err
	}
	return syncPath(p.home)
}

// syncPath flushes path, a file or a directory, to disk.
func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}
