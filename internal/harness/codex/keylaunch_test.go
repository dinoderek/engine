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
	"github.com/dinoderek/engine/internal/harness/harnesstest"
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
	caches := filepath.Join(a.env.Home, KeyCachesDir, "k")
	if !strings.HasSuffix(envs, "export CODEX_HOME="+hosts.ShellWord(home)+" GOCACHE="+hosts.ShellWord(caches+"/go-build")+
		" GOMODCACHE="+hosts.ShellWord(caches+"/go-mod")+" && ") || strings.Contains(envs, fixtureKey) {
		t.Fatalf("env %q", envs)
	}
	cmd := exec.Command("/bin/sh", "-c", envs+"env")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GOCACHE=/shared", "OPENAI_API_KEY=sk-inherited", "CODEX_API_KEY=sk-codex", "OPENAI_BASE_URL=http://elsewhere",
		"OPENAI_ORG_ID=org", "CODEX_HOME=/operator/codex", "CODEX_SANDBOX_NETWORK_DISABLED=1", "KEEP=me"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got []string
	for _, kv := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(kv, "OPENAI_") || strings.HasPrefix(kv, "CODEX_") || strings.HasPrefix(kv, "GOCACHE=") || kv == "KEEP=me" {
			got = append(got, kv)
		}
	}
	if want := []string{"CODEX_HOME=" + home, "GOCACHE=" + caches + "/go-build", "KEEP=me"}; !slices.Equal(sortStrings(got), want) {
		t.Errorf("the window kept %v, want %v", got, want)
	}
}

func sortStrings(s []string) []string { slices.Sort(s); return s }

// A keyed session never joins, runs embedded on its profile without
// bypassing hook trust, and its arguments hold no key; an unkeyed session's
// launch is as before.
func TestKeyedArgsAndJoin(t *testing.T) {
	a, _ := keyHome(t)
	l := a.KeySession("r-7", "k")
	if joined, warning := l.Join("codex", "codex"); joined || warning != "" {
		t.Errorf("join %v %q", joined, warning)
	}
	s := harness.Launch{Line: "codex", Dir: "/w", RunDir: "/r", Kickoff: "go", Unattended: true, Joined: true}
	if got, want := l.Args(s), " -c notice.hide_rate_limit_model_nudge=true -p engine-r-7 -- go"; got != want {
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

// keyTree is a worktree layout of engine's clone (harnesstest.Worktree),
// with no symbolic link in its paths.
func keyTree(t *testing.T) (clone, dir string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return harnesstest.Worktree(t, root)
}

// Trust writes the session's profile in the key home: the worktree trusted,
// the login fixed, no command allowed out of the sandbox, the worktree's
// files, the git data of a commit and the key's Go caches writable, what
// engine's git reads outside the sandbox read-only, and every login under
// the keys' folder hidden. Either launcher's release deletes it and keeps
// the login.
func TestKeyedTrustAndRelease(t *testing.T) {
	a, home := keyHome(t)
	clone, dir := keyTree(t)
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
		keyApproval, "[permissions.engine.network.domains]\n\"*\" = \"allow\"", "[features]\nnetwork_proxy = true",
		tomlEntry(filepath.Join(a.env.Home, KeyCachesDir, "k", "go-build"), "write"),
		tomlEntry(filepath.Join(a.env.Home, KeyCachesDir, "k", "go-mod"), "write"),
		tomlEntry(clone, "read"), tomlEntry(filepath.Dir(dir), "read"), tomlEntry(dir, "write"), tomlEntry(dir+"/.git", "read"),
		tomlEntry(clone+"/.git/objects", "write"), tomlEntry(clone+"/.git/refs", "write"), tomlEntry(clone+"/.git/logs", "write"),
		tomlEntry(clone+"/.git/worktrees/task-r-7", "write"), tomlEntry(clone+"/.git/worktrees/task-r-7/commondir", "read"),
		tomlEntry(clone+"/.git/worktrees/task-r-7/gitdir", "read"), tomlEntry(clone+"/.git/worktrees/task-r-8", "read"),
		tomlEntry(filepath.Dir(dir)+"/task-r-8", "read"),
		tomlEntry(filepath.Join(filepath.Dir(home), "**", "auth.json"), "none")} {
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

// engineHooksJSON is a hooks/list reply holding engine's plugin hook.
const engineHooksJSON = `{"id":ID,"result":{"data":[{"cwd":"/w","hooks":[{"key":"engine@engine:plugin.json#hooks[0]:stop:0:0",` +
	`"source":"plugin","pluginId":"engine@engine","sourcePath":"/p/plugin.json","currentHash":"sha256:aa/sha256:bb","enabled":true}],"errors":[]}]}}`

// noLayersJSON is a config/read reply with no project layer; a reply's ID
// is the request's.
const noLayersJSON = `{"id":ID,"result":{"config":{},"layers":[{"name":{"type":"user","file":"/h/config.toml"}}]}}`

// emptyHooksJSON is a hooks/list reply with no hook.
const emptyHooksJSON = `{"id":ID,"result":{"data":[{"cwd":"/w","hooks":[],"errors":[]}]}}`

// launchCodex is how the fake codex of fakeLaunchCodex answers.
type launchCodex struct {
	plugged        bool
	keyHooks, repo string // hooks/list replies in the key home and the folder's empty home
	repoConfig     string // the config/read reply there
	sandbox        string // hide, leak or fail
}

// fakeLaunchCodex is a codex whose plugin list holds engine's plugin when
// plugged, whose app-server reads config and lists hooks as c says (the
// key home is the one with a login), and whose sandbox answers as c.sandbox says and records
// its arguments beside it.
func fakeLaunchCodex(t *testing.T, c launchCodex) string {
	t.Helper()
	list := `{"installed":[]}`
	if c.plugged {
		list = `{"installed":[{"pluginId":"engine@engine","version":"1.0.0","enabled":true}]}`
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "key-hooks"), c.keyHooks+"\n", 0o600)
	write(t, filepath.Join(dir, "repo-hooks"), c.repo+"\n", 0o600)
	write(t, filepath.Join(dir, "repo-config"), c.repoConfig+"\n", 0o600)
	bin := filepath.Join(dir, "codex")
	write(t, bin, `#!/bin/sh
dir=$(dirname "$0")
case "$1" in
plugin) echo '`+list+`' ;;
app-server) while read -r l; do id=$(printf '%s' "$l" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p'); case "$l" in
  *'"id":1,'*) echo '{"id":1,"result":{}}' ;;
  *config/read*) sed "s/\"id\":ID/\"id\":$id/" "$dir/repo-config" ;;
  *hooks/list*) if [ -f "$CODEX_HOME/auth.json" ]; then f=key-hooks; else f=repo-hooks; fi; sed "s/\"id\":ID/\"id\":$id/" "$dir/$f" ;;
  esac; done ;;
sandbox) printf '%s\n' "$@" > "$dir/sandbox.args"; case `+c.sandbox+` in
  hide) echo `+hiddenMarker+` ;;
  leak) exit 9 ;;
  noproxy) exit 8 ;;
  *) echo boom >&2; exit 1 ;;
  esac ;;
esac
`, 0o755)
	return bin
}

func TestKeyedIsolated(t *testing.T) {
	ok := launchCodex{plugged: true, keyHooks: engineHooksJSON, repo: emptyHooksJSON, repoConfig: noLayersJSON, sandbox: "hide"}
	for _, c := range []struct {
		name string
		edit func(*launchCodex)
		want string
	}{
		{"hidden", func(*launchCodex) {}, ""},
		{"no plugin", func(c *launchCodex) { c.plugged = false }, "engine's Codex plugin is not installed in"},
		{"a repo hook", func(c *launchCodex) {
			c.repo = strings.Replace(engineHooksJSON, `"source":"plugin"`, `"source":"project"`, 1)
		},
			"the repo has Codex hooks (/p/plugin.json)"},
		{"another plugin's hook", func(c *launchCodex) {
			c.keyHooks = strings.Replace(engineHooksJSON, `"pluginId":"engine@engine"`, `"pluginId":"x@y"`, 1)
		},
			"the key home has a Codex hook that is not engine's"},
		{"a user hook", func(c *launchCodex) {
			c.keyHooks = strings.Replace(engineHooksJSON, `"source":"plugin"`, `"source":"user"`, 1)
		},
			"the key home has a Codex hook that is not engine's"},
		{"no engine hooks", func(c *launchCodex) { c.keyHooks = emptyHooksJSON }, "codex lists none of engine's hooks"},
		{"an unreadable hook", func(c *launchCodex) {
			c.repo = strings.Replace(emptyHooksJSON, `"errors":[]`, `"errors":[{"path":"/w/.codex/hooks.json"}]`, 1)
		},
			"codex could not read a hook"},
		{"no hook list", func(c *launchCodex) { c.repo = `{"id":ID,"error":{"message":"no"}}` }, "codex config/read and hooks/list for"},
		{"no key home hook list", func(c *launchCodex) { c.keyHooks = `{"id":ID,"error":{"message":"no"}}` }, "codex hooks/list in"},
		{"a repo config", func(c *launchCodex) {
			c.repoConfig = strings.Replace(noLayersJSON, `"layers":[`, `"layers":[{"name":{"type":"project","dotCodexFolder":"/w/.codex"}},`, 1)
		}, "the repo has Codex config (/w/.codex): a session on an API key runs none of a repo's"},
		{"no layers", func(c *launchCodex) { c.repoConfig = `{"id":ID,"result":{"config":{}}}` }, "codex config/read gave no layers"},
		{"readable", func(c *launchCodex) { c.sandbox = "leak" }, "the sandbox let a session command read"},
		{"sandbox fails", func(c *launchCodex) { c.sandbox = "fail" }, "could not show that Codex's sandbox hides"},
		{"no network proxy", func(c *launchCodex) { c.sandbox = "noproxy" }, "without its network proxy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, home := keyHome(t)
			l := a.KeySession("r-7", "k")
			clone, dir := keyTree(t)
			if err := l.Trust(dir, clone, false); err != nil {
				t.Fatal(err)
			}
			cc := ok
			c.edit(&cc)
			bin := fakeLaunchCodex(t, cc)
			err := l.Isolated(context.Background(), bin, dir, "codex -c model_reasoning_effort=high --sandbox workspace-write")
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			if err != nil && (strings.Contains(err.Error(), fixtureKey) || c.name == "readable" && !strings.Contains(err.Error(), filepath.Join(home, keyFile))) {
				t.Errorf("err %v", err)
			}
			if c.want == "" {
				checkIsolatedTrust(t, home, bin)
			}
		})
	}
}

// checkIsolatedTrust checks what a passing Isolated left: the profile
// trusts engine's hook, and the probe ran on the profile with the line's
// kept -c values and not its sandbox mode.
func checkIsolatedTrust(t *testing.T, home, bin string) {
	t.Helper()
	profile, _ := os.ReadFile(ProfilePath(home, "engine-r-7"))
	if !strings.Contains(string(profile), "[hooks.state.\"engine@engine:plugin.json#hooks[0]:stop:0:0\"]\ntrusted_hash = \"sha256:aa\"\ntrusted_content_hash = \"sha256:bb\"\n") {
		t.Errorf("the profile trusts no engine hook:\n%s", profile)
	}
	args, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "sandbox.args"))
	if !strings.Contains(string(args), "-p\nengine-r-7\n-c\nmodel_reasoning_effort=high\n--\n") || strings.Contains(string(args), "workspace-write") {
		t.Errorf("the probe ran with:\n%s", args)
	}
}

// On the Codex on PATH, the profile Trust writes, which Codex loads, hides every login under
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
	clone, dir := keyTree(t)
	cache := filepath.Join(a.env.Home, KeyCachesDir, "k", "go-build")
	if err := a.KeySession("r-7", "k").Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := keyRun{bin, home, dir, nil}.run(ctx, "sandbox", "-p", "engine-r-7", "--", "/bin/sh", "-c",
		`cat "$1"; echo "login=$?"; cat "$2"; echo "stage=$?"; cat "$3"; echo "skill=$?"; touch "$4/x"; echo "cache=$?"`, "sh",
		filepath.Join(home, keyFile), filepath.Join(stage, keyFile), skill, cache)
	if err != nil {
		t.Fatalf("codex sandbox: %v\n%s", err, out)
	}
	if strings.Contains(out, fixtureKey) || strings.Contains(out, "login=0") || strings.Contains(out, "stage=0") ||
		!strings.Contains(out, "the skill\nskill=0") || !strings.Contains(out, "cache=0") {
		t.Errorf("the sandbox read:\n%s", out)
	}
	login := filepath.Join(home, keyFile)
	out, err = keyRun{bin, home, dir, nil}.run(ctx, probeArgs("engine-r-7", []string{"sandbox_workspace_write.network_access=true"}, login)...)
	if err := isolation(ctx, login, out, err); err != nil {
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

// tomlEntry is a profile's filesystem entry giving path access.
func tomlEntry(path, access string) string { return TOMLString(path) + " = " + TOMLString(access) }
