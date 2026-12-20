package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/version"
)

func TestParseSetup(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want setupArgs
		err  bool
	}{
		{nil, setupArgs{}, false},
		{[]string{"--host", "devbox"}, setupArgs{host: "devbox"}, false},
		{[]string{"--host=devbox"}, setupArgs{host: "devbox"}, false},
		{[]string{"--host", "devbox", "--upgrade", "run-a"}, setupArgs{host: "devbox", upgrade: "run-a"}, false},
		{[]string{"--upgrade=run-a"}, setupArgs{upgrade: "run-a"}, false},
		{[]string{"--host"}, setupArgs{}, true},
		{[]string{"--host", ""}, setupArgs{}, true},
		{[]string{"--host="}, setupArgs{}, true},
		{[]string{"devbox"}, setupArgs{}, true},
		{[]string{"--host", "a", "b"}, setupArgs{}, true},
		{[]string{"--host", "a", "--host", "b"}, setupArgs{}, true},
		{[]string{"--upgrade"}, setupArgs{}, true},
	}
	for _, c := range cases {
		got, err := parseSetup(c.args)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%q: %+v, %v; want %+v, error %v", c.args, got, err, c.want, c.err)
		}
	}
}

const setupHosts = `default_harness = "claude"
gb_per_session = 8
reserve_gb = 8

[harness.claude]
max_sessions = 8
launch = "{bin} --model {model} --effort {effort} -n {name} --remote-control {name}"
tiers.deep     = { model = "o", effort = "high" }
tiers.standard = { model = "s", effort = "high" }
tiers.light    = { model = "h", effort = "medium" }

[host.mac]
address = "me@mac"
harnesses = ["claude"]
ram_gb = 24
capabilities = ["macos"]
bin = { claude = "~/bin/claude" }
`

// setupEnv is a Mac on which every command setup runs answers as if all were in
// place.
func setupEnv(t *testing.T) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	for name, content := range map[string]string{"hosts.toml": setupHosts, "host": "mac\n"} {
		path := filepath.Join(home, ".config", "engine", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	env := Env{
		In: strings.NewReader(""), Out: &out, Err: &errOut, Home: home, Getenv: func(string) string { return "" },
		Build: version.Info{Revision: "abc1234"},
		SSH: func(_ io.Reader, o, _ io.Writer, name string, args ...string) (int, error) {
			command := args[len(args)-1]
			switch {
			case strings.HasPrefix(command, "for t in"):
				return 0, nil
			case command == "command -v engine":
				_, _ = io.WriteString(o, "/usr/local/bin/engine\n")
			case command == "claude plugin list --json":
				_, _ = io.WriteString(o, `[{"id":"engine@engine","version":"0.7.1","scope":"user"}]`)
			case command == "claude auth status":
				_, _ = io.WriteString(o, `{"loggedIn":true,"authMethod":"claude.ai"}`)
			case strings.HasPrefix(command, "uname"):
				_, _ = io.WriteString(o, "Darwin\n")
			case strings.HasPrefix(command, `echo "home $HOME"`):
				_, _ = io.WriteString(o, "home /h\n/h/.local/share/mise/shims\n")
			}
			return 0, nil
		},
	}
	return env, &out, &errOut
}

func TestSetupCommandLine(t *testing.T) {
	t.Parallel()
	env, _, errOut := setupEnv(t)
	if code := Run([]string{"setup", "--host", "devbox"}, env); code != 1 ||
		!strings.Contains(errOut.String(), `engine setup: host "devbox" is not in hosts.toml; its machines are mac`) {
		t.Errorf("unknown host: exit %d, stderr %q", code, errOut.String())
	}
	env, _, errOut = setupEnv(t)
	if code := Run([]string{"setup", "devbox"}, env); code != 2 || !strings.Contains(errOut.String(), "usage: engine setup [--host <name>]") {
		t.Errorf("bad usage: exit %d, stderr %q", code, errOut.String())
	}
	env, out, errOut := setupEnv(t)
	code := Run([]string{"setup"}, env)
	if !strings.Contains(out.String(), "engine setup: mac (this host, checked only)") || !strings.Contains(out.String(), "5. sign-in: ok (claude.ai)") {
		t.Errorf("a check of this host: exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	// The preflight is the real one: this home has no claude binary, so it
	// refuses, and an open item exits 1.
	if code != 1 || !strings.Contains(out.String(), "7. preflight: OPEN (") || !strings.Contains(out.String(), "is not an executable claude binary") {
		t.Errorf("the preflight did not run through engine start --check: exit %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), `8. path: ok (suggested: tools installed through version manager shims reach sessions only through the host's path; add path = ["~/.local/share/mise/shims"] to [host.mac]`) ||
		!strings.Contains(out.String(), "9. readiness: OPEN (not run while items above are open)") {
		t.Errorf("the path suggestion or the readiness step is missing:\n%s", out.String())
	}
	var help bytes.Buffer
	if Run([]string{"help"}, Env{Out: &help}) != 0 || !strings.Contains(help.String(), "setup [--host <name>]") {
		t.Errorf("the usage lacks engine setup:\n%s", help.String())
	}
}

// A Mac whose gh cannot read its keychain token: setup exits 1 with the
// command that moves the token to gh's config file.
func TestSetupCommandLineFlagsAGhThatCannotSignIn(t *testing.T) {
	t.Parallel()
	env, out, _ := setupEnv(t)
	answer := env.SSH
	env.SSH = func(in io.Reader, o, e io.Writer, name string, args ...string) (int, error) {
		if args[len(args)-1] == "gh auth status -h github.com" {
			_, _ = io.WriteString(e, "github.com\n  X Failed to log in to github.com account octo (keyring)\n  - The token in keyring is invalid.\n")
			return 1, nil
		}
		return answer(in, o, e, name, args...)
	}
	code := Run([]string{"setup"}, env)
	if code != 1 || !strings.Contains(out.String(), "6. gh auth: OPEN (gh cannot sign in to github.com (Failed to log in to github.com account octo (keyring))") ||
		!strings.Contains(out.String(), "  6. gh auth: gh auth token | gh auth login -h github.com --with-token --insecure-storage\n") {
		t.Errorf("exit %d\n%s", code, out.String())
	}
}

// `engine setup --host` naming this host fails when its listed harness's
// binary is missing, naming the binary: its preflight refuses before any
// session starts. internal/start proves the same over ssh for another host.
func TestSetupHostFailsAMissingHarnessBinary(t *testing.T) {
	t.Parallel()
	env, out, errOut := setupEnv(t)
	code := Run([]string{"setup", "--host", "mac"}, env)
	bin := filepath.Join(env.Home, "bin", "claude")
	if code != 1 || !strings.Contains(out.String(), "7. preflight: OPEN (") ||
		!strings.Contains(out.String(), bin+" is not an executable claude binary (hosts.toml, host mac, bin): it does not exist") {
		t.Errorf("exit %d, stdout:\n%s\nstderr %q", code, out.String(), errOut.String())
	}
}

func TestSetupNamesTheStalledPluginOperationAndItsHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, program, command, line string
	}{
		{"caller lookup", "sh", "claude plugin list --json", `"read caller plugin version" host="mac"`},
		{"marketplace update", "ssh", "claude plugin marketplace update engine", `"claude marketplace update" host="box"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env, out, stderr := remotePluginSetupEnv(t)
			previous := env.SSH
			env.SSH = func(in io.Reader, stdout, errOut io.Writer, program string, args ...string) (int, error) {
				if program == tc.program && args[len(args)-1] == tc.command {
					if !strings.Contains(out.String(), "begin "+tc.line+"\n") {
						t.Fatal("no progress before " + tc.name)
					}
					return -1, context.DeadlineExceeded
				}
				return previous(in, stdout, errOut, program, args...)
			}
			if code := Run([]string{"setup", "--host", "box"}, env); code != 1 ||
				!strings.Contains(out.String(), "end "+tc.line+" elapsed=0s outcome=timeout") || !strings.Contains(stderr.String(), "timed out") {
				t.Fatalf("exit %d, out %s, err %s", code, out, stderr)
			}
		})
	}
}

func remotePluginSetupEnv(t *testing.T) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	env, out, stderr := setupEnv(t)
	box := strings.ReplaceAll(strings.ReplaceAll(setupHosts[strings.Index(setupHosts, "[host.mac]"):], "[host.mac]", "[host.box]"), "me@mac", "me@box")
	if err := os.WriteFile(filepath.Join(env.Home, ".config", "engine", "hosts.toml"), []byte(setupHosts+"\n"+box), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Now = func() time.Time { return time.Time{} }
	env.Run = func(_ string, _ []string, _ string, args ...string) (string, error) {
		if strings.Contains(args[len(args)-1], "contents/go.mod") {
			return "toolchain go1.27.3\n", nil
		}
		return "abc1234" + strings.Repeat("0", 33), nil
	}
	env.SSH = func(_ io.Reader, stdout, _ io.Writer, program string, args ...string) (int, error) {
		switch args[len(args)-1] {
		case "engine version":
			fmt.Fprint(stdout, "engine v0.0.0-20261110131219-abc123400000 (abc123400000, go1.27.3)")
		case "claude plugin list --json":
			version := "0.7.0"
			if program == "sh" {
				version = "0.7.1"
			}
			fmt.Fprintf(stdout, `[{"id":"engine@engine","version":%q,"scope":"user"}]`, version)
		case "claude plugin marketplace list --json":
			fmt.Fprint(stdout, `[{"name":"engine"}]`)
		}
		return 0, nil
	}
	return env, out, stderr
}
