package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// fixtureKey is a key no API accepts; a test fails if it shows up where
// a key must not be.
const fixtureKey = "sk-engine-fixture-7d1f0c"

// keyHome is a key home for the key k under a temp home, enrolled with the
// fixture key, as engine key provision leaves it.
func keyHome(t *testing.T) (Adapter, string) {
	t.Helper()
	a := New(harness.Env{Home: t.TempDir()}, Options{})
	home := a.KeyHome("k")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, keyFile), `{"auth_mode":"apikey","OPENAI_API_KEY":"`+fixtureKey+`"}`, 0o600)
	return a, home
}

// The window drops every inherited OpenAI and Codex variable, then runs
// Codex in the key home.
func TestKeyedEnvDropsInheritedLogins(t *testing.T) {
	t.Parallel()
	a, home := keyHome(t)
	l := a.KeySession("r-7", "k")
	envs := l.Env(false)
	if !strings.HasSuffix(envs, "export CODEX_HOME="+hosts.ShellWord(home)+" && ") || strings.Contains(envs, fixtureKey) {
		t.Fatalf("env %q", envs)
	}
	cmd := exec.Command("/bin/sh", "-c", envs+"env")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "OPENAI_API_KEY=sk-inherited", "CODEX_API_KEY=sk-codex", "OPENAI_BASE_URL=http://elsewhere",
		"OPENAI_ORG_ID=org", "CODEX_HOME=/operator/codex", "CODEX_SANDBOX_NETWORK_DISABLED=1", "KEEP=me"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got []string
	for _, kv := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(kv, "OPENAI_") || strings.HasPrefix(kv, "CODEX_") || kv == "KEEP=me" {
			got = append(got, kv)
		}
	}
	if want := []string{"CODEX_HOME=" + home, "KEEP=me"}; !slices.Equal(sortStrings(got), want) {
		t.Errorf("the window kept %v, want %v", got, want)
	}
}

func sortStrings(s []string) []string { slices.Sort(s); return s }

func TestKeyLaunchChecksExplicitRouteOptions(t *testing.T) {
	t.Parallel()
	a, _ := keyHome(t)
	cases := map[string]string{
		`codex --oss`:                         "--oss",
		`codex --local-provider=ollama`:       "--local-provider",
		`codex "--remote" unix://`:            "--remote",
		`codex '--cloud'`:                     "--cloud",
		`codex --sandbox workspace-write`:     "",
		`codex -c model_provider="alternate"`: "",
	}
	for line, want := range cases {
		err := a.CheckKeyLaunch(line)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("checking %q: got %v, want %q", line, err, want)
		}
	}
}

// A keyed session never joins, runs embedded on its profile as an unkeyed
// one does, and its arguments hold no key; an unkeyed session's launch is
// as before.
func TestKeyedArgsAndJoin(t *testing.T) {
	t.Parallel()
	a, _ := keyHome(t)
	l := a.KeySession("r-7", "k")
	if joined, warning := l.Join("codex", "codex"); joined || warning != "" {
		t.Errorf("join %v %q", joined, warning)
	}
	s := harness.Launch{Line: "codex", Dir: "/w", RunDir: "/r", Kickoff: "go", Unattended: true, Joined: true}
	auth := ` -c 'cli_auth_credentials_store="file"' -c 'forced_login_method="api"' -c 'model_provider="openai"' -c 'openai_base_url="https://api.openai.com/v1"'`
	if got, want := l.Args(s), auth+" -c notice.hide_rate_limit_model_nudge=true -p engine-r-7 --dangerously-bypass-hook-trust -- go"; got != want {
		t.Errorf("args %q, want %q", got, want)
	}
	plain := a.Session("r-7")
	if e := plain.Env(false); e != "unset CODEX_HOME && " {
		t.Errorf("unkeyed env %q", e)
	}
	s.Joined = false
	if got := plain.Args(s); got != " -c notice.hide_rate_limit_model_nudge=true -p engine-r-7 --dangerously-bypass-hook-trust -- go" {
		t.Errorf("unkeyed args %q", got)
	}
}

// Trust writes the session's profile in the key home: the folder trusted
// and the clone writable, as for an unkeyed session. Either launcher's
// release deletes it and keeps the login.
func TestKeyedTrustAndRelease(t *testing.T) {
	t.Parallel()
	a, home := keyHome(t)
	clone, dir := t.TempDir(), t.TempDir()
	l := a.KeySession("r-7", "k")
	if err := l.Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ProfilePath(home, "engine-r-7"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`[projects."` + dir + `"]`, "[sandbox_workspace_write]\nwritable_roots = [" + TOMLString(clone) + "]"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("profile lacks %q:\n%s", want, data)
		}
	}
	if _, err := os.Stat(ProfilePath(Home(a.env.Var, a.env.Home), "engine-r-7")); !os.IsNotExist(err) {
		t.Errorf("a profile in the host's Codex home: %v", err)
	}
	if err := a.Session("r-7").Release(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ProfilePath(home, "engine-r-7")); !os.IsNotExist(err) {
		t.Errorf("profile left: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(home, keyFile)); err != nil || !strings.Contains(string(got), fixtureKey) {
		t.Errorf("the login: %s, %v", got, err)
	}
}

// A keyed run's turns come from its key home alone, and the subscription's
// exhausted quota leaves it as its hooks say; an unkeyed run beside it
// reads engine's and the host's homes, and is limited.
func TestKeyedRunObservation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	bin := filepath.Join(home, "bin", "codex")
	write(t, bin, "#!/bin/sh\n", 0o755)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	runs := map[string]session.Run{}
	for name, key := range map[string]string{"r-1": "", "r-2": "k"} {
		dir := t.TempDir()
		if err := session.WriteHarnessState(dir, session.HarnessState{State: session.StateWaiting, SessionID: "thread-" + name, At: at}); err != nil {
			t.Fatal(err)
		}
		runs[name] = session.Run{Dir: dir, Record: session.Record{APIKeyName: key}}
	}
	read := map[string][]string{}
	quota := fmt.Sprintf(`{"rateLimits":{"primary":{"usedPercent":100,"resetsAt":%d}}}`, at.Unix()+3600)
	a := New(harness.Env{Home: home, Now: func() time.Time { return at }}, Options{
		Quota: func(context.Context, string, string) (json.RawMessage, error) { return json.RawMessage(quota), nil },
		Turns: func(_ context.Context, _, h string, ids []string) (map[string]json.RawMessage, error) {
			read[h] = append(read[h], ids...)
			return nil, nil
		}})
	host := hosts.Host{Name: "mac", Harnesses: []string{Name}, Bin: map[string]string{Name: bin}}
	snap := a.Observe(context.Background(), host, runs)
	if len(read) != 3 || !slices.Equal(read[a.KeyHome("k")], []string{"thread-r-2"}) ||
		!slices.Equal(read[a.engineHome()], []string{"thread-r-1"}) || !slices.Equal(read[a.home()], []string{"thread-r-1"}) {
		t.Errorf("read %v", read)
	}
	if snap.Quota == nil || snap.Sessions["r-1"].State != session.StateLimited || snap.Sessions["r-2"].State != session.StateWaiting {
		t.Errorf("snapshot %+v", snap)
	}
}
