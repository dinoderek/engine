package control

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// ObservationDirName is the observation cache's directory, beside the
// database. Neither the archive nor a backup holds it.
const ObservationDirName = "observations"

const (
	// observationRetention is how long a payload is kept after its gate run
	// was stored. The run's own time counts, so a replay never extends it.
	observationRetention = 14 * 24 * time.Hour
	// observationBlock rounds a file up to what a disk allocates, and
	// observationOverhead is charged to each file for its metadata.
	observationBlock    = 4 << 10
	observationOverhead = 4 << 10
	// observationScan bounds the directory entries one pass looks at.
	observationScan = 4 * 2048
)

// observationLimits bound the cache: charged bytes over all repositories and
// in one, files, and the free space its volume keeps.
type observationLimits struct {
	bytes, repo int64
	files       int
	free        uint64
}

var defaultObservationLimits = observationLimits{bytes: 1 << 30, repo: 512 << 20, files: 2048, free: 5 << 30}

// observationCache keeps one immutable file per observed gate run: its
// payload as sent. A file's name carries all the cache knows of it, so what
// it holds is read back from the directory, never remembered: a restart
// changes nothing. mu serializes admissions and sweeps, so whatever is
// staged when one starts was left by a crash.
type observationCache struct {
	dir string
	mu  sync.Mutex
}

// cachedRun is one kept payload, or one to keep: the repository and time of
// its run, and the bytes it is charged.
type cachedRun struct {
	name, repo string
	stored     time.Time
	bytes      int64
}

var (
	cachedName = regexp.MustCompile(`^([0-9]{19})-([a-z0-9]{1,32})-[0-9a-f]{32}\.gz$`)
	stagedName = regexp.MustCompile(`^\.staged-[0-9a-f]{32}$`)
)

// Why the cache refuses a payload.
var (
	errObservationConflict = problem(409, "the run already has other observations")
	errObservationSpace    = problem(507, "the server's disk is low on space")
	errObservationUnknown  = problem(503, "the server cannot tell its free disk space")
	errObservationSize     = problem(507, "the observations are over the server's quota")
	errObservationStorage  = problem(503, "the server cannot store observations")
	errObservationUnsafe   = errors.New("not a private directory or file of the server's own")
)

// cachedRunOf names the file of repo's run stored at stored.
func cachedRunOf(repo, run string, stored time.Time, size int) (cachedRun, bool) {
	sum := sha256.Sum256([]byte(repo + "\x00" + run))
	name := fmt.Sprintf("%019d-%s-%s.gz", stored.UnixNano(), repo, hex.EncodeToString(sum[:16]))
	return cachedRun{name: name, repo: repo, stored: stored, bytes: observationCharge(int64(size), 0)}, cachedName.MatchString(name)
}

// observationCharge is what a file of size bytes on blocks 512-byte blocks
// counts for.
func observationCharge(size, blocks int64) int64 {
	return max((size+observationBlock-1)/observationBlock*observationBlock, blocks*512) + observationOverhead
}

// open opens the cache's directory, which must be a directory itself, not a
// link to one. An admission also creates it, and refuses one that others
// may enter.
func (c *observationCache) open(admit bool) (*os.Root, error) {
	info, err := os.Lstat(c.dir)
	if admit && errors.Is(err, fs.ErrNotExist) {
		if err = os.Mkdir(c.dir, 0o700); err == nil {
			info, err = os.Lstat(c.dir)
		}
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || admit && info.Mode().Perm()&0o077 != 0 {
		return nil, errObservationUnsafe
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, errObservationUnsafe
	}
	return root, nil
}

// holding is what one look at the directory found: the kept runs, oldest
// first, and the staged files that could not be deleted, with their bytes.
type holding struct {
	runs       []cachedRun
	stuck      int64
	stuckFiles int
	whole      bool // every entry was looked at
}

// scan deletes what a crash left staged and lists the kept runs. A link, a
// directory or any other name is not the cache's: it is neither counted nor
// touched.
func scan(root *os.Root) (holding, error) {
	runs, staged, whole, err := list(root)
	h := holding{runs: runs, whole: whole}
	for _, f := range staged {
		if root.Remove(f.name) != nil {
			h.stuck += f.bytes
			h.stuckFiles++
		}
	}
	return h, err
}

// list is what the directory holds, changing nothing: the kept runs, oldest
// first, the staged files, and whether every entry was looked at.
func list(root *os.Root) (runs, staged []cachedRun, whole bool, err error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = dir.Close() }()
	names, err := dir.Readdirnames(observationScan + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, false, err
	}
	for _, name := range names {
		kept := cachedName.FindStringSubmatch(name)
		if kept == nil && !stagedName.MatchString(name) {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		bytes := observationCharge(info.Size(), info.Sys().(*syscall.Stat_t).Blocks)
		if kept == nil {
			staged = append(staged, cachedRun{name: name, bytes: bytes})
			continue
		}
		at, _ := strconv.ParseInt(kept[1], 10, 64) // 19 digits; one too large is far in the future
		runs = append(runs, cachedRun{name: name, repo: kept[2], stored: time.Unix(0, at), bytes: bytes})
	}
	slices.SortFunc(runs, func(a, b cachedRun) int { return cmp.Compare(a.name, b.name) })
	return runs, staged, len(names) <= observationScan, nil
}

// expire deletes the runs past their retention at now, and any dated so far
// ahead that only a wrong clock explains it.
func (h *holding) expire(root *os.Root, now time.Time) error {
	var old []cachedRun
	for _, r := range h.runs {
		if age := now.Sub(r.stored); age >= observationRetention || age < -observationWindow {
			old = append(old, r)
		}
	}
	return h.evict(root, old)
}

// excess are the runs to evict so that the rest and one more fit lim: first
// the oldest of each repository over its own share, then the oldest of all.
func (h *holding) excess(more *cachedRun, lim observationLimits) []cachedRun {
	repos, total, files := map[string]int64{}, h.stuck, len(h.runs)+h.stuckFiles
	for _, r := range h.runs {
		repos[r.repo] += r.bytes
		total += r.bytes
	}
	if more != nil {
		repos[more.repo] += more.bytes
		total += more.bytes
		files++
	}
	var out, rest []cachedRun
	for _, r := range h.runs {
		if repos[r.repo] <= lim.repo {
			rest = append(rest, r)
			continue
		}
		out = append(out, r)
		repos[r.repo] -= r.bytes
		total -= r.bytes
		files--
	}
	for _, r := range rest {
		if total <= lim.bytes && files <= lim.files {
			break
		}
		out = append(out, r)
		total -= r.bytes
		files--
	}
	return out
}

// fits reports whether lim has room for r once every kept run is evicted.
func (h *holding) fits(r cachedRun, lim observationLimits) bool {
	return r.bytes <= min(lim.repo, lim.bytes-h.stuck) && h.stuckFiles < lim.files
}

// evict deletes runs, stopping at the first that will not go.
func (h *holding) evict(root *os.Root, runs []cachedRun) error {
	for _, r := range runs {
		if err := root.Remove(r.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		h.runs = slices.DeleteFunc(h.runs, func(k cachedRun) bool { return k.name == r.name })
	}
	return nil
}

// sweep deletes what expired by now, what a crash left staged, and what is
// over lim. It never creates the directory.
func (c *observationCache) sweep(now time.Time, lim observationLimits) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	root, err := c.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	h, err := scan(root)
	if err != nil {
		return err
	}
	if err = h.expire(root, now); err != nil {
		return err
	}
	return h.evict(root, h.excess(nil, lim))
}

// admission is one payload to keep.
type admission struct {
	run     cachedRun
	payload []byte
	now     time.Time
	lim     observationLimits
	space   func(dir string) (uint64, error)
	// owned checks again, just before publication, that the run may have it.
	owned func() error
}

// keep publishes a's payload, whole or not at all, evicting older runs to
// fit. The same payload again changes nothing, and another for the same run
// is a conflict.
func (c *observationCache) keep(a admission) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	root, err := c.open(true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	switch old, err := readCached(root, a.run.name); {
	case err == nil && bytes.Equal(old, a.payload):
		return nil
	case err == nil:
		return errObservationConflict
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	h, err := scan(root)
	if err != nil {
		return err
	}
	if err = h.expire(root, a.now); err != nil {
		return err
	}
	if !h.whole || !h.fits(a.run, a.lim) {
		return errObservationSize
	}
	if err = a.room(c.dir, uint64(a.run.bytes)); err != nil {
		return err
	}
	if err = h.evict(root, h.excess(&a.run, a.lim)); err != nil {
		return err
	}
	return a.publish(root, c.dir)
}

// room refuses to leave less than the free space the volume must keep once
// need more bytes are taken.
func (a admission) room(dir string, need uint64) error {
	free, err := a.space(dir)
	if err != nil {
		return errObservationUnknown
	}
	if free < need || free-need < a.lim.free {
		return errObservationSpace
	}
	return nil
}

// publish writes the payload under a staged name and, once it is on disk
// and still allowed, renames it.
func (a admission) publish(root *os.Root, dir string) error {
	staged := ".staged-" + Secret()[:32]
	f, err := root.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = root.Remove(staged)
		}
	}()
	if _, err = f.Write(a.payload); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = a.room(dir, 0); err != nil {
		return err
	}
	if err = a.owned(); err != nil {
		return err
	}
	if err = root.Rename(staged, a.run.name); err != nil {
		return err
	}
	published = true
	return nil
}

// read is the payload kept for run, or fs.ErrNotExist when none is. It takes
// no lock: a file is whole from the moment it has its name, and one evicted
// while it is read is still read whole.
func (c *observationCache) read(run cachedRun) ([]byte, error) {
	root, err := c.open(false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return readCached(root, run.name)
}

// cacheDir is what readCached asks of the cache's directory, an os.Root.
type cacheDir interface {
	Lstat(name string) (fs.FileInfo, error)
	Open(name string) (*os.File, error)
}

// cacheLooks bounds how often a read looks again at a name whose file was
// evicted, and perhaps added again, between two steps of a look.
const cacheLooks = 10

// ownFile reports whether info is a file the cache may read: regular, within
// the size limit, this user's, closed to others, and under no second name.
// One evicted meanwhile has no name left, and is still the cache's.
func ownFile(info fs.FileInfo) bool {
	st := info.Sys().(*syscall.Stat_t)
	return info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0 && st.Nlink <= 1 && int(st.Uid) == os.Geteuid() && info.Size() <= gate.MaxObservationCompressed
}

// readCached reads a kept file only if it is the cache's own (ownFile). A
// name whose file changes on every look has none that stays, so it reads as
// missing.
func readCached(dir cacheDir, name string) ([]byte, error) {
	for range cacheLooks {
		data, settled, err := lookCached(dir, name)
		if settled || err != nil {
			return data, err
		}
	}
	return nil, fs.ErrNotExist
}

// lookCached is one look at name's file. It is not settled when the file
// was evicted during the look: another may have the name now, and is checked
// afresh.
func lookCached(dir cacheDir, name string) (data []byte, settled bool, err error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, false, err
	}
	if !ownFile(info) {
		return nil, false, errObservationUnsafe
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !os.SameFile(info, opened) {
		return nil, false, nil
	}
	if !ownFile(opened) { // an inode can change, or be used again, since the look
		return nil, false, errObservationUnsafe
	}
	data, err = io.ReadAll(io.LimitReader(f, opened.Size()+1))
	return data, true, err
}

// diskSpace is the space dir's volume has left for this user.
func diskSpace(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// ObservationDir is where the store keeps the observation cache.
func (s *Store) ObservationDir() string {
	return filepath.Join(filepath.Dir(s.path), ObservationDirName)
}

// laneNames are names sorted, for comparing two sets of lanes.
func laneNames(names []string) string {
	slices.Sort(names)
	return strings.Join(names, "\x00")
}
