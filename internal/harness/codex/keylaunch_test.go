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

// A keyed session never joins, runs embedded on its profile, and its
// arguments hold no key; an unkeyed session's launch is as before.
func TestKeyedArgsAndJoin(t *testing.T) {
	a, _ := keyHome(t)
	l := a.KeySession("r-7", "k")
	if joined, warning := l.Join("codex", "codex"); joined || warning != "" {
		t.Errorf("join %v %q", joined, warning)
	}
	s := harness.Launch{Line: "codex", Dir: "/w", RunDir: "/r", Kickoff: "go", Unattended: true, Joined: true}
	if got, want := l.Args(s), " -c notice.hide_rate_limit_model_nudge=true -p engine-r-7 --dangerously-bypass-hook-trust -- go"; got != want {
		t.Errorf("args %q, want %q", got, want)
	}
	plain := a.Session("r-7")
	if e := plain.Env(false); e != "unset CODEX_HOME && " {
		t.Errorf("unkeyed env %q", e)
	}
	s.Joined = false
	if got := plain.Args(s); got != l.Args(s) {
		t.Errorf("unkeyed args %q", got)
	}
}

// Trust writes the session's profile in the key home: the folder trusted,
// the login fixed, the clone writable and every login under the keys'
// folder hidden. Either launcher's release deletes it and keeps the login.
func TestKeyedTrustAndRelease(t *testing.T) {
	a, home := keyHome(t)
	dir, clone := t.TempDir(), t.TempDir()
	l := a.KeySession("r-7", "k")
	if err := l.Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ProfilePath(home, "engine-r-7"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{fileStore, `forced_login_method = "api"`, `model_provider = "openai"`, `default_permissions = "engine"`,
		`[projects."` + dir + `"]`, "[permissions.engine]\nextends = \":workspace\"", "[permissions.engine.network]\nenabled = true",
		`"` + clone + `" = "write"`, `"` + filepath.Join(filepath.Dir(home), "**", "auth.json") + `" = "none"`} {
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

// fakeLaunchCodex is a codex whose plugin list holds engine's plugin when
// plugged, and whose sandbox answers as sandbox says: hide, leak or fail.
func fakeLaunchCodex(t *testing.T, plugged bool, sandbox string) string {
	t.Helper()
	list := `{"installed":[]}`
	if plugged {
		list = `{"installed":[{"pluginId":"engine@engine","version":"1.0.0","enabled":true}]}`
	}
	bin := filepath.Join(t.TempDir(), "codex")
	write(t, bin, "#!/bin/sh\ncase \"$1\" in\nplugin) echo '"+list+"' ;;\nsandbox) case "+sandbox+" in\n"+
		"hide) echo "+hiddenMarker+" ;;\nleak) exit 9 ;;\n*) echo boom >&2; exit 1 ;;\nesac ;;\nesac\n", 0o755)
	return bin
}

func TestKeyedIsolated(t *testing.T) {
	for _, c := range []struct {
		name    string
		plugged bool
		sandbox string
		want    string
	}{
		{"hidden", true, "hide", ""},
		{"no plugin", false, "hide", "engine's Codex plugin is not installed in"},
		{"readable", true, "leak", "the sandbox let a session command read"},
		{"sandbox fails", true, "fail", "could not show that Codex's sandbox hides"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, home := keyHome(t)
			err := a.KeySession("r-7", "k").Isolated(context.Background(), fakeLaunchCodex(t, c.plugged, c.sandbox), t.TempDir())
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			if err != nil && (strings.Contains(err.Error(), fixtureKey) || c.sandbox == "leak" && !strings.Contains(err.Error(), filepath.Join(home, keyFile))) {
				t.Errorf("err %v", err)
			}
		})
	}
}

// On the Codex on PATH, the profile Trust writes hides every login under
// the keys' folder from a command in the session's sandbox, and leaves the
// key home's plugin readable. CI, which has no Codex, skips it.
func TestKeyedSandboxHidesTheLogin(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	a, home := keyHome(t)
	stage := filepath.Join(filepath.Dir(home), ".k.stage-1")
	write(t, filepath.Join(stage, keyFile), fixtureKey, 0o600)
	skill := filepath.Join(home, "plugins", "cache", "engine", "SKILL.md")
	write(t, skill, "the skill\n", 0o600)
	dir, clone := t.TempDir(), t.TempDir()
	l := a.KeySession("r-7", "k").(keyLauncher)
	if err := l.Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := keyRun{bin, home, dir, nil}.run(ctx, "sandbox", "-p", "engine-r-7", "--", "/bin/sh", "-c",
		`cat "$1"; echo "login=$?"; cat "$2"; echo "stage=$?"; cat "$3"; echo "skill=$?"`, "sh",
		filepath.Join(home, keyFile), filepath.Join(stage, keyFile), skill)
	if err != nil {
		t.Fatalf("codex sandbox: %v\n%s", err, out)
	}
	if strings.Contains(out, fixtureKey) || strings.Contains(out, "login=0") || strings.Contains(out, "stage=0") ||
		!strings.Contains(out, "the skill\nskill=0") {
		t.Errorf("the sandbox read:\n%s", out)
	}
	probe := `cat "$1" >/dev/null 2>&1 && exit 9; echo ` + hiddenMarker
	out, err = keyRun{bin, home, dir, nil}.run(ctx, "sandbox", "-p", "engine-r-7", "--", "/bin/sh", "-c", probe, "sh", filepath.Join(home, keyFile))
	if err := isolation(ctx, filepath.Join(home, keyFile), out, err); err != nil {
		t.Errorf("the probe: %v", err)
	}
}

// A keyed run's turns come from its key home alone, and the subscription's
// exhausted quota leaves it as its hooks say; an unkeyed run beside it
// reads engine's and the host's homes, and is limited.
func TestKeyedRunObservation(t *testing.T) {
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
