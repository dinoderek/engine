package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness/codex"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

const (
	fleetKeyName     = "codex-openai"
	firstFleetKey    = "sk-engine-fleet-fixture-alpha"
	rotatedFleetKey  = "sk-engine-fleet-fixture-beta"
	rejectedFleetKey = "sk-engine-fleet-fixture-gamma"
)

// The pinned executable stands in for Codex's offline login, embedded launch
// and app-server reads. Provider responses come from a fixture file.
const fleetCodex = `#!/bin/sh
set -eu
dir=$(dirname "$0")
case "$1 ${2:-}" in
"login --with-api-key")
    printf '%s\n' "$@" >> "$dir/enrollment.argv"
    env >> "$dir/enrollment.env"
    key=$(cat)
    umask 077
    printf '{"auth_mode":"apikey","OPENAI_API_KEY":"%s"}' "$key" > "$CODEX_HOME/auth.json"
    if [ -f "$dir/fail-login" ]; then printf 'login failed for %s\n' "$key" >&2; exit 1; fi
    echo "API key saved."
    exit ;;
"login status")
    if [ -f "$dir/fail-status" ]; then cat "$CODEX_HOME/auth.json"; exit 1; fi
    echo "API key configured"
    exit ;;
"app-server --listen")
    read -r init
    echo '{"id":1,"result":{}}'
    read -r ready
    read -r request
    case "$request" in
    *'"thread/turns/list"'*) cat "$CODEX_HOME/fixture-turn.json" ;;
    *'"account/rateLimits/read"'*) echo '{"id":2,"result":{}}' ;;
    esac
    exit ;;
"app-server daemon") exit 1 ;;
"exec --skip-git-repo-check")
    [ "$CODEX_HOME" = "${dir%/bin}/.local/share/engine/codex-keys/codex-openai" ]
    grep -q '"auth_mode":"apikey"' "$CODEX_HOME/auth.json"
    printf '%s\n' "$@" | grep -Fxq 'forced_login_method="api"'
    printf '401 Unauthorized: '
    cat "$CODEX_HOME/auth.json"
    exit 1 ;;
esac
printf '%s\n' "$@" > "$ENGINE_RUN_DIR/launch.argv"
env > "$ENGINE_RUN_DIR/launch.env"
normal="$HOME/.codex"
home=${CODEX_HOME:-$normal}
route=subscription
if printf '%s\n' "$@" | grep -Fxq 'forced_login_method="api"'; then
    grep -q '"auth_mode":"apikey"' "$home/auth.json"
    route=api
    # Simulate a provider diagnostic quoting the login. Only typed results
    # from the app server should leave a keyed pane.
    cat "$home/auth.json"
    printf '\n'
else
    grep -q '"auth_mode":"chatgpt"' "$home/auth.json"
fi
printf '%s\n' "$home" "$route" > "$ENGINE_RUN_DIR/launch.ready"
exec sleep 300
`

type keyedFleet struct {
	*opsFleet
	wire      syncBuffer
	http      syncBuffer
	olderHost string
}

func newKeyedFleet(t *testing.T) *keyedFleet {
	t.Helper()
	f := &keyedFleet{}
	f.opsFleet = newOpsFleetWithReplies(t, &f.http, "devbox", "mac", "aaa")
	f.config = keyedFleetConfig(f.names)
	f.writeConfig()
	f.hostReply = f.captureReply
	for _, h := range f.hosts {
		writeExec(t, filepath.Join(h.home, "bin", "codex"), fleetCodex)
		dir := filepath.Join(h.home, ".codex")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "auth.json"), `{"auth_mode":"chatgpt"}`)
	}
	return f
}

func (f *keyedFleet) checkTraffic() {
	f.t.Helper()
	noFleetKey(f.t, "SSH requests and replies", f.wire.String())
	noFleetKey(f.t, "control HTTP replies", f.http.String())
	noFleetKey(f.t, "coordinator logs", f.logs.String())
}

func keyedFleetConfig(names []string) string {
	var cfg strings.Builder
	harness, _, _ := strings.Cut(keyHostsTOML, "[host.devbox]")
	cfg.WriteString(strings.Replace(harness, "max_sessions = 1", "max_sessions = 8", 1))
	for _, name := range names {
		ram := 24
		if name == "aaa" {
			ram = 32 // A keyed task would otherwise prefer this out-of-scope host.
		}
		fmt.Fprintf(&cfg, `
[host.%s]
address = "dev@%s"
harnesses = ["codex"]
ram_gb = %d
bin = { codex = "~/bin/codex" }
path = ["~/fakebin"]
`, name, name, ram)
	}
	cfg.WriteString(`
[api_keys.codex-openai]
hosts = ["mac", "devbox"]
harnesses = ["codex"]
`)
	return cfg.String()
}

func (f *keyedFleet) captureReply(host string, args []string, env Env) int {
	var out, errOut bytes.Buffer
	in, err := io.ReadAll(env.In)
	if err != nil {
		f.t.Errorf("read SSH request: %v", err)
		return 1
	}
	env.In = bytes.NewReader(in)
	reply, stderr := env.Out, env.Err
	env.Out, env.Err = &out, &errOut
	code := Run(args, env)
	if host == f.olderHost && args[1] == "status" && code == 0 {
		var legacy map[string]json.RawMessage
		if err := json.Unmarshal(out.Bytes(), &legacy); err != nil {
			f.t.Errorf("decode host status: %v", err)
		}
		delete(legacy, "api_keys")
		out.Reset()
		if err := json.NewEncoder(&out).Encode(legacy); err != nil {
			f.t.Errorf("encode legacy host status: %v", err)
		}
	}
	fmt.Fprintf(&f.wire, "%s %q\n%s\n%s%s", host, args, in, &out, &errOut)
	_, _ = io.Copy(reply, &out)
	_, _ = io.Copy(stderr, &errOut)
	return code
}

func keyLoginPath(h *opsHost) string {
	return filepath.Join(h.home, codex.KeysDir, fleetKeyName, "auth.json")
}

func (f *keyedFleet) provision(host, key, want string, exit int) {
	f.t.Helper()
	code, out, errOut := f.hosts[host].engine(nil, key+"\n", "key", "provision", fleetKeyName, "--stdin")
	noFleetKey(f.t, "provision reply", out+errOut)
	if code != exit {
		f.t.Fatalf("provision on %s: exit %d: %s%s", host, code, out, errOut)
	}
	wantIn(f.t, out+errOut, want)
}

func (f *keyedFleet) createTask(title, key string) control.Item {
	f.t.Helper()
	args := []string{"task", "create", "--repo", f.repo.ID, "--plan", f.plan.ID, "--title", title,
		"--body", "## Outcome\n\n" + title + ".\n\n## Tests\n\n- Unit.\n", "--harness", "codex"}
	if key != "" {
		args = append(args, "--api-key-name", key)
	}
	out := f.mustOperator(args...)
	noFleetKey(f.t, "task create reply", out)
	var reply control.Response
	if err := json.Unmarshal([]byte(out), &reply); err != nil || reply.Item == nil || reply.Item.APIKeyName != key {
		f.t.Fatalf("task create: %v, item %+v", err, reply.Item)
	}
	return *reply.Item
}

func realFleetTmux(t *testing.T, h *opsHost, trace io.Writer) {
	t.Helper()
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	// Use a short path: a test name in the directory can exceed the Unix
	// socket path limit. Each host owns a separate socket directory.
	socketDir, err := os.MkdirTemp("/tmp", "engine-keys-")
	if err != nil {
		t.Fatal(err)
	}
	const socket = "fleet"
	run := func(name string, args ...string) (string, error) {
		fmt.Fprintf(trace, "%q\n", args)
		args = slices.Insert(args, 2, "-f", "/dev/null")
		env := []string{"HOME=" + h.home, "TMUX=", "TMUX_TMPDIR=" + socketDir, "CODEX_HOME=", "OPENAI_API_KEY=fixture-inherited-host-key",
			"OPENAI_BASE_URL=http://elsewhere.invalid", name}
		return session.ExecIn(h.home)("env", append(env, args...)...)
	}
	h.realTmux = &session.Tmux{Run: run, Bin: bin, Socket: socket, Home: h.home}
	t.Cleanup(func() {
		_, _ = run(bin, "-L", socket, "kill-server")
		if err := os.RemoveAll(socketDir); err != nil {
			t.Error(err)
		}
	})
}

func noFleetKey(t *testing.T, surface, text string) {
	t.Helper()
	for _, key := range []string{firstFleetKey, rotatedFleetKey, rejectedFleetKey} {
		if strings.Contains(text, key) {
			t.Errorf("fixture credential reached %s", surface)
		}
	}
}

func readFixtureFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *keyedFleet) checkKeyDeclaration() {
	f.t.Helper()
	for _, h := range f.hosts {
		dir := hosts.ConfigDir(h.home)
		cfg, _, err := hosts.Open(dir)
		if err != nil {
			f.t.Fatal(err)
		}
		row := cfg.APIKeys[fleetKeyName]
		if !slices.Equal(row.Hosts, []string{"mac", "devbox"}) || !slices.Equal(row.Harnesses, []string{"codex"}) {
			f.t.Errorf("%s declaration: %+v", h.name, row)
		}
		noFleetKey(f.t, "shared hosts.toml", readFixtureFile(f.t, filepath.Join(dir, "hosts.toml")))
	}
}
