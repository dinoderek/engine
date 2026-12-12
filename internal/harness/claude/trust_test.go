package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

func TestConfig(t *testing.T) {
	none := func(string) string { return "" }
	if got := Config(none, "/home/me"); got != "/home/me/.claude.json" {
		t.Errorf("default: %s", got)
	}
	dir := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": "/cfg"}[k] }
	if got := Config(dir, "/home/me"); got != "/cfg/.claude.json" {
		t.Errorf("CLAUDE_CONFIG_DIR: %s", got)
	}
}

func TestPluginDir(t *testing.T) {
	none := func(string) string { return "" }
	if got := PluginDir(none, "/home/me"); got != "/home/me/.claude/plugins/cache/engine" {
		t.Errorf("default: %s", got)
	}
	dir := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": "/cfg"}[k] }
	if got := PluginDir(dir, "/home/me"); got != "/cfg/plugins/cache/engine" {
		t.Errorf("CLAUDE_CONFIG_DIR: %s", got)
	}
}

// A renamed marketplace would point --add-dir at a missing directory, which
// Claude accepts silently, so the name is pinned to the marketplace file.
func TestMarketplaceMatchesItsFile(t *testing.T) {
	data, err := os.ReadFile("../../../.claude-plugin/marketplace.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Name string }
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != Marketplace {
		t.Errorf("marketplace.json names %q; claude.Marketplace is %q", m.Name, Marketplace)
	}
}

func trusted(t *testing.T, config, dir string) bool {
	t.Helper()
	var c struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(readFile(config)), &c); err != nil {
		t.Fatalf("%s: %v", config, err)
	}
	return c.Projects[dir].HasTrustDialogAccepted
}

func TestTrustFolderCreatesTheFile(t *testing.T) {
	config := filepath.Join(t.TempDir(), ".claude.json")
	dir := t.TempDir()
	if err := TrustFolder(config, dir); err != nil {
		t.Fatal(err)
	}
	if !trusted(t, config, dir) {
		t.Errorf("not trusted:\n%s", readFile(config))
	}
	if info, err := os.Stat(config); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("a new file is private: %v, %v", info.Mode(), err)
	}
}

func TestTrustFolderKeepsEverythingElse(t *testing.T) {
	config := filepath.Join(t.TempDir(), ".claude.json")
	dir := t.TempDir()
	orig := `{"numStartups": 12345678901234567890, "tip": "a <b> & c",
 "projects": {"/other": {"allowedTools": ["Bash"], "hasTrustDialogAccepted": true},
  "` + dir + `": {"allowedTools": [], "hasTrustDialogAccepted": false, "lastCost": 1.50}}}`
	// The file's mode is set apart from the write, which the umask masks.
	if err := os.WriteFile(config, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(config, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := TrustFolder(config, dir); err != nil {
		t.Fatal(err)
	}
	got := readFile(config)
	if !trusted(t, config, dir) || !trusted(t, config, "/other") {
		t.Errorf("trust:\n%s", got)
	}
	for _, want := range []string{"12345678901234567890", `"a <b> & c"`, `"lastCost": 1.50`, `"Bash"`} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %s:\n%s", want, got)
		}
	}
	if info, _ := os.Stat(config); info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640", info.Mode())
	}
	if leftovers, _ := filepath.Glob(config + ".engine-*"); len(leftovers) > 0 {
		t.Errorf("temp files left: %v", leftovers)
	}
}

func TestTrustFolderLeavesATrustedFolderAlone(t *testing.T) {
	config := filepath.Join(t.TempDir(), ".claude.json")
	// Resolved, so the folder has one path only (a macOS temp dir is a symlink).
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	orig := `{"projects":{"` + dir + `":{"hasTrustDialogAccepted":true}}}`
	if err := os.WriteFile(config, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1, 0)
	if err := os.Chtimes(config, old, old); err != nil {
		t.Fatal(err)
	}
	if err := TrustFolder(config, dir); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(config); readFile(config) != orig || !info.ModTime().Equal(old) {
		t.Errorf("rewrote a file that needed no change:\n%s", readFile(config))
	}
}

func TestTrustFolderAddsTheResolvedPath(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".claude.json")
	if err := TrustFolder(config, link); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(link)
	if !trusted(t, config, link) || !trusted(t, config, resolved) {
		t.Errorf("want both paths trusted:\n%s", readFile(config))
	}
}

func TestTrustFolderRefusesAStrangeFile(t *testing.T) {
	for name, content := range map[string]string{
		"not JSON":              "nope",
		"an array":              "[]",
		"null":                  "null",
		"projects not a map":    `{"projects": []}`,
		"project not an object": `{"projects": {"@DIR@": 3}}`,
	} {
		config := filepath.Join(t.TempDir(), ".claude.json")
		dir := t.TempDir()
		content = strings.ReplaceAll(content, "@DIR@", dir)
		if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := TrustFolder(config, dir); err == nil || !strings.Contains(err.Error(), "trust the folder by hand") {
			t.Errorf("%s: %v", name, err)
		}
		if readFile(config) != content {
			t.Errorf("%s: the file changed", name)
		}
	}
}

func TestTrustFolderUnreadable(t *testing.T) {
	config := filepath.Join(t.TempDir(), "dir")
	if err := os.Mkdir(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := TrustFolder(config, t.TempDir()); err == nil {
		t.Error("a directory is not a config file")
	}
}

func TestTrustFolderFollowsASymlinkedFile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "dotfiles", "claude.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".claude.json")
	if err := os.Symlink(target, config); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := TrustFolder(config, dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(config); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v, %v", info.Mode(), err)
	}
	if !trusted(t, target, dir) {
		t.Errorf("the target is not updated:\n%s", readFile(target))
	}
}

// editAttempts is how often session.EditFile tries before it gives up.
const editAttempts = 3

// writerFor is a stamp check that sees another writer change the file the
// first n times engine is about to rename it: it reads a missing file's
// stamp instead, which differs from any file's.
func writerFor(t *testing.T, n int) func(string) (session.Stamp, error) {
	other := filepath.Join(t.TempDir(), "missing")
	return func(path string) (session.Stamp, error) {
		if n > 0 {
			n--
			return session.FileStamp(other)
		}
		return session.FileStamp(path)
	}
}

func readFile(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func TestTrustFolderRetriesWhenTheFileChanges(t *testing.T) {
	config := filepath.Join(t.TempDir(), ".claude.json")
	dir := t.TempDir()
	if err := os.WriteFile(config, []byte(`{"a": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := trustFolder(config, []string{dir}, writerFor(t, editAttempts-1)); err != nil {
		t.Fatal(err)
	}
	if !trusted(t, config, dir) {
		t.Errorf("the last attempt should succeed:\n%s", readFile(config))
	}
}

func TestTrustFolderGivesUpOnABusyFile(t *testing.T) {
	config := filepath.Join(t.TempDir(), ".claude.json")
	dir := t.TempDir()
	orig := `{"a": 1}`
	if err := os.WriteFile(config, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	err := trustFolder(config, []string{dir}, writerFor(t, editAttempts))
	if err == nil || !strings.Contains(err.Error(), "kept changing") {
		t.Errorf("err = %v", err)
	}
	if readFile(config) != orig {
		t.Errorf("a busy file was overwritten:\n%s", readFile(config))
	}
	if leftovers, _ := filepath.Glob(config + ".engine-*"); len(leftovers) > 0 {
		t.Errorf("temp files left: %v", leftovers)
	}
}

// A session's trust covers its worktree, its clone, whose key Claude Code
// checks first for any of the clone's worktrees, and the plugin directory its
// launch adds, whose add-directory dialog would otherwise stop the session
// before it starts.
func TestLauncherTrustsTheWorktreeItsCloneAndThePluginDir(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "cfg")
	if err := os.Mkdir(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": cfg}[k] }
	dir, clone := t.TempDir(), t.TempDir()
	if err := New(harness.Env{Home: home, Getenv: getenv}).Session("r-7").Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	config := Config(getenv, home)
	for _, d := range []string{dir, clone, PluginDir(getenv, home)} {
		if !trusted(t, config, d) {
			t.Errorf("%s not trusted:\n%s", d, readFile(config))
		}
	}
}

// Spawns on one host trust their worktrees at the same time; every entry
// stays.
func TestConcurrentTrustKeepsEveryFolder(t *testing.T) {
	config := filepath.Join(t.TempDir(), ".claude.json")
	dirs := make([]string, 8)
	for i := range dirs {
		dirs[i] = t.TempDir()
	}
	var wg sync.WaitGroup
	for _, d := range dirs {
		wg.Go(func() {
			if err := TrustFolder(config, d); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, d := range dirs {
		if !trusted(t, config, d) {
			t.Errorf("%s lost:\n%s", d, readFile(config))
		}
	}
}
