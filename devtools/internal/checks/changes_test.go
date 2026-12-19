package checks

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/repo"
)

// gitRepo makes a clone of a bare origin in a temp dir. origin's main holds
// keep.go, edit.go and gone.go; the clone is on branch work, one commit ahead
// of where it forked, while origin's main moved on by a commit of its own.
// It returns the clone's Env and the fork point.
func gitRepo(t *testing.T) (Env, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	origin, root := filepath.Join(dir, "origin.git"), filepath.Join(dir, "clone")
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := repo.Exec(dir, "git", args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return strings.TrimSpace(out)
	}
	commit := func(dir, msg string) {
		run(dir, "add", "-A")
		run(dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", msg)
	}
	run(dir, "init", "--quiet", "--bare", "--initial-branch=main", origin)
	run(dir, "clone", "--quiet", origin, root)
	writeFiles(t, root, map[string]string{
		"keep.go": "package m\n", "edit.go": "package m\n\nfunc a() {}\n", "gone.go": "package m\n",
		".gitignore": "ignored.go\n",
	})
	commit(root, "base")
	run(root, "push", "--quiet", "origin", "HEAD:main")
	fork := run(root, "rev-parse", "HEAD")
	writeFiles(t, root, map[string]string{"main.go": "package m\n"})
	commit(root, "main moves on")
	run(root, "push", "--quiet", "origin", "HEAD:main")
	run(root, "checkout", "--quiet", "-b", "work", fork)
	run(root, "remote", "set-head", "origin", "main")
	writeFiles(t, root, map[string]string{"edit.go": "package m\n\nfunc a() {}\n\nfunc b() {}\n"})
	commit(root, "work")
	return Env{Root: root, Run: repo.Exec, Out: &bytes.Buffer{}}, fork
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangeBase(t *testing.T) {
	e, fork := gitRepo(t)
	if base, unknown, err := e.changeBase(""); base != fork || unknown != "" || err != nil {
		t.Errorf("merge base with origin's default branch = %q, %q, %v; want %s", base, unknown, err, fork)
	}
	head, _ := repo.Exec(e.Root, "git", "rev-parse", "HEAD")
	if base, _, err := e.changeBase("HEAD"); base != strings.TrimSpace(head) || err != nil {
		t.Errorf("-base HEAD = %q, %v; want HEAD", base, err)
	}
	if _, _, err := e.changeBase("no-such-ref"); err == nil || !strings.Contains(err.Error(), "no merge base of no-such-ref") {
		t.Errorf("-base no-such-ref: %v", err)
	}

	// Without origin/HEAD, origin is asked.
	if out, err := repo.Exec(e.Root, "git", "remote", "set-head", "origin", "--delete"); err != nil {
		t.Fatal(out)
	}
	if base, _, err := e.changeBase(""); base != fork || err != nil {
		t.Errorf("asking origin: %q, %v", base, err)
	}
	if out, err := repo.Exec(e.Root, "git", "remote", "remove", "origin"); err != nil {
		t.Fatal(out)
	}
	if _, _, err := e.changeBase(""); err == nil || !strings.Contains(err.Error(), "set DEV_UNIT_BASE=<commit> or pass -base") {
		t.Errorf("no origin: %v", err)
	}
}

func TestChangeBaseFromCI(t *testing.T) {
	e, fork := gitRepo(t)
	env := map[string]string{}
	e.LookupEnv = func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	for value, why := range map[string]string{
		"":                      `DEV_UNIT_BASE is ""`,
		strings.Repeat("0", 40): "DEV_UNIT_BASE is \"0000",
		strings.Repeat("a", 40): "names aaaa", // a commit this clone lacks
	} {
		env[BaseEnv] = value
		if base, unknown, err := e.changeBase(""); base != "" || !strings.Contains(unknown, why) || err != nil {
			t.Errorf("%s=%q: %q, %q, %v; want it unknown: %s", BaseEnv, value, base, unknown, err, why)
		}
	}
	env[BaseEnv] = fork
	if base, unknown, err := e.changeBase(""); base != fork || unknown != "" || err != nil {
		t.Errorf("%s=fork: %q, %q, %v", BaseEnv, base, unknown, err)
	}
	if base, _, _ := e.changeBase("HEAD"); base == fork {
		t.Errorf("-base must win over %s", BaseEnv)
	}
}

func TestChangedLines(t *testing.T) {
	e, fork := gitRepo(t)
	writeFiles(t, e.Root, map[string]string{
		"keep.go":          "package m\n\nvar staged = 1\n",
		"edit.go":          "package m\n\nfunc a() { edited() }\n\nfunc b() {}\n",
		"new/untracked.go": "package n\n\nvar u = 1",
		"ignored.go":       "package m\n",
		"notes.txt":        "not Go\n",
	})
	if out, err := repo.Exec(e.Root, "git", "add", "keep.go"); err != nil {
		t.Fatal(out)
	}
	if err := os.Remove(filepath.Join(e.Root, "gone.go")); err != nil {
		t.Fatal(err)
	}
	got, err := e.changedLines(fork)
	want := changes{
		"keep.go":          {2: true, 3: true},          // staged
		"edit.go":          {3: true, 4: true, 5: true}, // committed, then edited unstaged
		"new/untracked.go": {1: true, 2: true, 3: true}, // untracked: wholly added
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("changedLines = %v, %v\nwant %v", got, err, want)
	}
	if _, err := e.changedLines("no-such-ref"); err == nil {
		t.Error("changedLines(no-such-ref): want an error")
	}
}

func TestDefaultBranchOriginNamesNone(t *testing.T) {
	e, _ := tree(t, nil, func(_ string, args []string) (string, error) {
		if args[0] == "symbolic-ref" {
			return "", errors.New("exit status 1")
		}
		return "abc\tHEAD\n", nil // ls-remote without a symref line
	})
	if _, err := e.defaultBranch(); err == nil || !strings.Contains(err.Error(), "origin named no default branch") {
		t.Errorf("defaultBranch: %v", err)
	}
}
