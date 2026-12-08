package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// A keyed session's commands may not leave its sandbox, so what a build
// writes outside the workspace must be writable in it: the profile adds the
// host's Go build and module caches, as the go on the window's PATH reports
// them, unless one holds the keys' folder or lies in it.

// goCaches are the host's GOCACHE and GOMODCACHE that the session may
// write: none when the window finds no go, or go cannot say.
func goCaches(ctx context.Context, path []string, envPath, keys string) []string {
	dirs := append(append([]string{}, path...), filepath.SplitList(envPath)...)
	bin := onPath(dirs, "go")
	if bin == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, bin, "env", "GOCACHE", "GOMODCACHE")
	// Outside any module, on the go found, which reads no go.mod and so
	// downloads no toolchain.
	cmd.Dir = os.TempDir()
	cmd.Env = append(keyEnv(os.Environ()), "GOTOOLCHAIN=local", "PATH="+strings.Join(dirs, string(filepath.ListSeparator)))
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var caches []string
	for _, dir := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		dir = filepath.Clean(strings.TrimSpace(dir))
		if filepath.IsAbs(dir) && !overlaps(dir, keys) {
			caches = append(caches, dir)
		}
	}
	return caches
}

// onPath is the first executable called name in dirs, or "".
func onPath(dirs []string, name string) string {
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// overlaps reports whether a holds b or lies in it.
func overlaps(a, b string) bool {
	within := func(x, y string) bool {
		rel, err := filepath.Rel(y, x)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return within(a, b) || within(b, a)
}
