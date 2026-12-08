package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// A keyed session runs embedded in its key's home: CODEX_HOME is the key
// home, whose auth.json is the only login it reads, and its window drops
// every inherited OpenAI and Codex variable, so no other key, endpoint or
// home can route it. Its profile there trusts the session's folder as an
// unkeyed session's does, and fixes the file login, the API key login
// method and the built-in provider. Everything else is an unkeyed embedded
// session's: the launch line, its sandbox and approvals, and the hooks of
// engine's plugin, which setup installs in every key home.

// keyEnvScrub unsets every OPENAI_ and CODEX_ variable the window inherits,
// whatever its name: a key, an endpoint, a login or a home other than the
// key's.
const keyEnvScrub = `unset $(env | sed -n -e 's/^\(OPENAI_[A-Za-z0-9_]*\)=.*/\1/p' -e 's/^\(CODEX_[A-Za-z0-9_]*\)=.*/\1/p') && `

// KeySession is the launch of the session called name on the key called
// key. Its profile is named as an unkeyed session's, in the key home.
func (a Adapter) KeySession(name, key string) harness.Launcher {
	return keyLauncher{launcher: launcher{Adapter: a, profile: Profile(name)}, key: key}
}

type keyLauncher struct {
	launcher
	key string
}

func (l keyLauncher) keyHome() string { return l.KeyHome(l.key) }

// Join answers no: a keyed session runs embedded.
func (keyLauncher) Join(string, string) (bool, string) { return false, "" }

// Trust writes the session's profile in the key home.
func (l keyLauncher) Trust(dir, clone string, _ bool) error {
	if err := writeKeyProfile(l.keyHome(), l.profile, dir, clone); err != nil {
		return fmt.Errorf("trust %s for Codex on api key %q: %w", dir, l.key, err)
	}
	return nil
}

// Env drops what the window inherits for OpenAI and Codex, then points
// Codex at the key home.
func (l keyLauncher) Env(bool) string {
	return keyEnvScrub + "export CODEX_HOME=" + hosts.ShellWord(l.keyHome()) + " && "
}

// Args are an embedded session's: a keyed session never joins.
func (l keyLauncher) Args(s harness.Launch) string {
	s.Joined = false
	return l.launcher.Args(s)
}

// writeKeyProfile writes a keyed session's profile in codexHome: an
// unkeyed session's (WriteProfile), with the login fixed to the home's own
// file and the built-in provider.
func writeKeyProfile(codexHome, profile, dir, clone string) error {
	var b strings.Builder
	b.WriteString("# engine's profile for one session on an API key: it trusts the session's\n")
	b.WriteString("# folder and keeps the login in this home. engine host release deletes it.\n\n")
	b.WriteString(fileStore + "\nforced_login_method = \"api\"\nmodel_provider = \"openai\"\n")
	writeTrust(&b, dir)
	fmt.Fprintf(&b, "\n[sandbox_workspace_write]\nwritable_roots = [%s]\n", TOMLString(clone))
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

var _ harness.Launcher = keyLauncher{}
