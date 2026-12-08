package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

// A named API key's Codex home is its own CODEX_HOME, under KeysDir, whose
// auth.json is the file-backed login `codex login --with-api-key` writes
// there: the key reaches Codex on stdin alone. Every command run in a key
// home gets the file store on its command line, so Codex never reaches for
// the OS keyring, and none inherits an OPENAI_ or CODEX_ variable, so the
// host's own key, endpoint or home cannot stand in for the stored login.

var _ harness.APIKeyed = Adapter{}

// KeysDir holds the key homes, under the user's home: one directory per key,
// named after it.
const KeysDir = ".local/share/engine/codex-keys"

// fileStore keeps a key home's login in its auth.json.
const fileStore = `cli_auth_credentials_store="file"`

// smokePrompt is the smoke's one request.
const smokePrompt = "Reply with the single word ok."

// KeyHome is the key home of the key called name.
func (a Adapter) KeyHome(name string) string {
	return filepath.Join(a.env.Home, filepath.FromSlash(KeysDir), name)
}

// keyFile is Codex's file-backed login, in its home.
const keyFile = "auth.json"

// KeyFile is Codex's file-backed login.
func (Adapter) KeyFile() string { return keyFile }

// EnrollKey runs `codex login --with-api-key` in dir, with the key on stdin.
func (Adapter) EnrollKey(ctx context.Context, bin, dir string, key io.Reader) error {
	out, err := keyRun{bin, dir, dir, key}.run(ctx, "login", "--with-api-key", "-c", fileStore)
	if err != nil {
		return fmt.Errorf("codex login --with-api-key: %w", ranErr(ctx, err))
	}
	if !strings.Contains(out, "API key saved") {
		return errors.New("codex login --with-api-key did not say it saved the key")
	}
	return nil
}

// KeyReady reads dir's auth.json, then asks `codex login status`, which
// checks nothing over the network.
func (Adapter) KeyReady(ctx context.Context, bin, dir string) error {
	if err := readKeyLogin(filepath.Join(dir, keyFile)); err != nil {
		return err
	}
	out, err := keyRun{bin, dir, dir, nil}.run(ctx, "login", "status", "-c", fileStore)
	if err != nil {
		return fmt.Errorf("codex login status: %w", ranErr(ctx, err))
	}
	if !strings.Contains(out, "API key") {
		return errors.New("codex login status does not report an API key login")
	}
	return nil
}

// keyLogin is the part of auth.json the local read checks.
type keyLogin struct {
	Mode string `json:"auth_mode"`
	Key  string `json:"OPENAI_API_KEY"`
}

// readKeyLogin checks that path is an API key login, without saying what it
// holds.
func readKeyLogin(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var l keyLogin
	if json.Unmarshal(data, &l) != nil {
		return fmt.Errorf("%s is not a Codex login", path)
	}
	switch {
	case l.Mode != "" && l.Mode != "apikey":
		return fmt.Errorf("%s is a %s login, not an API key", path, l.Mode)
	case l.Key == "":
		return fmt.Errorf("%s holds no API key", path)
	}
	return nil
}

// SmokeKey runs one `codex exec` turn on dir's login, in an empty folder,
// read-only and never asking, and reads only what kind of failure its output
// reports.
func (Adapter) SmokeKey(ctx context.Context, bin, dir string) error {
	work, err := os.MkdirTemp("", "engine-key-smoke-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	out, err := keyRun{bin, dir, work, nil}.run(ctx, "exec", "--skip-git-repo-check", "--ephemeral",
		"--sandbox", "read-only", "-c", `approval_policy="never"`, "-c", fileStore, "-c", `forced_login_method="api"`, smokePrompt)
	return smokeReason(ctx, out, err)
}

// smokeReason maps a smoke's end to a reason that holds none of its output,
// which can quote part of the key.
func smokeReason(ctx context.Context, out string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("the request did not finish in time")
	}
	lower := strings.ToLower(out)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(lower, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("401 unauthorized", "invalid_api_key", "incorrect api key", "403 forbidden"):
		return errors.New("the API refused the key: it is wrong, revoked or not allowed this model")
	case has("429 too many requests", "insufficient_quota", "rate limit"):
		return errors.New("the API accepted the key but refused the request: quota or rate limit")
	case has("error sending request", "dns error", "connection refused", "failed to lookup address", "network is unreachable", "timed out"):
		return errors.New("could not reach the API: a network failure")
	}
	return fmt.Errorf("codex exec failed (%w) for a reason the smoke does not recognise", ranErr(ctx, err))
}

// ranErr is a failed run's error without the output it carried: an exit
// status, or why it did not start.
func ranErr(ctx context.Context, err error) error {
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return errors.New("timed out")
	case errors.As(err, &exit):
		return fmt.Errorf("exit status %d", exit.ExitCode())
	}
	return err
}

// keyRun is a codex command in a key home: bin runs in folder, with home as
// CODEX_HOME and stdin, which may be nil, as its input.
type keyRun struct {
	bin, home, folder string
	stdin             io.Reader
}

// run runs the command with args and returns its combined output.
func (r keyRun) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, r.bin, args...)
	cmd.Dir = r.folder
	cmd.Env = append(keyEnv(os.Environ()), "CODEX_HOME="+r.home)
	cmd.Stdin = r.stdin
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	return out.String(), err
}

// keyEnv is environ without the variables that could give Codex another
// key, endpoint, login or home than the key home's own.
func keyEnv(environ []string) []string {
	var keep []string
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "OPENAI_") && !strings.HasPrefix(kv, "CODEX_") {
			keep = append(keep, kv)
		}
	}
	return keep
}
