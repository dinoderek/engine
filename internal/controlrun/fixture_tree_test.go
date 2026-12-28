package controlrun

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// tree is the files of a fixture's directory, held in memory: a copy needs
// nothing of the directory it was captured from. It is never changed.
type tree struct {
	root    string
	entries []treeEntry
}

// treeEntry is a directory, or a file with its data. A rooted file names the
// tree's root, which each copy replaces with its own.
type treeEntry struct {
	path   string
	mode   fs.FileMode
	data   []byte
	rooted bool
}

// captureTree reads the named entries of root and all they hold. It refuses
// a binary file that names root, whose copies would still point there, and
// anything but files and directories.
func captureTree(root string, names ...string) (tree, error) {
	tr := tree{root: root}
	for _, name := range names {
		err := filepath.WalkDir(filepath.Join(root, name), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			e := treeEntry{mode: info.Mode()}
			if e.path, err = filepath.Rel(root, path); err != nil {
				return err
			}
			switch {
			case d.Type().IsRegular():
				if e.data, err = os.ReadFile(path); err != nil {
					return err
				}
				e.rooted = bytes.Contains(e.data, []byte(root))
				if e.rooted && bytes.IndexByte(e.data, 0) >= 0 {
					return fmt.Errorf("the binary file %s names the fixture's root", e.path)
				}
			case !d.IsDir():
				return fmt.Errorf("%s is neither a file nor a directory", e.path)
			}
			tr.entries = append(tr.entries, e)
			return nil
		})
		if err != nil {
			return tree{}, fmt.Errorf("capture a fixture: %w", err)
		}
	}
	return tr, nil
}

// write makes a private copy of the tree in root, an existing directory.
func (tr tree) write(root string) error {
	for _, e := range tr.entries {
		path := filepath.Join(root, e.path)
		if e.mode.IsDir() {
			if err := os.Mkdir(path, e.mode.Perm()); err != nil {
				return fmt.Errorf("copy a fixture: %w", err)
			}
			continue
		}
		data := e.data
		if e.rooted {
			data = bytes.ReplaceAll(data, []byte(tr.root), []byte(root))
		}
		if err := os.WriteFile(path, data, e.mode.Perm()); err != nil {
			return fmt.Errorf("copy a fixture: %w", err)
		}
	}
	return nil
}

// seed is a tree built once, by the first test to need it. A build that
// fails, or ends its test, fails every test that needs the seed.
type seed struct {
	once sync.Once
	tree tree
	err  error
}

func (s *seed) get(build func() (tree, error)) (tree, error) {
	s.once.Do(func() {
		s.err = errors.New("the test that built this fixture ended first")
		s.tree, s.err = build()
	})
	return s.tree, s.err
}

// copyTo is a new directory of t's holding a private copy of the seed.
func (s *seed) copyTo(t *testing.T, build func(*testing.T) (tree, error)) string {
	t.Helper()
	tr, err := s.get(func() (tree, error) { return build(t) })
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := tr.write(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestATreesCopiesNeedNothingOfItsSource(t *testing.T) {
	t.Parallel()
	source := t.TempDir()
	writeFiles(t, source, map[string]string{"repo/config": "url = " + source + "/origin\n", "repo/refs/main": "c1\n", "left/out": "x"})
	if err := os.Chmod(filepath.Join(source, "repo", "refs", "main"), 0o400); err != nil {
		t.Fatal(err)
	}
	tr, err := captureTree(source, "repo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	first, second := t.TempDir(), t.TempDir()
	for _, root := range []string{first, second} {
		if err := tr.write(root); err != nil {
			t.Fatal(err)
		}
		// A change to the first copy never reaches the second.
		if got, err := os.ReadFile(filepath.Join(root, "repo", "config")); err != nil || string(got) != "url = "+root+"/origin\n" {
			t.Errorf("config %q, %v", got, err)
		}
		if err := os.WriteFile(filepath.Join(root, "repo", "config"), []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.Join(root, "repo", "refs", "main")); err != nil || info.Mode().Perm() != 0o400 {
			t.Errorf("mode %v, %v", info, err)
		}
		if _, err := os.Stat(filepath.Join(root, "left")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("an entry not named was copied: %v", err)
		}
	}
}

func TestATreeRefusesWhatItCannotCopy(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"binary/index": "\x00" + root, "text/config": root})
	if err := os.Mkdir(filepath.Join(root, "link"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "link", "to")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"binary": "binary/index names the fixture's root", "link": "link/to is neither", "missing": "no such file"} {
		if tr, err := captureTree(root, name); err == nil || !strings.Contains(err.Error(), want) || tr.entries != nil {
			t.Errorf("%s: %d entries, %v", name, len(tr.entries), err)
		}
	}
	tr, err := captureTree(root, "text")
	if err != nil {
		t.Fatal(err)
	}
	// It never writes over what a directory holds.
	if err := tr.write(root); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a copy over its source: %v", err)
	}
}

func TestASeedIsBuiltOnceForParallelTests(t *testing.T) {
	t.Parallel()
	var s seed
	builds, roots := 0, make([]string, 8)
	t.Run("copies", func(t *testing.T) {
		for i := range roots {
			t.Run("", func(t *testing.T) {
				t.Parallel()
				root := s.copyTo(t, func(t *testing.T) (tree, error) {
					builds++
					dir := t.TempDir()
					writeFiles(t, dir, map[string]string{"a": "seeded"})
					return captureTree(dir, "a")
				})
				if got, err := os.ReadFile(filepath.Join(root, "a")); err != nil || string(got) != "seeded" {
					t.Errorf("copy %q, %v", got, err)
				}
				writeFiles(t, root, map[string]string{"a": root})
				roots[i] = root
			})
		}
	})
	slices.Sort(roots)
	if builds != 1 || len(slices.Compact(roots)) != 8 {
		t.Errorf("%d builds for copies %v", builds, roots)
	}
}

// Neither a failed build nor one that ended its test, as t.Fatal does, is
// taken for a seed or tried again.
func TestAFailedSeedFailsEveryTestThatNeedsIt(t *testing.T) {
	t.Parallel()
	broken := errors.New("close: disk full")
	for want, build := range map[string]func() (tree, error){
		"disk full":   func() (tree, error) { return tree{}, broken },
		"ended first": func() (tree, error) { runtime.Goexit(); return tree{}, nil },
	} {
		var s seed
		builds := 0
		counted := func() (tree, error) { builds++; return build() }
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = s.get(counted)
		}()
		<-done
		if _, err := s.get(counted); err == nil || !strings.Contains(err.Error(), want) || builds != 1 {
			t.Errorf("%v after %d builds, want %q", err, builds, want)
		}
	}
}
