package control

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// racedDir is a cache directory where something else happens during a look:
// before the name is looked at, between that and the open, or after it.
type racedDir struct {
	*os.Root
	looking, looked, opened func()
}

func (d racedDir) Lstat(name string) (fs.FileInfo, error) {
	if d.looking == nil {
		info, err := d.Root.Lstat(name)
		d.looked()
		return info, err
	}
	// The file loses its name while it is looked at, so it shows no link.
	f, err := d.Root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	d.looking()
	return f.Stat()
}

func (d racedDir) Open(name string) (*os.File, error) {
	f, err := d.Root.Open(name)
	d.opened()
	return f, err
}

// A file evicted at any step of a read is read whole, read as the one added
// again under its name, or missing, and never taken for a file that is not
// the cache's. One that is not, put there meanwhile, is still refused, and so
// is one that stops being so under the same inode.
func TestAReadSettlesWhateverIsEvictedDuringIt(t *testing.T) {
	t.Parallel()
	a := admit("r1", "a", 0)
	longer := bytes.Repeat(a.payload, 3)
	type steps struct {
		evict, again, link, open, second func()
		rewrite                          func(data []byte) func()
	}
	for name, c := range map[string]struct {
		race func(d *racedDir, s steps)
		data []byte
		want error
	}{
		"evicted before the look ends":     {func(d *racedDir, s steps) { d.looking = s.evict }, nil, fs.ErrNotExist},
		"evicted before the open":          {func(d *racedDir, s steps) { d.looked = s.evict }, nil, fs.ErrNotExist},
		"added again before the open":      {func(d *racedDir, s steps) { d.looked = once(s.again) }, a.payload, nil},
		"added again before every open":    {func(d *racedDir, s steps) { d.looked = s.again }, nil, fs.ErrNotExist},
		"evicted once open":                {func(d *racedDir, s steps) { d.opened = s.evict }, a.payload, nil},
		"replaced by a link to one inside": {func(d *racedDir, s steps) { d.looked = once(s.link) }, nil, errObservationUnsafe},
		"longer, under the same inode":     {func(d *racedDir, s steps) { d.looked = s.rewrite(longer) }, longer, nil},
		"too large, under the same inode":  {func(d *racedDir, s steps) { d.looked = s.rewrite(make([]byte, gate.MaxObservationCompressed+1)) }, nil, errObservationUnsafe},
		"opened to others":                 {func(d *racedDir, s steps) { d.looked = s.open }, nil, errObservationUnsafe},
		"given a second name":              {func(d *racedDir, s steps) { d.looked = once(s.second) }, nil, errObservationUnsafe},
	} {
		cache := newCache(t)
		other := admit("r2", "other", 0)
		mustKeep(t, cache, a, other)
		root, err := cache.open(false)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(cache.dir, a.run.name)
		must := func(err error) {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		s := steps{
			evict: func() { must(os.Remove(path)) },
			again: func() { // the old file keeps its inode, so the new one has another
				must(os.Rename(path, filepath.Join(t.TempDir(), "old")))
				must(os.WriteFile(path, a.payload, 0o600))
			},
			link:    func() { must(errors.Join(os.Remove(path), os.Symlink(other.run.name, path))) },
			open:    func() { must(os.Chmod(path, 0o644)) },
			second:  func() { must(os.Link(path, filepath.Join(cache.dir, "second"))) },
			rewrite: func(data []byte) func() { return func() { must(os.WriteFile(path, data, 0o600)) } },
		}
		d := racedDir{Root: root, looked: func() {}, opened: func() {}}
		c.race(&d, s)
		data, err := readCached(d, a.run.name)
		if !errors.Is(err, c.want) || !bytes.Equal(data, c.data) {
			t.Errorf("%s: read %q, %v; want %v", name, data, err, c.want)
		}
		_ = root.Close()
	}
}

// once is do, the first time only.
func once(do func()) func() {
	done := false
	return func() {
		if !done {
			done = true
			do()
		}
	}
}
