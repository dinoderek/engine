package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
)

// fakeKeyCodex is a codex that logs its arguments, environment and stdin
// under log, and acts as `codex login --with-api-key`, `codex login status`
// and `codex exec` do with a file store. A file named fail-login or
// exec.out (printed, exiting with exec.code) beside it changes its answer.
const fakeKeyCodex = `#!/bin/sh
dir=$(dirname "$0")
log="$dir/log"
printf '%s\n' "$*" >> "$log/argv"
env >> "$log/env"
case "$1 $2" in
"login --with-api-key")
  key=$(cat)
  printf '%s' "$key" > "$log/stdin"
  if [ -e "$dir/fail-login" ]; then echo "refused $key"; exit 1; fi
  umask 077
  printf '{"auth_mode":"apikey","OPENAI_API_KEY":"%s"}' "$key" > "$CODEX_HOME/auth.json"
  echo "API key saved."
  ;;
"login status")
  if grep -q '"auth_mode":"apikey"' "$CODEX_HOME/auth.json" 2>/dev/null; then echo "API key configured - sk-***"; exit 0; fi
  if [ -e "$CODEX_HOME/auth.json" ]; then echo "Logged in using ChatGPT"; exit 0; fi
  echo "Not logged in"; exit 1
  ;;
exec*)
  pwd > "$log/pwd"
  cat "$dir/exec.out" 2>/dev/null
  exit "$(cat "$dir/exec.code" 2>/dev/null || echo 0)"
  ;;
esac
`

// keyBin writes the fake codex and returns it.
func keyBin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "log"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "codex")
	if err := writeExec(bin, []byte(fakeKeyCodex), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func logged(t *testing.T, bin, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(bin), "log", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func keyAdapter(home string) harness.APIKeyed { return New(harness.Env{Home: home}, Options{}) }

func TestKeyHomeIsPerKey(t *testing.T) {
	t.Parallel()
	a := keyAdapter("/home/u")
	if got := a.KeyHome("codex-openai"); got != "/home/u/.local/share/engine/codex-keys/codex-openai" {
		t.Errorf("KeyHome = %q", got)
	}
	if a.KeyFile() != "auth.json" || !a.RunsOnAPIKey() {
		t.Error("the login is auth.json, and Codex runs on a key")
	}
}

// Serial: it sets the host's own key variables.
func TestEnrollKeyPassesTheKeyOnStdinOnly(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "host-own-key")
	t.Setenv("OPENAI_BASE_URL", "http://elsewhere.invalid")
	t.Setenv("CODEX_HOME", "/operator/codex")
	bin, home := keyBin(t), t.TempDir()
	a := keyAdapter(t.TempDir())
	if err := a.EnrollKey(context.Background(), bin, home, strings.NewReader("sk-enrolled")); err != nil {
		t.Fatal(err)
	}
	if got := logged(t, bin, "stdin"); got != "sk-enrolled" {
		t.Errorf("stdin %q", got)
	}
	argv, env := logged(t, bin, "argv"), logged(t, bin, "env")
	if argv != "login --with-api-key -c "+fileStore+"\n" {
		t.Errorf("argv %q", argv)
	}
	for _, leak := range []string{"sk-enrolled", "host-own-key", "elsewhere.invalid", "/operator/codex"} {
		if strings.Contains(argv+env, leak) {
			t.Errorf("argv or environment holds %q", leak)
		}
	}
	if !strings.Contains(env, "CODEX_HOME="+home+"\n") {
		t.Errorf("CODEX_HOME is not the key home:\n%s", env)
	}
	if err := a.KeyReady(context.Background(), bin, home); err != nil {
		t.Errorf("enrolled home not ready: %v", err)
	}
}

func TestEnrollKeyFailureHoldsNoKey(t *testing.T) {
	t.Parallel()
	bin, home := keyBin(t), t.TempDir()
	if err := os.WriteFile(filepath.Join(filepath.Dir(bin), "fail-login"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := keyAdapter(t.TempDir()).EnrollKey(context.Background(), bin, home, strings.NewReader("sk-refused"))
	if err == nil || err.Error() != "codex login --with-api-key: exit status 1" {
		t.Errorf("err %v", err)
	}
	err = keyAdapter(t.TempDir()).EnrollKey(context.Background(), filepath.Join(home, "absent"), home, strings.NewReader("sk-x"))
	if err == nil || strings.Contains(err.Error(), "sk-x") {
		t.Errorf("no binary: %v", err)
	}
}

func TestEnrollKeyNeedsTheSavedLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := writeExec(bin, []byte("#!/bin/sh\ncat >/dev/null\necho ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := keyAdapter(dir).EnrollKey(context.Background(), bin, dir, strings.NewReader("k"))
	if err == nil || err.Error() != "codex login --with-api-key did not say it saved the key" {
		t.Errorf("err %v", err)
	}
}

func TestKeyReadyReadsTheLoginLocally(t *testing.T) {
	t.Parallel()
	bin := keyBin(t)
	cases := map[string]struct{ auth, want string }{
		"missing":   {"", "no such file or directory"},
		"not json":  {"{", "is not a Codex login"},
		"chatgpt":   {`{"auth_mode":"chatgpt","tokens":{}}`, "is not an API key login"},
		"no key":    {`{"auth_mode":"apikey"}`, "holds no API key"},
		"status no": {`{"OPENAI_API_KEY":"sk-x"}`, "codex login status does not report an API key login"},
		"good":      {`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-x"}`, ""},
	}
	for name, c := range cases {
		home := t.TempDir()
		if c.auth != "" {
			if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(c.auth), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := keyAdapter(t.TempDir()).KeyReady(context.Background(), bin, home)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", name, err, c.want)
		case err != nil && strings.Contains(err.Error(), "sk-x"):
			t.Errorf("%s: the reason holds the key: %v", name, err)
		}
	}
	if strings.Contains(logged(t, bin, "argv"), "exec") {
		t.Error("the local read made a request")
	}
}

func TestKeyReadyWhenStatusFails(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "codex")
	if err := writeExec(bin, []byte("#!/bin/sh\necho 'Not logged in sk-x'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := keyAdapter(home).KeyReady(context.Background(), bin, home)
	if err == nil || err.Error() != "codex login status: exit status 1" {
		t.Errorf("err %v", err)
	}
}

// Serial: it sets TMPDIR.
func TestSmokeKeyMapsItsEnd(t *testing.T) {
	cases := map[string]struct {
		out, code, want string
	}{
		"passed":  {"ok", "0", ""},
		"auth":    {"ERROR: unexpected status 401 Unauthorized: Incorrect API key provided: sk-proj-*****cret", "1", "the API refused the key: it is wrong, revoked or not allowed this model"},
		"quota":   {"ERROR: unexpected status 429 Too Many Requests: insufficient_quota sk-secret", "1", "the API accepted the key but refused the request: quota or rate limit"},
		"network": {"ERROR: stream disconnected: error sending request for url (https://api.openai.com/v1/responses) sk-secret", "1", "could not reach the API: a network failure"},
		"unknown": {"panic: sk-secret", "101", "codex exec failed (exit status 101) for a reason the smoke does not recognise"},
	}
	t.Setenv("TMPDIR", t.TempDir())
	for name, c := range cases {
		bin, home := keyBin(t), t.TempDir()
		dir := filepath.Dir(bin)
		for file, data := range map[string]string{"exec.out": c.out, "exec.code": c.code} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := keyAdapter(t.TempDir()).SmokeKey(context.Background(), bin, home)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || err.Error() != c.want):
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		argv := logged(t, bin, "argv")
		if !strings.HasPrefix(argv, "exec --skip-git-repo-check --ephemeral --sandbox read-only ") || !strings.Contains(argv, smokePrompt) {
			t.Errorf("%s: argv %q", name, argv)
		}
		if pwd := strings.TrimSpace(logged(t, bin, "pwd")); pwd == home || strings.HasPrefix(pwd, home+"/") {
			t.Errorf("%s: the smoke ran in the key home", name)
		} else if _, err := os.Stat(pwd); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the smoke's folder %s is left: %v", name, pwd, err)
		}
	}
}

func TestSmokeKeyOutOfTime(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := keyAdapter(t.TempDir()).SmokeKey(ctx, keyBin(t), t.TempDir())
	if err == nil || err.Error() != "the request did not finish in time" {
		t.Errorf("err %v", err)
	}
}

func TestKeyEnvDropsOpenAIAndCodexVariables(t *testing.T) {
	t.Parallel()
	got := keyEnv([]string{"PATH=/bin", "OPENAI_API_KEY=k", "CODEX_HOME=/h", "CODEX_API_KEY=k", "HOME=/u", "MY_OPENAI_API_KEY=x"})
	if strings.Join(got, " ") != "PATH=/bin HOME=/u MY_OPENAI_API_KEY=x" {
		t.Errorf("keyEnv = %v", got)
	}
}
