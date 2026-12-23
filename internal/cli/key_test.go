package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hosts"
)

// keyHostsTOML runs codex on this host, devbox, and declares codex-openai
// for it.
const keyHostsTOML = `default_harness = "codex"
gb_per_session = 8
reserve_gb = 8

[harness.codex]
max_sessions = 1
launch = "{bin} -m {model}"
tiers.deep     = { model = "g", effort = "high" }
tiers.standard = { model = "g", effort = "high" }
tiers.light    = { model = "g", effort = "low" }

[host.devbox]
address = "me@devbox"
harnesses = ["codex"]
ram_gb = 16
bin = { codex = "~/bin/codex" }

[api_keys.codex-openai]
hosts = ["devbox"]
harnesses = ["codex"]
`

// keyCodex is a codex whose login stores stdin as an API key login, unless
// fail-login is in its log folder, and which logs its argv and environment
// there.
const keyCodex = `#!/bin/sh
log=LOGDIR
printf '%s\n' "$*" >> "$log/argv"
env >> "$log/env"
case "$1 $2" in
"login --with-api-key")
  key=$(cat)
  if [ -e "$log/fail-login" ]; then exit 1; fi
  umask 077
  printf '{"auth_mode":"apikey","OPENAI_API_KEY":"%s"}' "$key" > "$CODEX_HOME/auth.json"
  echo "API key saved."
  ;;
"login status")
  grep -q apikey "$CODEX_HOME/auth.json" && echo "API key configured - sk-***"
  ;;
esac
`

// keyHome is a home on devbox with a fake codex, and its log folder.
func keyHome(t *testing.T) (home, log string) {
	t.Helper()
	home, log = t.TempDir(), t.TempDir()
	dir := hosts.ConfigDir(home)
	for path, data := range map[string]string{
		filepath.Join(dir, "hosts.toml"): keyHostsTOML,
		filepath.Join(dir, "host"):       "devbox\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeExec(t, filepath.Join(home, "bin/codex"), strings.Replace(keyCodex, "LOGDIR", "'"+log+"'", 1))
	return home, log
}

// runKey runs engine key args with stdin, and returns the exit code and
// what it printed.
func runKey(home, stdin string, args ...string) (int, string) {
	var out, errs bytes.Buffer
	code := Run(append([]string{"key"}, args...), Env{Home: home, In: strings.NewReader(stdin), Out: &out, Err: &errs})
	return code, out.String() + errs.String()
}

func TestKeyProvisionStoresTheLoginPrivately(t *testing.T) {
	t.Parallel()
	home, log := keyHome(t)
	code, printed := runKey(home, "sk-cli-secret", "provision", "codex-openai", "--stdin")
	keyHome := filepath.Join(home, ".local/share/engine/codex-keys/codex-openai")
	if code != 0 || printed != "codex-openai (codex): enrolled the login in "+keyHome+"\n" {
		t.Fatalf("exit %d: %q", code, printed)
	}
	for path, want := range map[string]fs.FileMode{
		filepath.Dir(keyHome):               0o700,
		keyHome:                             0o700,
		filepath.Join(keyHome, "auth.json"): 0o600,
	} {
		if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, want mode %04o", path, info, want)
		}
	}
	argv, _ := os.ReadFile(filepath.Join(log, "argv"))
	env, _ := os.ReadFile(filepath.Join(log, "env"))
	if strings.Contains(string(argv)+string(env), "sk-cli-secret") {
		t.Error("the key reached codex's argv or environment")
	}
	checkKeyOnlyIn(t, home, filepath.Join(keyHome, "auth.json"), "sk-cli-secret")
	if code, printed := runKey(home, "", "status"); code != 0 || printed != "codex-openai (codex): ready\n" {
		t.Errorf("status: exit %d: %q", code, printed)
	}
}

// checkKeyOnlyIn fails when a file under root other than login holds key.
func checkKeyOnlyIn(t *testing.T, root, login, key string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == login {
			return err
		}
		if data, _ := os.ReadFile(path); bytes.Contains(data, []byte(key)) {
			t.Errorf("%s holds the key", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestKeyRotationThatFailsKeepsTheLogin(t *testing.T) {
	t.Parallel()
	home, log := keyHome(t)
	if code, printed := runKey(home, "sk-first", "provision", "codex-openai", "--stdin"); code != 0 {
		t.Fatalf("exit %d: %q", code, printed)
	}
	auth := filepath.Join(home, ".local/share/engine/codex-keys/codex-openai/auth.json")
	before, _ := os.ReadFile(auth)
	if err := os.WriteFile(filepath.Join(log, "fail-login"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	code, printed := runKey(home, "sk-second", "provision", "codex-openai", "--stdin")
	want := "engine key provision: codex-openai (codex): codex login --with-api-key: exit status 1; the login already there is unchanged\n"
	if code != 1 || printed != want {
		t.Errorf("exit %d: %q, want %q", code, printed, want)
	}
	if after, _ := os.ReadFile(auth); !bytes.Equal(before, after) {
		t.Errorf("login changed to %q", after)
	}
	if err := os.Remove(filepath.Join(log, "fail-login")); err != nil {
		t.Fatal(err)
	}
	if code, printed := runKey(home, "sk-second", "provision", "codex-openai", "--stdin"); code != 0 || !strings.Contains(printed, "rotated") {
		t.Errorf("rotate: exit %d: %q", code, printed)
	}
	if after, _ := os.ReadFile(auth); !bytes.Contains(after, []byte("sk-second")) {
		t.Errorf("login not rotated: %q", after)
	}
	stages, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(auth)), ".*stage*"))
	if len(stages) != 0 {
		t.Errorf("stages left: %v", stages)
	}
}

func TestKeyRefusesAnUndeclaredKey(t *testing.T) {
	t.Parallel()
	home, log := keyHome(t)
	code, printed := runKey(home, "sk-x", "provision", "other", "--stdin")
	if code != 1 || printed != "engine key provision: api key \"other\" is not declared under [api_keys] in hosts.toml\n" {
		t.Errorf("exit %d: %q", code, printed)
	}
	if _, err := os.Stat(filepath.Join(log, "argv")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused key ran codex")
	}
	if code, printed := runKey(home, "", "provision"); code != 2 || !strings.Contains(printed, "usage: engine key") {
		t.Errorf("usage: exit %d: %q", code, printed)
	}
}
