package hostops

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// ref is issue n of o/r, as owner/repo#n.
func ref(n int) string { return session.Ref{Repo: "o/r", Number: n}.String() }

// request is a spawn that would launch: task 7 of o/r, hands-off.
func request() SpawnRequest {
	return SpawnRequest{Repo: "o/r", Task: 7, Feature: ref(3), Mode: HandsOff, Tier: "deep", Model: "opus-x", Effort: "high",
		RunID: "r-7-20260102T030405Z", Kickoff: "Execute " + ref(7) + " with the engine executor, hands-off mode."}
}

func spawnDeps(t *testing.T, h home, git session.RunFunc, tm *tmuxFake, env map[string]string) Deps {
	t.Helper()
	return Deps{Run: git, Tmux: tm.tmux(), Home: h.dir, Getenv: func(k string) string { return env[k] }, Now: fixedNow}
}

func TestSpawn(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	clone := h.clone(t)
	git := &gitFake{}
	tm := &tmuxFake{windows: []string{"@1 %1 0 other"}}
	req := request()
	req.Heavy = true
	req.Title = "t7  · Fix\nthe tab" // the host cleans what it is sent
	got, err := Spawn(spawnDeps(t, h, git.run, tm, nil), req)
	if err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(h.dir, ".local/share/engine/runs/r-7-20260102T030405Z")
	worktree := clone + "-worktrees/engine-r-7"
	want := Spawned{Name: "r-7", Window: "@9", RunDir: runDir, Worktree: worktree, Branch: "engine/r-7", Attach: "tmux attach -t '=engine:@9'"}
	if got != want {
		t.Errorf("reply\n got %+v\nwant %+v", got, want)
	}
	// Spawn opens the clone sync-repo left; it never fetches.
	if slices.ContainsFunc(git.calls, func(c string) bool { return strings.Contains(c, "fetch") }) {
		t.Errorf("spawn fetched: %v", git.calls)
	}
	var rec session.Record
	data, err := os.ReadFile(filepath.Join(runDir, session.RecordFile))
	if err != nil || json.Unmarshal(data, &rec) != nil {
		t.Fatalf("run.json: %s, %v", data, err)
	}
	wantRec := session.Record{Schema: 1, RunID: "r-7-20260102T030405Z", Repo: "o/r", Task: ref(7), Feature: ref(3), Host: "mac",
		Harness: "claude", Tier: "deep", Model: "opus-x", Effort: "high", Mode: HandsOff, Heavy: true, Name: "r-7", Title: "t7 · Fix the tab", Tmux: "engine:@9",
		Branch: "engine/r-7", Worktree: worktree, PaneLog: filepath.Join(runDir, session.PaneLog), Spawned: fixedNow()}
	if rec != wantRec {
		t.Errorf("run.json\n got %+v\nwant %+v", rec, wantRec)
	}
	// The window's command quotes the launch line once more.
	title := hosts.ShellWord("t7 · Fix the tab")
	if want := strings.ReplaceAll("-n "+title+" --remote-control "+title, "'", `'\''`); !strings.Contains(tm.command, want) {
		t.Errorf("the launch does not title the session: %s", tm.command)
	}
	if trust, _ := os.ReadFile(filepath.Join(h.dir, ".claude.json")); !strings.Contains(string(trust), worktree) {
		t.Errorf("the worktree is not trusted: %s", trust)
	}
}

// TestLaunchCommand pins the window's command: the token from its file, the
// run directory, the harness, the unattended mark in hands-off mode only, the Claude
// config directory, the caller's model, and the kickoff after --.
func TestLaunchCommand(t *testing.T) {
	t.Parallel()
	cfg := filepath.Join(t.TempDir(), "cfg dir")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ configDir, mode string }{{"", HandsOff}, {cfg, HandsOff}, {"", Gated}} {
		h := newHome(t, "mac")
		h.clone(t)
		tm := &tmuxFake{}
		r := request()
		r.Mode, r.Model = c.mode, "opus-y"
		if _, err := Spawn(spawnDeps(t, h, (&gitFake{}).run, tm, map[string]string{"CLAUDE_CONFIG_DIR": c.configDir}), r); err != nil {
			t.Fatal(err)
		}
		script := ""
		script += `export ENGINE_RUN_DIR=` + filepath.Join(h.dir, ".local/share/engine/runs/r-7-20260102T030405Z") + ` && `
		script += `export ENGINE_HARNESS=claude && `
		if c.mode == HandsOff {
			script += `export ENGINE_UNATTENDED=1 && `
		} else {
			script += `unset ENGINE_UNATTENDED && `
		}
		plugin := filepath.Join(h.dir, ".claude/plugins/cache/engine")
		if c.configDir != "" {
			script += `export CLAUDE_CONFIG_DIR=` + hosts.ShellWord(cfg) + ` && `
			plugin = hosts.ShellWord(filepath.Join(cfg, "plugins/cache/engine"))
		} else {
			script += `unset CLAUDE_CONFIG_DIR && `
		}
		// The skill's directory is a working directory, /tmp is readable
		// only, and -- keeps the variadic options from taking the kickoff.
		script += `exec ` + h.bin + ` --permission-mode auto --model opus-y --effort high -n r-7 --remote-control r-7 ` +
			`--add-dir ` + plugin + ` --allowedTools 'Read(//tmp/**)' 'Read(//private/tmp/**)' --settings '{"statusLine":{"type":"command","command":"engine hook statusline --harness claude"}}' -- ` +
			`'Execute ` + ref(7) + ` with the engine executor, hands-off mode.'`
		if want := "exec /bin/sh -c " + hosts.ShellWord(script); tm.command != want {
			t.Errorf("command\n got %s\nwant %s", tm.command, want)
		}
	}
}

// A host's path goes first on the session's PATH, expanded, before anything
// else the window command sets.
func TestLaunchCommandPutsTheHostPathFirst(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	h.clone(t)
	cfg := filepath.Join(h.dir, ".config", "engine", "hosts.toml")
	data, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	write(t, cfg, strings.Replace(string(data), `capabilities = ["macos"]`, `capabilities = ["macos"]`+"\npath = [\"~/.local/share/mise/shims\", \"/opt/my bin\"]", 1), 0o600)
	tm := &tmuxFake{}
	if _, err := Spawn(spawnDeps(t, h, (&gitFake{}).run, tm, nil), request()); err != nil {
		t.Fatal(err)
	}
	want := "exec /bin/sh -c " + hosts.ShellWord(`export PATH=`+filepath.Join(h.dir, ".local/share/mise/shims")+`:'/opt/my bin':"$PATH" && export ENGINE_RUN_DIR=`)
	if !strings.HasPrefix(tm.command, strings.TrimSuffix(want, "'")) {
		t.Errorf("command\n got %s\nwant it to start %s", tm.command, want)
	}
}

func TestSpawnRefusalsChangeNothing(t *testing.T) {
	t.Parallel()
	with := func(edit func(*SpawnRequest)) SpawnRequest { r := request(); edit(&r); return r }
	cases := []spawnRefusal{
		{name: "bad repo", req: with(func(r *SpawnRequest) { r.Repo = "o" }), want: `want owner/repo, got "o"`},
		{name: "everything else wrong", req: SpawnRequest{Repo: "o/r", Tier: "huge", Feature: "x", RunID: "../x"},
			want: `task number must be positive, got 0; unknown mode "": want hands-off or gated; a model and an effort are required; ` +
				`the kickoff is empty; unknown tier "huge": want deep, standard or light; feature: want owner/repo#n, got "x"; run id "../x"`},
		{name: "bad feature", req: with(func(r *SpawnRequest) { r.Feature = "o/r" }), want: "feature: "},
		{name: "bad run id", req: with(func(r *SpawnRequest) { r.RunID = "a/b" }), want: `run id "a/b"`},
		{name: "another session's run id", req: with(func(r *SpawnRequest) { r.RunID = "r-8-20260102T030405Z" }), want: "is not a run of r-7"},
		{name: "a run id in use", setup: func(t *testing.T, h home) {
			write(t, filepath.Join(h.dir, session.RunsDir, "r-7-20260102T030405Z", session.RecordFile), "{}\n", 0o644)
		}, want: "run r-7-20260102T030405Z already has a run record"},
		{name: "a leftover run directory beside a window of its name", windows: []string{"@1 %1 1 r-7"}, setup: func(t *testing.T, h home) {
			write(t, filepath.Join(h.dir, session.RunsDir, "r-7-20260102T030405Z", session.PaneLog), "x\n", 0o644)
		}, want: "already has a window r-7"},
		// The host's own setup refuses with cause config; the rest are transient.
		{name: "no hosts.toml", setup: remove(".config/engine/hosts.toml"), want: "read host config", cause: CauseConfig},
		{name: "no host entry", host: "ghost", want: "ghost", cause: CauseConfig},
		{name: "a harness with no adapter", req: with(func(r *SpawnRequest) { r.Harness = "nope" }), want: `unknown harness "nope"`, cause: CauseConfig},
		{name: "host does not run claude", host: "box", want: "host box does not run claude", cause: CauseConfig},
		{name: "a bin path that cannot resolve", setup: editHosts(`claude = "~/bin/claude"`, `claude = "bin/claude"`), want: `want an absolute path`, cause: CauseConfig},
		{name: "no harness binary", setup: remove("bin/claude"), want: "is not an executable claude binary (hosts.toml, host mac, bin): it does not exist", cause: CauseConfig},
		{name: "a directory for the harness binary", setup: replaceBin(dirBin), want: "claude binary (hosts.toml, host mac, bin): it is a directory", cause: CauseConfig},
		{name: "a harness binary that is not executable", setup: replaceBin(plainBin), want: "claude binary (hosts.toml, host mac, bin): it is not executable", cause: CauseConfig},
		{name: "window exists", windows: []string{"@1 %1 0 r-7"}, want: "already has a window r-7"},
		{name: "branch exists", git: &gitFake{branch: true}, want: "branch engine/r-7 already exists"},
		{name: "no clone", setup: func(t *testing.T, h home) {
			if err := os.RemoveAll(filepath.Join(h.dir, ".local")); err != nil {
				t.Fatal(err)
			}
		}, want: "sync it first"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { checkSpawnRefusal(t, c) })
	}
}

// spawnRefusal is one way spawn must refuse. Empty fields take the defaults
// of a spawn that would launch: host mac, request().
type spawnRefusal struct {
	name    string
	host    string
	req     SpawnRequest
	windows []string
	git     *gitFake
	setup   func(t *testing.T, h home)
	want    string
	avoid   string
	// cause is the refusal's cause; empty is CauseTransient.
	cause string
}

// checkSpawnRefusal wants a refusal that wrote no file, made only git's and
// tmux's reads, and says nothing changed.
func checkSpawnRefusal(t *testing.T, c spawnRefusal) {
	t.Helper()
	if c.host == "" {
		c.host = "mac"
	}
	if c.req.Repo == "" {
		c.req = request()
	}
	h := newHome(t, c.host)
	h.clone(t)
	if c.setup != nil {
		c.setup(t, h)
	}
	before := files(t, h.dir)
	tm := &tmuxFake{windows: c.windows}
	git := c.git
	if git == nil {
		git = &gitFake{}
	}
	_, err := Spawn(spawnDeps(t, h, git.run, tm, nil), c.req)
	var refused *RefusedError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.want) || !strings.HasSuffix(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v, want a refusal containing %q", err, c.want)
	}
	if want := cmp.Or(c.cause, CauseTransient); refused.Cause != want {
		t.Errorf("cause %q, want %q", refused.Cause, want)
	}
	if c.avoid != "" && strings.Contains(err.Error(), c.avoid) {
		t.Error("the refusal exposed credential content")
	}
	if after := files(t, h.dir); !slices.Equal(before, after) {
		t.Errorf("files changed:\nbefore %v\nafter  %v", before, after)
	}
	if slices.ContainsFunc(git.calls, func(c string) bool {
		return !strings.Contains(c, "symbolic-ref") && !strings.Contains(c, "worktree list") && !strings.Contains(c, "rev-parse --verify") && !strings.Contains(c, "config --get") &&
			!strings.Contains(c, "merge-base --is-ancestor")
	}) {
		t.Errorf("a refusal ran %v", git.calls)
	}
	tm.readOnly(t)
}

// editHosts replaces old with new in the home's hosts.toml.
func editHosts(old, new string) func(*testing.T, home) {
	return func(t *testing.T, h home) {
		t.Helper()
		path := filepath.Join(h.dir, ".config", "engine", "hosts.toml")
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), old) {
			t.Fatalf("hosts.toml lacks %q: %v", old, err)
		}
		write(t, path, strings.Replace(string(data), old, new, 1), 0o600)
	}
}

// replaceBin puts what put makes at the home's claude binary.
func replaceBin(put func(t *testing.T, path string)) func(*testing.T, home) {
	return func(t *testing.T, h home) {
		t.Helper()
		if err := os.Remove(h.bin); err != nil {
			t.Fatal(err)
		}
		put(t, h.bin)
	}
}

func dirBin(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func plainBin(t *testing.T, path string) { t.Helper(); write(t, path, "not a program\n", 0o644) }

func remove(rel string) func(*testing.T, home) {
	return func(t *testing.T, h home) {
		t.Helper()
		if err := os.Remove(filepath.Join(h.dir, rel)); err != nil {
			t.Fatal(err)
		}
	}
}

// A failure before or while the worktree is made says what failed.
func TestSpawnFailuresSayWhatFailed(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	h.clone(t)
	tm := &tmuxFake{fail: errors.New("tmux died")}
	tm.windows = []string{}
	d := spawnDeps(t, h, (&gitFake{}).run, tm, nil)
	if _, err := Spawn(d, request()); err == nil || !strings.Contains(err.Error(), "cannot list the tmux windows") {
		t.Errorf("tmux down before anything changed: %v", err)
	}
	git := &gitFake{fail: map[string]error{"worktree add": errors.New("disk full")}}
	if _, err := Spawn(spawnDeps(t, h, git.run, &tmuxFake{}, nil), request()); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("worktree add failed: %v", err)
	}
	// The trust file is a directory, so Claude's config cannot be written.
	if err := os.MkdirAll(filepath.Join(h.dir, ".claude.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	git = &gitFake{}
	_, err := Spawn(spawnDeps(t, h, git.run, &tmuxFake{}, nil), request())
	if err == nil || !strings.Contains(err.Error(), "trust ") || !slices.ContainsFunc(git.calls, func(c string) bool { return strings.Contains(c, "worktree remove --force") }) {
		t.Errorf("trust failed: %v, git %v", err, git.calls)
	}
}

func TestSpawnNamesTheHeadOfABranchAnEarlierAttemptLeft(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	h.clone(t)
	// The first attempt made the branch, with a commit, and never opened a
	// window: the coordinator sends no resume.
	git := &gitFake{branch: true, mark: "r-7-a1"}
	tm := &tmuxFake{windows: []string{"@1 %1 0 other"}}
	got, err := Spawn(spawnDeps(t, h, git.run, tm, nil), request())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tm.command, "engine/r-7 is at def, where an earlier attempt left it") || got.Branch != "engine/r-7" {
		t.Errorf("the kickoff does not name the branch head: %s", tm.command)
	}
	if !slices.Contains(git.calls, "git config branch.engine/r-7.engineRun r-7-20260102T030405Z") {
		t.Errorf("the branch is not marked as this run's: %v", git.calls)
	}
}

func TestAdoptedKickoff(t *testing.T) {
	t.Parallel()
	fresh := session.Worktree{Branch: "engine/r-7", Created: true, NewBranch: true}
	if got := adoptedKickoff("go", fresh); got != "go" {
		t.Errorf("a new branch changed the kickoff: %q", got)
	}
	adopted := session.Worktree{Branch: "engine/r-7", Adopted: true, Head: "abc123"}
	if got := adoptedKickoff("go", adopted); !strings.HasPrefix(got, "go The task's branch engine/r-7 is at abc123") {
		t.Errorf("kickoff %q", got)
	}
	if got := adoptedKickoff("go", adopted); strings.Contains(got, "index.lock") {
		t.Errorf("a worktree with no stale lock notes one: %q", got)
	}
	stale := adopted
	stale.StaleLock = true
	if got := adoptedKickoff("go", stale); !strings.HasSuffix(got, "was removed before resuming.") || !strings.Contains(got, ".git/index.lock") {
		t.Errorf("the kickoff does not note the removed stale lock: %q", got)
	}
}

// A session started without a scope of its own still runs, and the reply
// says what that costs.
func TestSpawnWarnsOfAStartWithoutAScope(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	h.clone(t)
	tm := &tmuxFake{scopeErr: errors.New("Failed to connect to user scope bus")}
	got, err := Spawn(spawnDeps(t, h, (&gitFake{}).run, tm, nil), request())
	want := "the tmux session engine was created without its own systemd scope, so a tmux server it started dies with the unit that started it: Failed to connect to user scope bus"
	if err != nil || got.Window != "@9" || got.Warning != want {
		t.Errorf("reply %+v, %v; want the warning %q", got, err, want)
	}
	scoped := slices.IndexFunc(tm.calls, func(c string) bool { return strings.HasPrefix(c, "systemd-run --user --scope") })
	plain := slices.IndexFunc(tm.calls, func(c string) bool { return strings.HasPrefix(c, "new-session") })
	if scoped < 0 || plain < scoped {
		t.Errorf("the plain start follows the refused scoped one: %v", tm.calls)
	}
}
