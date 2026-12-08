package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// A keyed session runs embedded in its key's home: CODEX_HOME is the key
// home, whose auth.json is the only login it reads. Its profile there fixes
// the file login, the API key login method and the built-in provider, and
// runs the session's commands under a permissions profile that denies every
// login file under KeysDir, rotation stages included. Codex's sandbox can
// hide no narrower: on Linux a folder it denies stays denied below, so the
// whole key home would hide engine's plugin, whose skills the session reads.
//
// A --sandbox mode on the command line overrides a permissions profile (as
// of Codex 0.169.0), so Line lifts a workspace-write one off the launch line:
// the profile keeps that mode, with network access and the clone writable,
// as the line's flags give an unkeyed session. No command may leave the
// sandbox, even with auto-review's approval, so the profile sets a granular
// approval policy that refuses every escalation, Line lifts the line's
// approval policy, and what the session writes is narrow (keytree.go). Its
// network goes through Codex's proxy, which reaches any host but no local
// socket or loopback port: the tmux server, outside the sandbox, could
// otherwise read the login for it. Isolated proves, before the window
// opens, that a command in the session's sandbox cannot read the login and
// that the proxy is on.

// keyPermissions names the profile's permissions profile.
const keyPermissions = "engine"

// keyLimit bounds Isolated's commands, which only read.
const keyLimit = time.Minute

// hiddenMarker is what the isolation probe prints when the login stayed
// unreadable.
const hiddenMarker = "engine-key-hidden"

// keyEnvScrub unsets every OPENAI_ and CODEX_ variable the window inherits,
// whatever its name: a key, an endpoint, a login or a home other than the
// key's.
const keyEnvScrub = `unset $(env | sed -n -e 's/^\(OPENAI_[A-Za-z0-9_]*\)=.*/\1/p' -e 's/^\(CODEX_[A-Za-z0-9_]*\)=.*/\1/p') && `

// KeySession is the launch of the session called name on the key called
// key. Its profile is named as an unkeyed session's, in the key home.
func (a Adapter) KeySession(name, key string) harness.KeyLauncher {
	return keyLauncher{launcher: launcher{Adapter: a, profile: Profile(name)}, key: key}
}

type keyLauncher struct {
	launcher
	key string
}

func (l keyLauncher) keyHome() string { return l.KeyHome(l.key) }

// Join answers no: a keyed session runs embedded.
func (keyLauncher) Join(string, string) (bool, string) { return false, "" }

// Trust writes the session's profile in the key home, for the worktree dir
// of clone (keytree.go).
func (l keyLauncher) Trust(dir, clone string, _ bool) error {
	t, err := session.ReadTree(dir, clone)
	if err == nil {
		var caches []string
		if caches, err = l.keyCaches(); err == nil {
			err = writeKeyProfile(l.keyHome(), l.profile, t, l.keysDir(), caches)
		}
	}
	if err != nil {
		return fmt.Errorf("trust %s for Codex on api key %q: %w", dir, l.key, err)
	}
	return nil
}

// Env drops what the window inherits for OpenAI and Codex, then points
// Codex at the key home and Go at the key's own caches.
func (l keyLauncher) Env(bool) string {
	base := filepath.Join(l.env.Home, filepath.FromSlash(KeyCachesDir), l.key)
	return keyEnvScrub + "export CODEX_HOME=" + hosts.ShellWord(l.keyHome()) + " GOCACHE=" + hosts.ShellWord(filepath.Join(base, "go-build")) +
		" GOMODCACHE=" + hosts.ShellWord(filepath.Join(base, "go-mod")) + " && "
}

// Args select the session's profile in the key home, as an embedded
// session's do, without bypassing hook trust (keyhooks.go).
func (l keyLauncher) Args(s harness.Launch) string {
	return nudge(s) + " -p " + hosts.ShellWord(l.profile) + " -- " + hosts.ShellWord(s.Kickoff)
}

// Line lifts a workspace-write sandbox mode off line, and refuses what would
// undo the key home's settings.
func (keyLauncher) Line(line string) (string, error) { return keyLine(line) }

// Isolated checks that engine's plugin is in the key home, that engine's
// hooks are the only ones the session would run, and trusts them; then it
// runs the probe in the session's sandbox, under the line's -c settings.
func (l keyLauncher) Isolated(ctx context.Context, bin, dir, line string) error {
	ctx, cancel := context.WithTimeout(ctx, keyLimit)
	defer cancel()
	home := l.keyHome()
	out, err := keyRun{bin, home, dir, nil}.run(ctx, "plugin", "list", "--json")
	if err != nil {
		return fmt.Errorf("codex plugin list in %s: %w", home, ranErr(ctx, err))
	}
	if _, ok := installedCodexPlugin(out); !ok {
		return fmt.Errorf("engine's Codex plugin is not installed in %s: rerun engine setup on this host", home)
	}
	if err := folderCodex(ctx, bin, dir); err != nil {
		return err
	}
	if err := l.trustEngineHooks(ctx, bin, dir); err != nil {
		return err
	}
	config, err := keyLineConfig(line)
	if err != nil {
		return err
	}
	login := filepath.Join(home, l.KeyFile())
	out, err = keyRun{bin, home, dir, nil}.run(ctx, probeArgs(l.profile, config, login)...)
	return isolation(ctx, login, out, err)
}

// probeArgs run, in the sandbox of profile under the line's config, a
// command that exits 9 if it can read login, 8 if Codex's network proxy is
// off, and otherwise prints hiddenMarker.
func probeArgs(profile string, config []string, login string) []string {
	args := []string{"sandbox", "-p", profile}
	for _, c := range config {
		args = append(args, "-c", c)
	}
	return append(args, "--", "/bin/sh", "-c",
		`cat "$1" >/dev/null 2>&1 && exit 9; [ "$CODEX_NETWORK_PROXY_ACTIVE" = 1 ] || exit 8; echo `+hiddenMarker, "sh", login)
}

// isolation reads the probe's end: the marker alone shows the sandbox ran
// the command and the read failed.
func isolation(ctx context.Context, login, out string, err error) error {
	var exit interface{ ExitCode() int }
	switch {
	case err == nil && strings.Contains(out, hiddenMarker):
		return nil
	case err != nil && ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 9:
		return fmt.Errorf("the sandbox let a session command read %s: this Codex cannot hide the key on this host", login)
	case err != nil && ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 8:
		return errors.New("this Codex runs the session's commands without its network proxy, which keeps them off the host's local sockets")
	case err != nil:
		return fmt.Errorf("could not show that Codex's sandbox hides %s: codex sandbox: %w", login, ranErr(ctx, err))
	}
	return fmt.Errorf("could not show that Codex's sandbox hides %s: codex sandbox did not run the probe", login)
}

// keysDir holds every key home.
func (l keyLauncher) keysDir() string { return filepath.Dir(l.keyHome()) }

// keyApproval lets no command of a keyed session leave its sandbox or widen
// it: Codex rejects the request, and auto-review still decides the rest.
const keyApproval = "approval_policy = { granular = { sandbox_approval = false, rules = false, skill_approval = false, " +
	"request_permissions = false, mcp_elicitations = true } }"

// writeKeyProfile writes a keyed session's profile in codexHome: it trusts
// the worktree as WriteProfile does, fixes the login, and runs the
// session's commands, which may never leave it, in a sandbox with network
// access under t's rules, with the key's caches writable.
func writeKeyProfile(codexHome, profile string, t session.TreeLayout, keys string, caches []string) error {
	var b strings.Builder
	b.WriteString("# engine's profile for one session on an API key: it trusts the session's\n")
	b.WriteString("# folder, keeps the login in this home and hides it from the session's commands.\n")
	b.WriteString("# engine host release deletes it.\n\n")
	b.WriteString(fileStore + "\nforced_login_method = \"api\"\nmodel_provider = \"openai\"\n")
	fmt.Fprintf(&b, "default_permissions = %s\n%s\n", TOMLString(keyPermissions), keyApproval)
	writeTrust(&b, t.Dir)
	fmt.Fprintf(&b, "\n[permissions.%s]\nextends = \":workspace\"\n", keyPermissions)
	fmt.Fprintf(&b, "\n[permissions.%s.network]\nenabled = true\n", keyPermissions)
	fmt.Fprintf(&b, "\n[permissions.%s.network.domains]\n\"*\" = \"allow\"\n", keyPermissions)
	fmt.Fprintf(&b, "\n[permissions.%s.filesystem]\n%s", keyPermissions, treeRules(t, keys, caches))
	b.WriteString("\n[features]\nnetwork_proxy = true\n")
	return writeProfileFile(codexHome, profile, b.String())
}

// releaseKeyProfiles deletes the session's profile from every key home,
// never anything else there.
func (l launcher) releaseKeyProfiles() error {
	if l.env.Home == "" {
		return nil
	}
	dirs, err := os.ReadDir(filepath.Join(l.env.Home, filepath.FromSlash(KeysDir)))
	if err != nil {
		return nil // no key homes
	}
	var errs []error
	for _, d := range dirs {
		if d.IsDir() && !strings.HasPrefix(d.Name(), ".") {
			_, err := RemoveProfile(filepath.Join(l.env.Home, filepath.FromSlash(KeysDir), d.Name()), l.profile)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

var _ harness.KeyLauncher = keyLauncher{}
