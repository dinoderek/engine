package controlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

// keyedHostsTOML declares the key codex-openai for the codex harness on both
// hosts.
var keyedHostsTOML = strings.Replace(launchHostsTOML, "[host.mac]", `[harness.codex]
max_sessions = 1
launch = "{bin} -m {model}"
tiers.deep     = { model = "g", effort = "high" }
tiers.standard = { model = "g", effort = "high" }
tiers.light    = { model = "g", effort = "low" }

[host.mac]`, 1) + `
[api_keys.codex-openai]
hosts = ["mac", "devbox"]
harnesses = ["codex"]
`

// keyedEnvironment is environment, its server checking named API keys
// against the hosts.toml in its home, which holds toml unless empty.
func keyedEnvironment(t *testing.T, toml string) Env {
	t.Helper()
	home := t.TempDir()
	if toml != "" {
		writeHostsTOML(t, home, toml)
	}
	st, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e := Env{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Home: home, Getenv: func(string) string { return "" }}
	token := control.Secret()
	server := httptest.NewServer(control.Handler(control.Service{Store: st, CheckAPIKey: apiKeyCheck(e)}, token, t.Logf))
	t.Cleanup(server.Close)
	e.Client = &control.Client{URL: server.URL, Token: token}
	return e
}

func writeHostsTOML(t *testing.T, home, toml string) {
	t.Helper()
	dir := hosts.ConfigDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
}

// failing runs args, which must exit 1, and returns what it wrote to stderr.
func failing(t *testing.T, e Env, args ...string) string {
	t.Helper()
	e.Err.(*bytes.Buffer).Reset()
	if code := Main(args, e); code != 1 {
		t.Fatalf("%v: exit %d, want 1", args, code)
	}
	return e.Err.(*bytes.Buffer).String()
}

func keyedPlan(t *testing.T, e Env) (string, string) {
	t.Helper()
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	return repo.ID, plan.ID
}

func TestCLITaskSelectsChangesAndClearsAnAPIKey(t *testing.T) {
	e := keyedEnvironment(t, keyedHostsTOML)
	repo, plan := keyedPlan(t, e)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo, "--plan", plan, "--title", "Keyed", "--body", "x", "--harness", "codex", "--pin-reason", "Operator selected the test harness", "--api-key-name", "codex-openai").Item
	if task.APIKeyName != "codex-openai" || task.Harness != "codex" {
		t.Fatalf("created %+v", task)
	}
	if got := command(t, e, "task", "show", task.ID).Item; got.APIKeyName != "codex-openai" {
		t.Fatalf("show %+v", got)
	}
	if got := command(t, e, "task", "list", plan).Items; len(got) != 1 || got[0].APIKeyName != "codex-openai" {
		t.Fatalf("list %+v", got)
	}
	if got := command(t, e, "ps").Items; len(got) != 1 || got[0].APIKeyName != "codex-openai" {
		t.Fatalf("ps %+v", got)
	}
	// Editing the key preserves the explicit harness pin.
	task = command(t, e, "task", "edit", task.ID, "--version", "1", "--title", "Keyed", "--harness", "codex").Item
	if task.APIKeyName != "" || task.Harness != "codex" || task.Version != 2 {
		t.Fatalf("cleared %+v", task)
	}
	task = command(t, e, "task", "edit", task.ID, "--version", "2", "--title", "Keyed", "--harness", "codex", "--api-key-name", "codex-openai").Item
	if task.APIKeyName != "codex-openai" {
		t.Fatalf("set again %+v", task)
	}
	if msg := failing(t, e, "task", "edit", task.ID, "--version", "2", "--title", "Keyed", "--harness", "codex"); !strings.Contains(msg, "version is 3") {
		t.Errorf("a stale edit: %s", msg)
	}
}

func TestCLIRefusesAnAPIKeySelectionWithItsReason(t *testing.T) {
	e := keyedEnvironment(t, keyedHostsTOML)
	repo, plan := keyedPlan(t, e)
	create := []string{"task", "create", "--word", "demo", "--repo", repo, "--plan", plan, "--title", "Keyed", "--body", "x"}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--harness", "codex", "--api-key-name", "other"}, `api key "other" is not declared under [api_keys] in hosts.toml`},
		{[]string{"--api-key-name", "codex-openai"}, `api key "codex-openai" needs an explicit --harness: one of codex`},
		{[]string{"--harness", "claude", "--api-key-name", "codex-openai"}, `api key "codex-openai" is not declared for harness "claude": its harnesses are codex`},
	}
	for _, c := range cases {
		if msg := failing(t, e, append(append([]string{}, create...), c.args...)...); !strings.Contains(msg, c.want) {
			t.Errorf("%v: %s, want %q", c.args, msg, c.want)
		}
	}
	task := command(t, e, create...).Item
	if msg := failing(t, e, "task", "edit", task.ID, "--version", "1", "--title", "Keyed", "--api-key-name", "codex-openai"); !strings.Contains(msg, "needs an explicit --harness") {
		t.Errorf("edit: %s", msg)
	}
}

func TestCLIRefusesAKeyTheConfigCannotServe(t *testing.T) {
	unsupported := keyedHostsTOML + "\n[api_keys.claude-key]\nhosts = [\"mac\"]\nharnesses = [\"claude\"]\n"
	for toml, want := range map[string]string{
		unsupported: `hosts.toml: api_keys.claude-key: harness "claude" cannot run on a named API key`,
		"":          `api key "codex-openai": read host config`,
	} {
		e := keyedEnvironment(t, toml)
		repo, plan := keyedPlan(t, e)
		msg := failing(t, e, "task", "create", "--word", "demo", "--repo", repo, "--plan", plan, "--title", "Keyed", "--harness", "codex", "--api-key-name", "codex-openai")
		if !strings.Contains(msg, want) {
			t.Errorf("%s, want %q", msg, want)
		}
	}
}

func TestCLIUnkeyedTasksAreUnchanged(t *testing.T) {
	e := keyedEnvironment(t, "")
	repo, plan := keyedPlan(t, e)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo, "--plan", plan, "--title", "Plain", "--body", "x",
		"--harness", "codex", "--pin-reason", "Operator selected the test harness").Item
	edit := []string{"task", "edit", task.ID, "--version", "1", "--title", "Plain", "--tier", "light"}
	if msg := failing(t, e, edit...); !strings.Contains(msg, "--pin-reason") {
		t.Fatalf("clearing without a reason: %s", msg)
	}
	task = command(t, e, append(edit, "--pin-reason", "Return to automatic placement")...).Item
	if task.APIKeyName != "" || task.Harness != "" || task.PinReason != "" || task.Tier != "light" {
		t.Fatalf("edited %+v", task)
	}
	e.Out.(*bytes.Buffer).Reset()
	if code := Main([]string{"task", "show", task.ID}, e); code != 0 {
		t.Fatalf("show: %d %s", code, e.Err)
	}
	var raw map[string]map[string]any
	if err := json.Unmarshal(e.Out.(*bytes.Buffer).Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["item"]["api_key_name"]; ok {
		t.Errorf("an unkeyed task shows a key: %v", raw["item"])
	}
}

func TestServeRefusesAKeyForAHarnessThatCannotRunOnOne(t *testing.T) {
	home := t.TempDir()
	e := Env{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Home: home, Getenv: func(string) string { return "" }}
	if err := checkAPIKeyDeclarations(e); err != nil {
		t.Errorf("no hosts.toml: %v", err)
	}
	writeHostsTOML(t, home, keyedHostsTOML)
	if err := checkAPIKeyDeclarations(e); err != nil {
		t.Errorf("a supported key: %v", err)
	}
	writeHostsTOML(t, home, keyedHostsTOML+"\n[api_keys.claude-key]\nhosts = [\"mac\"]\nharnesses = [\"claude\"]\n")
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(control.Secret()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := serveMain([]string{"--foreground", "--token-file", token, "--db", filepath.Join(t.TempDir(), "db"), "--listen", "127.0.0.1:0"}, e)
	if msg := e.Err.(*bytes.Buffer).String(); code != 1 || !strings.Contains(msg, `harness "claude" cannot run on a named API key`) {
		t.Errorf("exit %d: %s", code, msg)
	}
}

func TestCLITaskAndAttemptReadsShowTheRecordedKeyAndHost(t *testing.T) {
	e := keyedEnvironment(t, keyedHostsTOML)
	repo, plan := keyedPlan(t, e)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo, "--plan", plan, "--title", "Keyed", "--harness", "codex", "--pin-reason", "Operator selected the test harness", "--api-key-name", "codex-openai").Item
	command(t, e, "plan", "approve", plan, "--version", "1")
	out, err := e.Client.Call(context.Background(), control.Request{
		Op: "claim", ID: task.ID, Key: "claim", Body: "devbox", State: "codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	shown := command(t, e, "task", "show", task.ID).Item
	if shown.APIKeyName != "codex-openai" || !strings.Contains(shown.Status, `api key "codex-openai" on devbox`) {
		t.Fatalf("task show: %+v", shown)
	}
	got := command(t, e, "attempt", "list", task.ID).Attempts
	if len(got) != 1 || got[0].ID != out.Attempt.ID || got[0].APIKeyName != "codex-openai" || got[0].Host != "devbox" {
		t.Fatalf("attempt list: %+v", got)
	}
}
