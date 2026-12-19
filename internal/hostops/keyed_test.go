package hostops

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
// reports an API key, and a session records its arguments, its environment
// and whether its home holds the login, then waits.
const keyedCodex = `#!/bin/sh
dir=$(dirname "$0")
case "$1" in
login) echo "Logged in using an API key - sk-proj-***"; exit 0 ;;
esac
for a in "$@"; do printf '%s\n' "$a"; done > "$dir/session.argv"
env > "$dir/session.env"
[ -f "$CODEX_HOME/auth.json" ] && echo found > "$dir/session.login"
printf '%s\n' 'provider-fixture: ` + fixtureKey + `'
exec sleep 60
`

// keyedHome is a home whose hosts.toml declares the keys, with the keyed
// Codex at ~/bin/codex and k enrolled, as engine key provision leaves it. It
// returns k's home.
func keyedHome(t *testing.T, h home) string {
	t.Helper()
	path := filepath.Join(h.dir, ".config", "engine", "hosts.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(data)+apiKeysTOML, 0o600)
	write(t, filepath.Join(h.dir, "bin", "codex"), keyedCodex, 0o755)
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
	t.Parallel()
	enrolled := func(t *testing.T, h home) { keyedHome(t, h) }
	cases := []spawnRefusal{
		{name: "undeclared", req: keyedRequest("nope"), setup: enrolled, want: `host mac cannot run a session on api key "nope": api key "nope" is not declared`},
		{name: "another host's", req: keyedRequest("boxkey"), setup: enrolled, want: `api key "boxkey" is not declared for this host, mac`},
		{name: "another harness's", req: keyedRequest("clkey"), setup: enrolled, want: `api key "clkey" is not declared for harness "codex"`},
		{name: "not a name", req: keyedRequest("../k"), setup: enrolled, want: `"../k" is not a key name`},
		{name: "alternate route", req: keyedRequest("k"), want: `host mac cannot run a session on api key "k": hosts.toml launch option --oss`, setup: func(t *testing.T, h home) {
			enrolled(t, h)
			editHosts(`launch = "{bin} -c sandbox_workspace_write`, `launch = "{bin} --oss -c sandbox_workspace_write`)(t, h)
		}},
		{name: "malformed login", req: keyedRequest("k"), want: "is not an API key login", avoid: fixtureKey, setup: func(t *testing.T, h home) {
			write(t, filepath.Join(keyedHome(t, h), "auth.json"), `{"auth_mode":"`+fixtureKey+`"}`, 0o600)
		}},
		{name: "no login", req: keyedRequest("k"), want: "auth.json: missing", setup: func(t *testing.T, h home) {
			if err := os.Remove(filepath.Join(keyedHome(t, h), "auth.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "loose login", req: keyedRequest("k"), want: "auth.json: mode 0644, want 0600", setup: func(t *testing.T, h home) {
			if err := os.Chmod(filepath.Join(keyedHome(t, h), "auth.json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		c.cause = CauseConfig
		t.Run(c.name, func(t *testing.T) { checkSpawnRefusal(t, c) })
	}
}

// A keyed spawn on a real tmux server and real git: the session runs the
// host's line in the key home, the window, its arguments and the run
// directory hold no key, run.json names it, and the login stays through a
// release and a second attempt.
// Serial: it sets the API key variables the tmux server's windows inherit.
func TestRealKeyedSpawn(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tm := privateTmux(t)
	h := newHome(t, "mac")
	keyHome := keyedHome(t, h)
	editHosts(`launch = "{bin} -c sandbox_workspace_write`, `launch = "{bin} --sandbox workspace-write -a on-request -c model_provider=alternate -c sandbox_workspace_write`)(t, h)
	// The tmux server's environment, which the window inherits.
	t.Setenv("OPENAI_API_KEY", "sk-inherited-host-key")
	t.Setenv("OPENAI_BASE_URL", "http://elsewhere.invalid")
	t.Setenv("CODEX_HOME", "/operator/codex")
	now := fixedNow()
	d := Deps{Run: realGit, Exec: session.Exec, Tmux: tm, Home: h.dir, Getenv: os.Getenv, Now: func() time.Time { return now },
		BaseURL: "file://" + bareRemote(t), JoinRemote: true}
	if _, err := SyncRepo(d, "o/r"); err != nil {
		t.Fatal(err)
	}
	writeRun(t, h, session.Record{RunID: "r-7-old", Name: "r-7", Harness: Codex, Tmux: "engine:@99", Spawned: fixedNow().Add(-time.Hour)})
	runTmux := tm.Run
	for i, runID := range []string{"r-7-20260102T030405Z", "r-7-20260102T040405Z"} {
		tm.Run = pollWhileKeyedWindowStarts(t, d, runTmux, runID, &now)
		req := keyedRequest("k")
		req.RunID, req.Resume = runID, i > 0
		got, err := Spawn(d, req)
		if err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
		argv := filepath.Join(h.dir, "bin", "session.argv")
		eventually(t, "the session to start", func() bool { _, err := os.Stat(filepath.Join(h.dir, "bin", "session.login")); return err == nil })
		checkKeyedWindow(t, h, keyHome, argv)
		checkKeyedRecord(t, got.RunDir)
		eventually(t, "the fixture provider output in tmux", func() bool {
			screen, err := tm.Capture(got.Window, ScreenLines)
			return err == nil && strings.Contains(screen, "provider-fixture: "+fixtureKey)
		})
		if _, err := os.Stat(filepath.Join(got.RunDir, session.PaneLog)); !os.IsNotExist(err) {
			t.Fatalf("a keyed launch has a pane log: %v", err)
		}
		noKeyIn(t, got.RunDir, got.Worktree)
		rel, err := Release(d, "r-7", RunEnded, "")
		if err != nil || rel.WorktreeKept || rel.Note != "" {
			t.Fatalf("attempt %d: release %+v, %v", i+1, rel, err)
		}
		if data, err := os.ReadFile(filepath.Join(keyHome, "auth.json")); err != nil || !strings.Contains(string(data), fixtureKey) {
			t.Fatalf("attempt %d: the login after release: %v", i+1, err)
		}
		if _, err := os.Stat(codex.ProfilePath(keyHome, "engine-r-7")); !os.IsNotExist(err) {
			t.Errorf("attempt %d: the profile stayed: %v", i+1, err)
		}
		for _, f := range []string{"session.argv", "session.env", "session.login"} {
			_ = os.Remove(filepath.Join(h.dir, "bin", f))
		}
	}
}

// pollWhileKeyedWindowStarts runs status after the pane command begins,
// while Spawn is still awaiting tmux and cannot have recorded its target.
func pollWhileKeyedWindowStarts(t *testing.T, d Deps, run session.Runner, runID string, now *time.Time) session.Runner {
	t.Helper()
	return func(name string, args ...string) (string, error) {
		out, err := run(name, args...)
		if err != nil || !slices.Contains(args, "respawn-pane") {
			return out, err
		}
		dir, err := session.RunDir(d.Home, runID)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := session.ReadRecord(dir)
		if err != nil || rec.APIKeyName != "k" || rec.Tmux != "engine:" {
			t.Fatalf("pre-launch record: %+v, %v", rec, err)
		}
		early := session.HarnessState{State: session.StateWaiting, SessionID: "early-auth", TurnID: "early-turn", At: rec.Spawned.Add(time.Second)}
		if err := session.WriteHarnessState(dir, early); err != nil {
			t.Fatal(err)
		}
		*now = early.At.Add(time.Second)
		eventually(t, "raw fixture text during startup", func() bool {
			screen, err := d.Tmux.Capture("r-7", ScreenLines)
			return err == nil && strings.Contains(screen, fixtureKey)
		})
		statusDeps := withCodex(d, codex.Options{
			Quota: func(context.Context, string, string) (json.RawMessage, error) { return nil, nil },
			Turns: func(context.Context, string, string, []string) (map[string]json.RawMessage, error) { return nil, nil },
		})
		st, err := ReadStatus(statusDeps)
		if err != nil || len(st.Windows) != 1 || st.Windows[0].APIKeyName != "k" || st.Windows[0].Screen != "" {
			t.Fatalf("status during keyed startup: %+v, %v", st.Windows, err)
		}
		return out, nil
	}
}

func checkKeyedRecord(t *testing.T, dir string) {
	t.Helper()
	rec, err := session.ReadRecord(dir)
	if err != nil || rec.APIKeyName != "k" || rec.PaneLog != "" || rec.Tmux == "engine:" {
		t.Fatalf("run.json %+v, %v", rec, err)
	}
	early, ok := session.ReadHarnessState(dir)
	if !ok || !early.At.After(rec.Spawned) {
		t.Fatalf("final record advanced spawn time %s past the early hook at %s", rec.Spawned, early.At)
	}
}

// checkKeyedWindow reads what the fake session recorded: it ran in the key
// home, embedded on its profile with the host's line, and with no inherited
// key, endpoint or home.
func checkKeyedWindow(t *testing.T, h home, keyHome, argv string) {
	t.Helper()
	args := strings.Join(lines(t, argv), " ")
	if !strings.Contains(args, "--sandbox workspace-write -a on-request") || !strings.Contains(args, "-p engine-r-7 --dangerously-bypass-hook-trust --") ||
		strings.Contains(args, "--remote") || strings.Contains(args, fixtureKey) || strings.Contains(args, "sk-inherited") {
		t.Errorf("argv %s", args)
	}
	if override := strings.Index(args, `-c model_provider="openai"`); override < 0 || override <= strings.Index(args, "-c model_provider=alternate") {
		t.Errorf("the named route must follow the host provider: %s", args)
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
