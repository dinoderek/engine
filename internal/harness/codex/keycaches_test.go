package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The caches come from the first go on the window's PATH, prefix first;
// one that is not a folder path, or overlaps the keys' folder, is left out.
func TestGoCaches(t *testing.T) {
	ctx := context.Background()
	keys := "/home/me/.local/share/engine/codex-keys"
	first := fakeGo(t, "/c/build", "off", "/home/me", keys+"/k/cache", "/c/mod")
	later := fakeGo(t, "/later")
	if got := goCaches(ctx, []string{first}, later, keys); !slices.Equal(got, []string{"/c/build", "/c/mod"}) {
		t.Errorf("caches %v", got)
	}
	if got := goCaches(ctx, nil, later, keys); !slices.Equal(got, []string{"/later"}) {
		t.Errorf("from PATH: %v", got)
	}
	if got := goCaches(ctx, []string{t.TempDir()}, "", keys); got != nil {
		t.Errorf("no go: %v", got)
	}
	broken := t.TempDir()
	write(t, filepath.Join(broken, "go"), "#!/bin/sh\nexit 1\n", 0o755)
	if got := goCaches(ctx, []string{broken}, later, keys); got != nil {
		t.Errorf("a go that fails: %v", got)
	}
	plain := t.TempDir()
	write(t, filepath.Join(plain, "go"), "not run", 0o644)
	if onPath([]string{plain}, "go") != "" {
		t.Error("a file that is not executable is a go")
	}
	if err := os.Mkdir(filepath.Join(plain, "x"), 0o755); err != nil || onPath([]string{plain}, "x") != "" {
		t.Errorf("a folder is a go: %v", err)
	}
}

func TestOverlaps(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"/a", "/a/b", true}, {"/a/b", "/a", true}, {"/a", "/a", true}, {"/a/b", "/a/c", false}, {"/ab", "/a", false}, {"/..x", "/", true}} {
		if got := overlaps(c.a, c.b); got != c.want {
			t.Errorf("overlaps(%s, %s) = %v", c.a, c.b, got)
		}
	}
}
