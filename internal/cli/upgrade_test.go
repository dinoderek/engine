package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

const upgradeHosts = setupHosts + `
[host.mac.services]
manager = "systemd"
server = "engine-server.service"
`

// upgradeEnv is a Mac that runs the server under its unit, a server whose
// repositories are repos, or that refuses every call when repos is nil, and a gh
// that knows main's head. ran lists every command line and program the run
// started.
func upgradeEnv(t *testing.T, repos []control.Item) (Env, *bytes.Buffer, *bytes.Buffer, *[]string) {
	t.Helper()
	env, out, errOut := setupEnv(t)
	dir := filepath.Join(env.Home, ".config", "engine")
	for name, content := range map[string]string{"hosts.toml": upgradeHosts, "config.toml": "[server]\nhost = \"mac\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req control.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Op != "list" || req.State != "repo" {
			t.Errorf("unexpected request %+v, %v", req, err)
		}
		if repos == nil {
			http.Error(w, `{"error":"operator credential required"}`, http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(control.Response{Items: repos})
	}))
	t.Cleanup(server.Close)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(control.Secret()), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Getenv = func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": token}[k]
	}
	env.Now = func() time.Time { return time.Date(2026, 11, 10, 19, 0, 0, 0, time.UTC) }
	sha := strings.Repeat("ab", 20)
	env.Run = func(_ string, _ []string, _ string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "contents/go.mod") {
			return "module m\n\ntoolchain go1.27.3\n", nil
		}
		return sha + "\n", nil
	}
	var ran []string
	env.SSH = func(_ io.Reader, o, _ io.Writer, name string, args ...string) (int, error) {
		command := args[len(args)-1]
		ran = append(ran, name+" "+command)
		if strings.HasPrefix(command, "set -e\ncd \"$HOME/.local/share/engine/server\"\n") {
			fmt.Fprintln(o, "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda 1000 500 500 50% /\n100 control.db")
			return 0, nil
		}
		switch command {
		case "systemctl --user is-active engine-server.service":
			fmt.Fprintln(o, "active")
		case "engine version":
			fmt.Fprintln(o, "engine v0.0.0-20261110131219-d8c1744aa2b3 (d8c1744aa2b3, go1.27.2)")
		default:
			return 1, nil
		}
		return 0, nil
	}
	return env, out, errOut, &ran
}

// `engine upgrade --dry-run` prints the steps and runs nothing that changes
// a host: only the preflight's reads.
func TestUpgradeDryRunCommandLine(t *testing.T) {
	t.Parallel()
	env, out, errOut, ran := upgradeEnv(t, []control.Item{{ID: "r1", Kind: "repo"}})
	if code := Run([]string{"upgrade", "--dry-run"}, env); code != 0 {
		t.Fatalf("exit %d; out %s; err %s", code, out, errOut)
	}
	for _, line := range *ran {
		if line != "sh systemctl --user is-active engine-server.service" && line != "sh engine version" &&
			!strings.HasPrefix(line, "sh set -e\ncd \"$HOME/.local/share/engine/server\"\n") {
			t.Errorf("dry run ran %q", line)
		}
	}
	for _, want := range []string{"engine upgrade --dry-run: nothing is changed", "target: ababab", "1. here: rm -rf \"$HOME/.local/bin/.engine-stage\"",
		"2. here: mark maintenance, then systemctl --user stop engine-server.service", "5. here: \"$HOME/.local/bin/engine\" serve --upgrade-hold 20261110T190000Z-abababa",
		"here: claude plugin marketplace update engine", "here: ~/.local/bin/engine setup --upgrade 20261110T190000Z-abababa\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestUpgradeDryRunReportsSSHTimeoutSeparatelyFromFailedConnection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, outcome, diagnostic string
		code                      int
		err                       error
	}{
		{"connection failure", "failed", "unreachable over ssh", 255, nil},
		{"command deadline", "timeout", "check server unit timed out", -1, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env, out, stderr, _ := upgradeEnv(t, []control.Item{})
			config := filepath.Join(env.Home, ".config", "engine")
			remoteHost := strings.Replace(strings.Replace(upgradeHosts, "[host.mac]", "[host.box]", 1), "[host.mac.services]", "[host.box.services]", 1)
			localHost := setupHosts[strings.Index(setupHosts, "[host.mac]"):]
			if err := os.WriteFile(filepath.Join(config, "hosts.toml"), []byte(remoteHost+"\n"+localHost), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(config, "config.toml"), []byte("[server]\nhost = \"box\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			env.SSH = func(_ io.Reader, _, stderr io.Writer, program string, args ...string) (int, error) {
				if program != "ssh" || !strings.Contains(strings.Join(args, " "), "ConnectTimeout=10") ||
					!strings.Contains(out.String(), `begin "check server unit" host="box"`) {
					t.Fatalf("bad SSH invocation or missing start: %s %q\n%s", program, args, out)
				}
				if tc.err == nil {
					fmt.Fprint(stderr, "ssh: No route to host")
				}
				return tc.code, tc.err
			}
			got := Run([]string{"upgrade", "--dry-run"}, env)
			if got != 1 || !strings.Contains(stderr.String(), tc.diagnostic) ||
				!strings.Contains(out.String(), `end "check server unit" host="box" elapsed=0s outcome=`+tc.outcome) {
				t.Fatalf("exit %d, out %s, err %s", got, out, stderr)
			}
		})
	}
}

func TestUpgradeDryRunTimesTheMainLookup(t *testing.T) {
	t.Parallel()
	env, out, stderr, _ := upgradeEnv(t, []control.Item{})
	now := env.Now()
	env.Now = func() time.Time { return now }
	env.Run = func(_ string, _ []string, _ string, _ ...string) (string, error) {
		if !strings.Contains(out.String(), `begin "read main commit" host="mac" repo="dinoderek/engine"`) {
			t.Fatal("no progress before GitHub lookup")
		}
		now = now.Add(2 * time.Second)
		return "", errors.Join(context.DeadlineExceeded, errors.New("private environment value"))
	}
	got := Run([]string{"upgrade", "--dry-run"}, env)
	if got != 1 || !strings.Contains(out.String(), `end "read main commit" host="mac" repo="dinoderek/engine" elapsed=2s outcome=timeout`) ||
		strings.Contains(out.String()+stderr.String(), "private environment value") {
		t.Fatalf("exit %d, out %s, err %s", got, out, stderr)
	}
}

// A server that refuses the preflight's call refuses with exit 1; bad flags
// exit 2 with the usage.
func TestUpgradeCommandLineRefusesAndRejectsFlags(t *testing.T) {
	t.Parallel()
	env, _, errOut, ran := upgradeEnv(t, nil)
	if code := Run([]string{"upgrade"}, env); code != 1 || !strings.Contains(errOut.String(), "engine upgrade: the server does not answer") {
		t.Fatalf("exit %d; err %s", code, errOut)
	}
	if len(*ran) != 1 {
		t.Errorf("a refused upgrade ran %q", *ran)
	}
	for _, args := range [][]string{{"--dry"}, {"--dry-run", "x"}} {
		errOut.Reset()
		if code := Run(append([]string{"upgrade"}, args...), env); code != 2 || !strings.Contains(errOut.String(), upgradeUsage) {
			t.Errorf("%q: exit %d; err %s", args, code, errOut)
		}
	}
}

func TestUpgradeKeepsGitHubDiagnosisInTheFailureReport(t *testing.T) {
	t.Parallel()
	env, out, stderr, _ := upgradeEnv(t, []control.Item{})
	env.RunWithin = func(context.Context, time.Duration) session.RunFunc {
		return func(string, []string, string, ...string) (string, error) {
			return "gh: Not Found (HTTP 404)\n", errors.New("exit status 1")
		}
	}
	if code := Run([]string{"upgrade", "--dry-run"}, env); code != 1 ||
		!strings.Contains(stderr.String(), "gh: Not Found (HTTP 404)") ||
		strings.Contains(out.String(), "Not Found") {
		t.Fatalf("exit %d, out %s, err %s", code, out, stderr)
	}
}
