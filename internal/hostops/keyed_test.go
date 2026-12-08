package hostops

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness/codex"
	"github.com/dinoderek/engine/internal/session"
)

// fixtureKey is a key no API accepts; a test fails where it shows up.
const fixtureKey = "sk-engine-fixture-7d1f0c"

// apiKeysTOML declares k for Codex on mac, a key for another host and one
// for another harness.
const apiKeysTOML = `
[api_keys.k]
hosts = ["mac"]
harnesses = ["codex"]

[api_keys.boxkey]
hosts = ["box"]
harnesses = ["codex"]

[api_keys.clkey]
hosts = ["mac"]
harnesses = ["claude"]
`

// keyedCodex is the host's pinned Codex for keyed spawns: its login status
// reports an API key, its plugin list holds engine's plugin, its app-server
// lists engine's hook in a home with a login and, in the folder's empty
// home, a hook or a config layer of the repo's when the file sandbox beside
// it says "hook" or "config",
// its sandbox answers the probe as that file says (hide or leak) and runs
// engine's own command, after recording it with its Codex home, as it is
// (but with no inherited key), and a session
// records its arguments, its environment and whether its home holds the
// login, then waits.
const keyedCodex = `#!/bin/sh
dir=$(dirname "$0")
mode=$(cat "$dir/sandbox")
hook='{"key":"K","source":"S","pluginId":"engine@engine","sourcePath":"/x/hooks.json","currentHash":"sha256:aa/sha256:bb","enabled":true}'
case "$1" in
login) echo "Logged in using an API key - sk-proj-***"; exit 0 ;;
plugin) echo '{"installed":[{"pluginId":"engine@engine","version":"1.0.0","enabled":true}]}'; exit 0 ;;
app-server) while read -r l; do id=$(printf '%s' "$l" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p'); case "$l" in
  *'"id":1,'*) echo '{"id":1,"result":{}}' ;;
  *config/read*) layer='{"name":{"type":"user"}}'
    [ "$mode" = config ] && layer='{"name":{"type":"project","dotCodexFolder":"/x/.codex"}}'
    echo '{"id":'"$id"',"result":{"config":{},"layers":['"$layer"']}}' ;;
  *hooks/list*) hooks=""
    if [ -f "$CODEX_HOME/auth.json" ]; then hooks=$(echo "$hook" | sed 's/"K"/"engine@engine:plugin.json#hooks[0]:stop:0:0"/; s/"S"/"plugin"/')
    elif [ "$mode" = hook ]; then hooks=$(echo "$hook" | sed 's/"S"/"project"/'); fi
    echo '{"id":'"$id"',"result":{"data":[{"cwd":"/w","hooks":['"$hooks"'],"errors":[]}]}}' ;;
  esac; done; exit 0 ;;
sandbox) case "$3" in engine-ops-*)
    printf '%s %s\n' "$CODEX_HOME" "$*" >> "$dir/contained"; [ -z "$OPENAI_API_KEY" ] || exit 7
    while [ "$1" != -- ]; do shift; done; shift; exec "$@" ;; esac
  if [ "$mode" = leak ]; then exit 9; fi; echo engine-key-hidden; exit 0 ;;
esac
for a in "$@"; do printf '%s\n' "$a"; done > "$dir/session.argv"
env > "$dir/session.env"
[ -f "$CODEX_HOME/auth.json" ] && echo found > "$dir/session.login"
exec sleep 60
`

// keyedHome is a home whose hosts.toml declares the keys, with the keyed
// Codex at ~/bin/codex and k enrolled, as engine key provision leaves it. It
// returns k's home.
func keyedHome(t *testing.T, h home, sandbox string) string {
	t.Helper()
	path := filepath.Join(h.dir, ".config", "engine", "hosts.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(data)+apiKeysTOML, 0o600)
	write(t, filepath.Join(h.dir, "bin", "codex"), keyedCodex, 0o755)
	write(t, filepath.Join(h.dir, "bin", "sandbox"), sandbox, 0o644)
	keyHome := filepath.Join(h.dir, codex.KeysDir, "k")
	write(t, filepath.Join(keyHome, "auth.json"), `{"auth_mode":"apikey","OPENAI_API_KEY":"`+fixtureKey+`"}`, 0o600)
	for _, dir := range []string{keyHome, filepath.Dir(keyHome)} {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return keyHome
}

func keyedRequest(key string) SpawnRequest {
	r := codexRequest(HandsOff)
	r.APIKeyName = key
	return r
}

// A key this host cannot run refuses the spawn before anything changes,
// naming the host and the key.
func TestSpawnKeyedRefusals(t *testing.T) {
	enrolled := func(t *testing.T, h home) { keyedHome(t, h, "hide") }
	cases := []spawnRefusal{
		{name: "undeclared", req: keyedRequest("nope"), setup: enrolled, want: `host mac cannot run a session on api key "nope": api key "nope" is not declared`},
		{name: "another host's", req: keyedRequest("boxkey"), setup: enrolled, want: `api key "boxkey" is not declared for this host, mac`},
		{name: "another harness's", req: keyedRequest("clkey"), setup: enrolled, want: `api key "clkey" is not declared for harness "codex"`},
		{name: "not a name", req: keyedRequest("../k"), setup: enrolled, want: `"../k" is not a key name`},
		{name: "no login", req: keyedRequest("k"), want: "auth.json: missing", setup: func(t *testing.T, h home) {
			if err := os.Remove(filepath.Join(keyedHome(t, h, "hide"), "auth.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "loose login", req: keyedRequest("k"), want: "auth.json: mode 0644, want 0600", setup: func(t *testing.T, h home) {
			if err := os.Chmod(filepath.Join(keyedHome(t, h, "hide"), "auth.json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		c.cause = CauseConfig
		t.Run(c.name, func(t *testing.T) { checkSpawnRefusal(t, c) })
	}
}

// When the isolation cannot hold, by the launch line, the repo or the
// sandbox, the spawn is a config refusal naming host and key; no window
// opens, a line it refuses makes no worktree, and what it made is gone, the
// login left as it was.
func TestSpawnKeyedRefusesWithoutIsolation(t *testing.T) {
	for _, c := range []struct{ name, sandbox, line, want string }{
		{"the sandbox reads the key", "leak", "", "the sandbox let a session command read"},
		{"a read-only line", "hide", "--sandbox read-only ", `sandbox mode is "read-only"`},
		{"an attached sandbox override", "hide", "-c=sandbox_mode=danger-full-access ", `sandbox mode is "danger-full-access"`},
		{"a flag it does not know", "hide", "--enable x ", "--enable is not an option a keyed session keeps"},
		{"a repo hook", "hook", "", "the repo has Codex hooks (/x/hooks.json)"},
		{"a repo config", "config", "", "the repo has Codex config (/x/.codex)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHome(t, "mac")
			h.clone(t)
			keyHome := keyedHome(t, h, c.sandbox)
			editHosts(`launch = "{bin} -c sandbox_workspace_write`, `launch = "{bin} `+c.line+`-c sandbox_workspace_write`)(t, h)
			login, _ := os.ReadFile(filepath.Join(keyHome, "auth.json"))
			git, tm := &gitFake{}, &tmuxFake{}
			d := spawnDeps(t, h, git.run, tm, nil)
			_, err := Spawn(d, keyedRequest("k"))
			var refused *RefusedError
			if !errors.As(err, &refused) || refused.Cause != CauseConfig || !strings.Contains(err.Error(), `host mac cannot run a session on api key "k"`) ||
				!strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), fixtureKey) {
				t.Fatalf("err %v", err)
			}
			if slices.ContainsFunc(tm.calls, func(c string) bool { return strings.HasPrefix(c, "new-") }) || git.added != "" {
				t.Errorf("a window opened or the worktree stayed: tmux %v, worktree %q", tm.calls, git.added)
			}
			if c.line != "" && slices.ContainsFunc(git.calls, func(c string) bool { return strings.Contains(c, "worktree add") }) {
				t.Errorf("a line it refuses made a worktree first: %v", git.calls)
			}
			if after, _ := os.ReadFile(filepath.Join(keyHome, "auth.json")); string(after) != string(login) {
				t.Errorf("the login changed: %s", after)
			}
			if left := slices.DeleteFunc(files(t, keyHome), func(f string) bool { return f == "auth.json" }); len(left) > 0 {
				t.Errorf("left in the key home: %v", left)
			}
			if _, err := os.Stat(filepath.Join(h.dir, session.RunsDir, request().RunID)); !os.IsNotExist(err) {
				t.Errorf("the run directory stayed: %v", err)
			}
		})
	}
}

// A keyed spawn on a real tmux server and real git: the window, its
// arguments and the run directory hold no key, run.json names it, and the
// login stays through a release and a second attempt.
func TestRealKeyedSpawn(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tm := privateTmux(t)
	h := newHome(t, "mac")
	keyHome := keyedHome(t, h, "hide")
	editHosts(`launch = "{bin} -c sandbox_workspace_write`, `launch = "{bin} --sandbox workspace-write -a on-request -c sandbox_workspace_write`)(t, h)
	// The tmux server's environment, which the window inherits.
	t.Setenv("OPENAI_API_KEY", "sk-inherited-host-key")
	t.Setenv("OPENAI_BASE_URL", "http://elsewhere.invalid")
	t.Setenv("CODEX_HOME", "/operator/codex")
	d := Deps{Run: realGit, Exec: session.Exec, Tmux: tm, Home: h.dir, Getenv: os.Getenv, Now: fixedNow,
		BaseURL: "file://" + bareRemote(t), JoinRemote: true}
	if _, err := SyncRepo(d, "o/r"); err != nil {
		t.Fatal(err)
	}
	for i, runID := range []string{"r-7-20260102T030405Z", "r-7-20260102T040405Z"} {
		req := keyedRequest("k")
		req.RunID, req.Resume = runID, i > 0
		got, err := Spawn(d, req)
		if err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
		argv := filepath.Join(h.dir, "bin", "session.argv")
		eventually(t, "the session to start", func() bool { _, err := os.Stat(filepath.Join(h.dir, "bin", "session.login")); return err == nil })
		checkKeyedWindow(t, h, keyHome, argv)
		if profile, err := os.ReadFile(codex.ProfilePath(keyHome, "engine-r-7")); err != nil ||
			!strings.Contains(string(profile), "[hooks.state.\"engine@engine:plugin.json#hooks[0]:stop:0:0\"]\ntrusted_hash = \"sha256:aa\"") {
			t.Errorf("the profile trusts no engine hook: %s, %v", profile, err)
		}
		if rec, err := session.ReadRecord(got.RunDir); err != nil || rec.APIKeyName != "k" {
			t.Errorf("run.json %+v, %v", rec, err)
		}
		noKeyIn(t, got.RunDir, got.Worktree)
		rel, err := Release(d, "r-7", RunEnded, "")
		if err != nil || rel.WorktreeKept || rel.Note != "" {
			t.Fatalf("attempt %d: release %+v, %v", i+1, rel, err)
		}
		contained := strings.Join(lines(t, filepath.Join(h.dir, "bin", "contained")), "\n")
		if want := keyHome + " sandbox -p engine-ops-r-7 -- git status --porcelain --ignore-submodules=none"; !strings.Contains(contained, want) ||
			i > 0 && !strings.Contains(contained, " -- git rev-parse HEAD") {
			t.Errorf("attempt %d: engine's git in the sandbox:\n%s", i+1, contained)
		}
		if data, err := os.ReadFile(filepath.Join(keyHome, "auth.json")); err != nil || !strings.Contains(string(data), fixtureKey) {
			t.Fatalf("attempt %d: the login after release: %v", i+1, err)
		}
		if _, err := os.Stat(codex.ProfilePath(keyHome, "engine-r-7")); !os.IsNotExist(err) {
			t.Errorf("attempt %d: the profile stayed: %v", i+1, err)
		}
		for _, f := range []string{"session.argv", "session.env", "session.login", "contained"} {
			_ = os.Remove(filepath.Join(h.dir, "bin", f))
		}
	}
}

// checkKeyedWindow reads what the fake session recorded: it ran in the key
// home, on its profile, without the line's sandbox mode, approval policy or
// a hook trust bypass, and with no inherited key, endpoint or home.
func checkKeyedWindow(t *testing.T, h home, keyHome, argv string) {
	t.Helper()
	args := strings.Join(lines(t, argv), " ")
	if !strings.Contains(args, "-p engine-r-7 --") || strings.Contains(args, "--sandbox") || strings.Contains(args, "hook-trust") || strings.Contains(args, "on-request") ||
		strings.Contains(args, "--remote") || strings.Contains(args, fixtureKey) || strings.Contains(args, "sk-inherited") {
		t.Errorf("argv %s", args)
	}
	for _, kv := range lines(t, filepath.Join(h.dir, "bin", "session.env")) {
		if strings.HasPrefix(kv, "OPENAI_") || strings.HasPrefix(kv, "CODEX_") && kv != "CODEX_HOME="+keyHome || strings.Contains(kv, fixtureKey) || strings.Contains(kv, "sk-inherited") {
			t.Errorf("the window has %s", kv)
		}
	}
}

// noKeyIn fails when a file under any of dirs holds the fixture key.
func noKeyIn(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		for _, f := range files(t, dir) {
			if data, err := os.ReadFile(filepath.Join(dir, f)); err == nil && strings.Contains(string(data), fixtureKey) {
				t.Errorf("%s holds the key", filepath.Join(dir, f))
			}
		}
	}
}

// A keyed refusal whose undo leaves the worktree behind is no refusal: it
// changed something, and says what to remove.
func TestSpawnKeyedRefusalThatLeavesAWorktree(t *testing.T) {
	h := newHome(t, "mac")
	h.clone(t)
	keyedHome(t, h, "leak")
	git := &gitFake{fail: map[string]error{"worktree remove": errors.New("busy")}}
	_, err := Spawn(spawnDeps(t, h, git.run, &tmuxFake{}, nil), keyedRequest("k"))
	var refused *RefusedError
	if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), `host mac cannot run a session on api key "k"`) ||
		!strings.Contains(err.Error(), "left in place") || strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err %v", err)
	}
}
