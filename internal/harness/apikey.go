package harness

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/dinoderek/engine/internal/hosts"
)

// APIKeyed is an adapter that can run a session on a named API key, declared
// under hosts.toml's [api_keys], instead of the harness's usual sign-in. An
// adapter without it runs no keyed session.
//
// Each key lives on each host in its own key home: a directory the harness
// reads as its config location, holding the harness's own file-backed login.
// The core (engine key) checks the files' modes and swaps a rotated login
// in; the adapter writes, reads and tries the login. No method puts the key
// in a process argument or environment, and no error holds its bytes.
type APIKeyed interface {
	// RunsOnAPIKey reports whether the adapter can run a session on a named
	// API key. The other methods are used only when it does.
	RunsOnAPIKey() bool
	// KeyHome is the absolute key home of the key called name on this host.
	// Its parent holds every key home of the harness, and their rotation
	// stages, and nothing else.
	KeyHome(name string) string
	// KeyFile is the login file's name in a key home.
	KeyFile() string
	// EnrollKey runs the harness binary bin's own login in the directory
	// dir, as its config location, reading the key from key, and leaves the
	// login in dir's KeyFile.
	EnrollKey(ctx context.Context, bin, dir string, key io.Reader) error
	// KeyReady reads the login in dir without the network: nil when a
	// session could start on it, else why not.
	KeyReady(ctx context.Context, bin, dir string) error
	// SmokeKey makes one minimal real request on the login in dir: nil when
	// the API accepted it, else a reason that holds none of the harness's
	// own output.
	SmokeKey(ctx context.Context, bin, dir string) error
	// KeySession is the launch of the session called name on the key called
	// key, whose login is ready.
	KeySession(name, key string) KeyLauncher
}

// KeyLauncher is the launch of one session on a named API key. It runs the
// harness in the key's home, on its stored login alone: its Env drops every
// inherited key, endpoint and login setting, and no key reaches the window's
// environment or arguments. Its Join answers no: a keyed session never joins
// the remote-control daemon. Its Release, like any launcher's, deletes only
// the session's own files, never a login.
type KeyLauncher interface {
	Launcher
	// Line is the expanded launch line the session runs: line, less what
	// the key home's own settings replace, or an error when line asks for
	// what a keyed session cannot have.
	Line(line string) (string, error)
	// Isolated runs after Trust, through the harness binary bin, in the
	// session's folder dir, for the line Line returned: nil once the
	// harness has shown that the session's commands and hooks cannot read
	// the login and that the key home holds what the session needs, else
	// why not. It neither prints nor keeps the key.
	Isolated(ctx context.Context, bin, dir, line string) error
	// Contain is cmd as engine runs it for its own work in the session's
	// worktree dir of clone, through the harness binary bin: where it can
	// read no login and write no more than the session can. done deletes
	// what Contain wrote for it.
	Contain(bin, dir, clone string, cmd []string) (argv []string, done func(), err error)
}

// Keyed returns the adapter called name, in set, when it can run a session
// on a named API key.
func Keyed(set Adapters, name string) (APIKeyed, bool) {
	if set == nil || name == "" {
		return nil, false
	}
	a, ok := set.Get(name)
	if !ok {
		return nil, false
	}
	k, ok := a.(APIKeyed)
	if !ok || !k.RunsOnAPIKey() {
		return nil, false
	}
	return k, true
}

// RunsOnAPIKey reports whether the adapter called name, in set, can run a
// session on a named API key.
func RunsOnAPIKey(set Adapters, name string) bool {
	_, ok := Keyed(set, name)
	return ok
}

// CheckAPIKeys refuses a config whose [api_keys] declaration lists a harness
// whose adapter cannot run on a named API key. Keys are checked in name
// order, so the error is the same every time.
func CheckAPIKeys(cfg *hosts.Config, set Adapters) error {
	for _, name := range slices.Sorted(maps.Keys(cfg.APIKeys)) {
		for _, h := range cfg.APIKeys[name].Harnesses {
			if !RunsOnAPIKey(set, h) {
				return fmt.Errorf("hosts.toml: api_keys.%s: harness %q cannot run on a named API key", name, h)
			}
		}
	}
	return nil
}

// CheckAPIKey checks a task's selection of the key called name for its
// harness against the config and the adapters: the declaration's checks
// (hosts.Config.CheckAPIKey), then the harness's support for named keys.
// Task creation and edits run it.
func CheckAPIKey(cfg *hosts.Config, set Adapters, name, harness string) error {
	if err := cfg.CheckAPIKey(name, harness); err != nil {
		return err
	}
	if !RunsOnAPIKey(set, harness) {
		return fmt.Errorf("api key %q: harness %q cannot run on a named API key", name, harness)
	}
	return nil
}
