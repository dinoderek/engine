package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// A keyed session runs embedded in its key's home: CODEX_HOME is the key
// home, whose auth.json is the only login it reads, and its window drops
// every inherited OpenAI and Codex variable, so no other key, endpoint or
// home can route it. Its profile there trusts the session's folder as an
// unkeyed session's does. The arguments fix the file login, the API key login
// method and the built-in provider. Everything else is an unkeyed embedded
// session's: the launch line, its sandbox and approvals, and the hooks of
// engine's plugin, which setup installs in every key home.

// keyEnvScrub unsets every OPENAI_ and CODEX_ variable the window inherits,
// whatever its name: a key, an endpoint, a login or a home other than the
// key's.
const keyEnvScrub = `unset $(env | sed -n -e 's/^\(OPENAI_[A-Za-z0-9_]*\)=.*/\1/p' -e 's/^\(CODEX_[A-Za-z0-9_]*\)=.*/\1/p') && `

const openAIEndpoint = "https://api.openai.com/v1"

var otherRoute = regexp.MustCompile(`(?:^|[[:space:]'"])(--oss|--local-provider|--remote|--cloud)(?:$|[[:space:]'"=])`)

// CheckKeyLaunch rejects a local model provider, a remote daemon or a Cloud
// session. Other launch settings are the host's ordinary embedded settings.
func (Adapter) CheckKeyLaunch(line string) error {
	if match := otherRoute.FindStringSubmatch(line); match != nil {
		return fmt.Errorf("hosts.toml launch option %s cannot be used with a named API key", match[1])
	}
	return nil
}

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
	if err := WriteProfile(l.keyHome(), l.profile, dir, clone); err != nil {
		return fmt.Errorf("trust %s for Codex on api key %q: %w", dir, l.key, err)
	}
	return nil
}

// Env drops what the window inherits for OpenAI and Codex, then points
// Codex at the key home.
func (l keyLauncher) Env(bool) string {
	return keyEnvScrub + "export CODEX_HOME=" + hosts.ShellWord(l.keyHome()) + " && "
}

// Args are an embedded session's with auth overrides after the host's options.
func (l keyLauncher) Args(s harness.Launch) string {
	s.Joined = false
	return " -c " + hosts.ShellWord(fileStore) +
		" -c " + hosts.ShellWord(`forced_login_method="api"`) +
		" -c " + hosts.ShellWord(`model_provider="openai"`) +
		" -c " + hosts.ShellWord("openai_base_url="+TOMLString(openAIEndpoint)) +
		l.launcher.Args(s)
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
