package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var cacheNow = time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)

// small is a cache of four one-block files, two of them of one repository.
var small = observationLimits{bytes: 4 * oneBlock, repo: 2 * oneBlock, files: 100, free: 1000}

const oneBlock = observationBlock + observationOverhead

func newCache(t *testing.T) *observationCache {
	t.Helper()
	return &observationCache{dir: filepath.Join(t.TempDir(), ObservationDirName)}
}

func plenty(string) (uint64, error) { return 1 << 40, nil }

// admit is repo's run, stored age ago, with a payload of its own.
func admit(repo, run string, age time.Duration) admission {
	data := []byte("payload of " + repo + " " + run)
	entry, _ := cachedRunOf(repo, run, cacheNow.Add(-age), len(data))
	return admission{run: entry, payload: data, now: cacheNow, lim: small, space: plenty, owned: func() error { return nil }}
}

func mustKeep(t *testing.T, c *observationCache, all ...admission) {
	t.Helper()
	for _, a := range all {
		if err := c.keep(a); err != nil {
			t.Fatalf("keep %s: %v", a.payload, err)
		}
	}
}

// holds fails unless the directory holds exactly the files of want.
func holds(t *testing.T, c *observationCache, want ...admission) {
	t.Helper()
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	var got, names []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	for _, a := range want {
		names = append(names, a.run.name)
		if data, err := c.read(a.run); err != nil || !bytes.Equal(data, a.payload) {
			t.Errorf("%s: read %q, %v", a.payload, data, err)
		}
	}
	slices.Sort(names)
	if !slices.Equal(got, names) {
		t.Errorf("holds %v, want %v", got, names)
	}
}

// A repository over its share loses its own oldest runs and no other's; the
// cache over its whole size loses the oldest of all. What was evicted can
// come back.
func TestTheCacheEvictsTheOldestInScope(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	other := admit("r2", "a", 9*time.Hour)
	a, b, d := admit("r1", "a", 3*time.Hour), admit("r1", "b", 2*time.Hour), admit("r1", "c", time.Hour)
	mustKeep(t, c, other, b, a)
	holds(t, c, other, a, b)
	mustKeep(t, c, d)
	holds(t, c, other, b, d)
	third, fourth := admit("r3", "a", 0), admit("r3", "b", 0)
	mustKeep(t, c, third)
	holds(t, c, other, b, d, third)
	mustKeep(t, c, fourth)
	holds(t, c, b, d, third, fourth)
	// Restarted, the cache accounts for what it finds.
	c = &observationCache{dir: c.dir}
	mustKeep(t, c, other)
	holds(t, c, other, d, third, fourth)
}

func TestTheCacheBoundsItsFiles(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	var all []admission
	for i := range 5 {
		a := admit(fmt.Sprintf("r%d", i), "a", time.Duration(9-i)*time.Hour)
		a.lim.files = 3
		mustKeep(t, c, a)
		all = append(all, a)
	}
	holds(t, c, all[2:]...)
	// A sweep holds the cache to limits that have shrunk since.
	lim := small
	lim.files = 1
	if err := c.sweep(cacheNow, lim); err != nil {
		t.Fatal(err)
	}
	holds(t, c, all[4])
	for name, change := range map[string]func(*observationLimits){
		"a repository's share": func(l *observationLimits) { l.repo = oneBlock - 1 },
		"the whole cache":      func(l *observationLimits) { l.bytes = oneBlock - 1 },
		"no file":              func(l *observationLimits) { l.files = 0 },
	} {
		big := admit("r9", "big", 0)
		change(&big.lim)
		if err := c.keep(big); !errors.Is(err, errObservationSize) {
			t.Errorf("over %s: %v", name, err)
		}
		holds(t, c, all[4])
	}
}

// A run goes fourteen days after it was stored, by a sweep or by the next
// admission, and so does one only a wrong clock could have dated.
func TestTheCacheExpiresRunsByTheirOwnTime(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	if err := c.sweep(cacheNow, small); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a sweep made the directory: %v", err)
	}
	old, young := admit("r1", "old", 14*day-time.Hour), admit("r1", "young", time.Hour)
	mustKeep(t, c, old, young)
	if err := c.sweep(cacheNow.Add(time.Hour-time.Nanosecond), small); err != nil {
		t.Fatal(err)
	}
	holds(t, c, old, young)
	if err := c.sweep(cacheNow.Add(time.Hour), small); err != nil {
		t.Fatal(err)
	}
	holds(t, c, young)
	ahead, late := admit("r2", "ahead", -time.Hour), admit("r3", "late", 0)
	mustKeep(t, c, ahead)
	late.now = cacheNow.Add(15 * day)
	late.run, _ = cachedRunOf("r3", "late", late.now, len(late.payload))
	mustKeep(t, c, late)
	holds(t, c, late)
	mustKeep(t, c, ahead)
	if err := c.sweep(cacheNow, small); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(c.dir); len(left) != 0 {
		t.Errorf("runs dated ahead stayed: %v", left)
	}
}

// Without the free space to keep, or when it cannot be told, nothing is
// kept and nothing is evicted for it; space lost while the file is written
// takes the file back.
func TestTheCacheLeavesTheDiskItsFreeSpace(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	a, b := admit("r1", "a", 2*time.Hour), admit("r1", "b", time.Hour)
	mustKeep(t, c, a, b)
	enough := uint64(oneBlock) + small.free
	replies := func(free ...uint64) func(string) (uint64, error) {
		return func(string) (uint64, error) {
			next := free[0]
			free = free[1:]
			return next, nil
		}
	}
	for name, d := range map[string]struct {
		space func(string) (uint64, error)
		want  error
	}{
		"low":       {replies(enough - 1), errObservationSpace},
		"exhausted": {replies(0), errObservationSpace},
		"unknown":   {func(string) (uint64, error) { return 0, errors.New("no answer") }, errObservationUnknown},
	} {
		in := admit("r1", "c", 0)
		in.space = d.space
		if err := c.keep(in); !errors.Is(err, d.want) {
			t.Errorf("%s: %v, want %v", name, err, d.want)
		}
		holds(t, c, a, b)
	}
	in := admit("r1", "c", 0)
	in.space = replies(enough, small.free-1)
	if err := c.keep(in); !errors.Is(err, errObservationSpace) {
		t.Errorf("space lost meanwhile: %v", err)
	}
	holds(t, c, b)
	in.space = replies(enough, small.free)
	mustKeep(t, c, in)
	holds(t, c, b, in)
	if free, err := diskSpace(c.dir); err != nil || free == 0 {
		t.Errorf("the real probe: %d, %v", free, err)
	}
	if _, err := diskSpace(filepath.Join(c.dir, "missing")); err == nil {
		t.Error("the real probe answered for no directory")
	}
}

// A run no longer the caller's by the time its file is written is not
// published.
func TestTheCacheChecksOwnershipBeforePublishing(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	lost := errors.New("lost")
	in := admit("r1", "a", 0)
	in.owned = func() error {
		if staged, err := filepath.Glob(filepath.Join(c.dir, ".staged-*")); err != nil || len(staged) != 1 {
			t.Errorf("staged %v, %v", staged, err)
		}
		return lost
	}
	if err := c.keep(in); !errors.Is(err, lost) {
		t.Errorf("kept: %v", err)
	}
	holds(t, c)
}

// A run that will not be deleted, or a file that cannot be written, refuses
// the new run and leaves nothing staged.
func TestTheCacheSurvivesAFailingDisk(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	a, b := admit("r1", "a", 2*time.Hour), admit("r1", "b", time.Hour)
	mustKeep(t, c, a, b)
	in := admit("r1", "c", 0)
	stuck := filepath.Join(c.dir, a.run.name)
	in.space = func(string) (uint64, error) { // after the scan, before the eviction
		if err := errors.Join(os.Remove(stuck), os.MkdirAll(filepath.Join(stuck, "x"), 0o700)); err != nil {
			t.Error(err)
		}
		return 1 << 40, nil
	}
	if err := c.keep(in); err == nil {
		t.Error("kept a run without the eviction it needs")
	}
	if err := os.RemoveAll(stuck); err != nil {
		t.Fatal(err)
	}
	holds(t, c, b)
	in = admit("r2", "a", 0)
	in.space = func(string) (uint64, error) { return 1 << 40, os.RemoveAll(c.dir) }
	if err := c.keep(in); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("wrote to a directory that is gone: %v", err)
	}
	in.space = plenty
	mustKeep(t, c, in)
	holds(t, c, in)
}

// A directory with more names than one scan looks at takes no more runs,
// and a file is charged what the disk gave it when that is more.
func TestTheCacheRefusesWhatItCannotAccountFor(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	a := admit("r1", "a", time.Hour)
	mustKeep(t, c, a)
	for i := range observationScan {
		if err := os.WriteFile(filepath.Join(c.dir, fmt.Sprintf("other-%d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.keep(admit("r1", "b", 0)); !errors.Is(err, errObservationSize) {
		t.Errorf("over the scan's bound: %v", err)
	}
	if err := os.Remove(filepath.Join(c.dir, "other-0")); err != nil {
		t.Fatal(err)
	}
	mustKeep(t, c, admit("r1", "b", 0))
	for _, f := range []struct{ size, blocks, want int64 }{
		{0, 0, 4096}, {1, 0, 8192}, {4096, 8, 8192}, {4097, 8, 12288}, {1, 256, 128<<10 + 4096},
	} {
		if got := observationCharge(f.size, f.blocks); got != f.want {
			t.Errorf("%d bytes on %d blocks charged %d, want %d", f.size, f.blocks, got, f.want)
		}
	}
}

// What a crash left staged goes with the next sweep or admission. Names,
// links and directories the cache did not make are neither counted, read
// through nor touched.
func TestTheCacheTouchesOnlyItsOwnFiles(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	a := admit("r1", "a", time.Hour)
	mustKeep(t, c, a)
	outside := filepath.Join(t.TempDir(), "outside")
	write := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, a.payload, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(outside, 0o600)
	in := func(name string) string { return filepath.Join(c.dir, name) }
	staged := ".staged-" + strings.Repeat("a", 32)
	leftovers := func() {
		write(in(staged), 0o600)
		if err := c.sweep(cacheNow, small); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(in(staged)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a sweep left a staged file: %v", err)
		}
		write(in(staged), 0o600)
	}
	leftovers()
	linked, dir, hard, open := admit("r1", "linked", 20*day), admit("r1", "dir", 20*day), admit("r1", "hard", 0), admit("r1", "open", 0)
	stagedLink := ".staged-" + strings.Repeat("b", 32)
	for _, name := range []string{linked.run.name, stagedLink} {
		if err := os.Symlink(outside, in(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(in(dir.run.name), 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := []string{"notes.txt", ".staged-x", strings.ToUpper(a.run.name), "x" + a.run.name}
	for _, name := range foreign {
		write(in(name), 0o600)
	}
	b := admit("r1", "b", time.Minute)
	mustKeep(t, c, b) // a and b are r1's whole share: nothing else counts
	if _, err := os.Lstat(in(staged)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an admission left a staged file: %v", err)
	}
	for _, name := range append(foreign, linked.run.name, stagedLink, dir.run.name) {
		if _, err := os.Lstat(in(name)); err != nil {
			t.Errorf("%s was touched: %v", name, err)
		}
	}
	if err := os.Link(outside, in(hard.run.name)); err != nil {
		t.Fatal(err)
	}
	write(in(open.run.name), 0o600)
	if err := os.Chmod(in(open.run.name), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []admission{linked, dir, hard, open} {
		if err := c.keep(bad); !errors.Is(err, errObservationUnsafe) {
			t.Errorf("%s: %v", bad.payload, err)
		}
		if _, err := c.read(bad.run); !errors.Is(err, errObservationUnsafe) {
			t.Errorf("%s read: %v", bad.payload, err)
		}
	}
	if data, err := os.ReadFile(outside); err != nil || !bytes.Equal(data, a.payload) {
		t.Errorf("a file outside changed: %q, %v", data, err)
	}
}

// The directory must be the server's own: never a link, and closed to
// others before anything is added.
func TestTheCacheDirectoryIsPrivate(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, c.dir); err != nil {
		t.Fatal(err)
	}
	a := admit("r1", "a", 0)
	if err := errors.Join(c.keep(a), c.sweep(cacheNow, small)); !errors.Is(err, errObservationUnsafe) {
		t.Errorf("used a link: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("wrote through a link: %v", entries)
	}
	if err := os.Remove(c.dir); err != nil {
		t.Fatal(err)
	}
	mustKeep(t, c, a)
	if err := os.Chmod(c.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.keep(admit("r1", "b", 0)); !errors.Is(err, errObservationUnsafe) {
		t.Errorf("used an open directory: %v", err)
	}
	if err := c.sweep(cacheNow.Add(15*day), small); err != nil {
		t.Errorf("an open directory is not swept: %v", err)
	}
	holds(t, c)
}

// readWhile reads all in turn, sweeping now and then, until done closes.
func readWhile(t *testing.T, c *observationCache, all []admission, done <-chan struct{}) {
	for i := 0; ; i++ {
		select {
		case <-done:
			return
		default:
		}
		a := all[i%len(all)]
		if data, err := c.read(a.run); !errors.Is(err, fs.ErrNotExist) && (err != nil || !bytes.Equal(data, a.payload)) {
			t.Errorf("read %q, %v; want %q", data, err, a.payload)
		}
		if i%16 == 0 {
			if err := c.sweep(cacheNow, small); err != nil {
				t.Errorf("sweep: %v", err)
			}
		}
	}
}

// Writers, readers and sweeps at once: a reader gets a whole payload or
// none, and the cache ends within its limits with nothing staged.
func TestTheCacheUnderConcurrentUse(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	var all []admission
	for i := range 60 {
		all = append(all, admit(fmt.Sprintf("r%d", i%3), fmt.Sprintf("run-%d", i), time.Duration(i)*time.Minute))
	}
	var writers, readers sync.WaitGroup
	done := make(chan struct{})
	for w := range 3 {
		writers.Go(func() {
			for i := w; i < len(all); i += 2 { // some runs twice, at once
				if err := c.keep(all[i]); err != nil {
					t.Errorf("keep: %v", err)
				}
			}
		})
		readers.Go(func() { readWhile(t, c, all, done) })
	}
	writers.Wait()
	close(done)
	readers.Wait()
	entries, err := os.ReadDir(c.dir)
	if err != nil || len(entries) != 4 {
		t.Fatalf("left %d files, %v; want 4", len(entries), err)
	}
	repos := map[string]int{}
	for _, e := range entries {
		repos[strings.Split(e.Name(), "-")[1]]++
	}
	for repo, n := range repos {
		if n > 2 {
			t.Errorf("%s holds %d files, over its share", repo, n)
		}
	}
}

// The server sweeps when it starts and hourly while nothing is submitted,
// and says a failure once.
func TestAnIdleServerSweeps(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := newCache(t)
		var said []string
		s := Service{Store: &Store{observations: c}, Logf: func(f string, args ...any) { said = append(said, fmt.Sprintf(f, args...)) }}
		at := func(run string, stored time.Time) admission {
			a := admit("r1", run, 0)
			a.now = time.Now()
			a.run, _ = cachedRunOf("r1", run, stored, len(a.payload))
			return a
		}
		now := time.Now()
		gone, soon, later := at("gone", now.Add(-14*day+time.Second)), at("soon", now.Add(-14*day+90*time.Minute)), at("later", now)
		mustKeep(t, c, gone, soon)
		time.Sleep(time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); s.RunObservationSweep(ctx) }()
		synctest.Wait()
		holds(t, c, soon)
		mustKeep(t, c, later)
		time.Sleep(time.Hour + time.Minute)
		synctest.Wait()
		holds(t, c, soon, later)
		time.Sleep(time.Hour)
		synctest.Wait()
		holds(t, c, later)
		if err := os.RemoveAll(c.dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.dir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Hour)
		cancel()
		<-done
		if len(said) != 1 || !strings.Contains(said[0], "not a private directory") {
			t.Errorf("logged %q", said)
		}
	})
}
