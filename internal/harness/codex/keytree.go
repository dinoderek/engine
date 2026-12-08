package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// What a keyed session may write is narrow, because engine later runs git in
// the clone outside any sandbox, and git runs what its config and hooks
// name. So the clone and the folder of its worktrees are read-only, and the
// session writes only its worktree (not the .git file that names its git
// folder), its git folder (not the files there that point it at the clone,
// nor its config), the git data a commit and a push write (objects, refs,
// logs), and its key's own Go caches. Engine's own git commands in the
// worktree run under the same rules (Contain). The rules are explicit
// read-only entries, which hold under a folder the workspace otherwise makes
// writable, such as the temporary folder. Some Codex versions on macOS let
// the session delete a read-only file in a folder it writes, such as its
// .git file, so engine checks the layout (session.ReadTree) before it runs
// git there outside the sandbox.

// KeyCachesDir holds, per key, the Go caches of sessions on it, relative to
// the home directory: theirs alone, so nothing they write reaches a build
// outside their sandbox.
const KeyCachesDir = ".local/share/engine/codex-key-caches"

// treeRules are the profile's filesystem entries for a session, or engine's
// command, in t: writable lists what else it writes, and every login under
// keys stays hidden.
func treeRules(t session.TreeLayout, keys string, writable []string) string {
	var b strings.Builder
	entry := func(path, access string) { fmt.Fprintf(&b, "%s = %q\n", TOMLString(path), access) }
	entry(t.Clone, "read")
	entry(filepath.Dir(t.Dir), "read")
	for _, o := range t.Others {
		entry(o, "read")
	}
	entry(t.Dir, "write")
	entry(filepath.Join(t.Dir, ".git"), "read")
	for _, d := range []string{"objects", "refs", "logs"} {
		entry(filepath.Join(t.Clone, ".git", d), "write")
	}
	entry(t.GitDir, "write")
	for _, f := range []string{"commondir", "gitdir", "config", "config.worktree"} {
		entry(filepath.Join(t.GitDir, f), "read")
	}
	for _, w := range writable {
		entry(w, "write")
	}
	entry(filepath.Join(keys, "**", keyFile), "none")
	return b.String()
}

// keyCaches are the key's GOCACHE and GOMODCACHE, made private when missing.
func (l keyLauncher) keyCaches() ([]string, error) {
	if l.env.Home == "" {
		return nil, errors.New("no home directory for the key's Go caches")
	}
	base := filepath.Join(l.env.Home, filepath.FromSlash(KeyCachesDir), l.key)
	caches := []string{filepath.Join(base, "go-build"), filepath.Join(base, "go-mod")}
	for _, c := range caches {
		if err := os.MkdirAll(c, 0o700); err != nil {
			return nil, err
		}
	}
	return caches, nil
}

// opsProfile names the profile Contain writes for engine's own command.
func opsProfile(name string) string { return "engine-ops-" + name }

// Contain is cmd run in the session's sandbox, for engine's own command that
// reads the worktree dir of clone: with no inherited OpenAI or Codex
// variable, in the key home, under the session's filesystem rules; done
// deletes the profile it wrote.
func (l keyLauncher) Contain(bin, dir, clone string, cmd []string) ([]string, func(), error) {
	t, err := session.ReadTree(dir, clone)
	if err != nil {
		return nil, nil, err
	}
	name := opsProfile(strings.TrimPrefix(l.profile, "engine-"))
	var b strings.Builder
	b.WriteString("# engine's profile for its own command in a session's worktree on an API key.\n")
	fmt.Fprintf(&b, "default_permissions = %s\n%s\n", TOMLString(keyPermissions), keyApproval)
	fmt.Fprintf(&b, "\n[permissions.%s]\nextends = \":workspace\"\n", keyPermissions)
	fmt.Fprintf(&b, "\n[permissions.%s.filesystem]\n%s", keyPermissions, treeRules(t, l.keysDir(), nil))
	if err := writeProfileFile(l.keyHome(), name, b.String()); err != nil {
		return nil, nil, err
	}
	argv := []string{"env"}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "OPENAI_") || strings.HasPrefix(k, "CODEX_") {
			argv = append(argv, "-u", k)
		}
	}
	argv = append(argv, "CODEX_HOME="+l.keyHome(), bin, "sandbox", "-p", name, "--")
	done := func() { _, _ = RemoveProfile(l.keyHome(), name) }
	return append(argv, cmd...), done, nil
}
