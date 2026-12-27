package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const testHook = "/home/u/.local/share/engine/session-shell.bash"

func scopedWindow() Window {
	return Window{Name: "boga3-412", RunID: "boga3-412-a7", Dir: "/w", Command: "exec claude --name 'boga3 412'"}
}

func TestPaneScriptRunsTheCommandInItsScope(t *testing.T) {
	t.Parallel()
	got := (&Tmux{PaneScope: true}).paneScript(scopedWindow(), testHook)
	runner := `/bin/sh -c 'c=$ENGINE_PANE_COMMAND; unset ENGINE_PANE_COMMAND; eval "$c"'`
	for _, want := range []string{
		"systemd-run --help 2>/dev/null | grep -q -e --expand-environment && engine_expand=--expand-environment=no",
		`ENGINE_PANE_COMMAND='exec claude --name '\''boga3 412'\'''; export ENGINE_PANE_COMMAND`,
		`grep -qs '/user@[0-9]*\.service/' /proc/self/cgroup && systemd-run --user --scope --quiet --collect $engine_expand -p OOMPolicy=continue true >/dev/null 2>&1`,
		"then exec systemd-run --user --scope --quiet $engine_expand --unit=engine-boga3-412-a7.scope '--description=engine session boga3-412' -p OOMPolicy=continue " + runner + "; fi",
		"; exec " + runner,
		`read -r engine_adj </proc/self/oom_score_adj || engine_adj=0; engine_adj=$((engine_adj + 300)); [ "$engine_adj" -le 1000 ] || engine_adj=1000`,
		`[ -n "${ENGINE_CHILD_OOM_SCORE_ADJ+x}" ] || export ENGINE_BASH_ENV="${BASH_ENV-}"`,
		"export ENGINE_PANE_PID=$$ ENGINE_CHILD_OOM_SCORE_ADJ=$engine_adj BASH_ENV='" + testHook + "'",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the script lacks\n%s\nin\n%s", want, got)
		}
	}
	// The command is quoted once in the script, which tmux gets quoted once
	// more: a long kickoff stays well inside tmux's command limit.
	if n := strings.Count(got, "claude --name"); n != 1 {
		t.Errorf("the command appears %d times, want once:\n%s", n, got)
	}
	if strings.Index(got, "BASH_ENV=") > strings.Index(got, "systemd-run") {
		t.Errorf("the shells' OOM score is set before the command starts:\n%s", got)
	}
}

func TestPaneScriptWithoutAHookOrAUnitName(t *testing.T) {
	t.Parallel()
	w := scopedWindow()
	w.RunID = ""
	got := (&Tmux{PaneScope: true}).paneScript(w, "")
	if strings.Contains(got, "BASH_ENV") || strings.Contains(got, "oom_score_adj") || strings.Contains(got, "--unit") {
		t.Errorf("no hook and no unit name:\n%s", got)
	}
	if !strings.Contains(got, "-p OOMPolicy=continue /bin/sh -c 'c=$ENGINE_PANE_COMMAND") {
		t.Errorf("the scope still keeps the pane on an OOM kill:\n%s", got)
	}
}

func TestPaneCommandIsUnchangedWithoutAPaneScope(t *testing.T) {
	t.Parallel()
	w := scopedWindow()
	if got := (&Tmux{}).paneCommand(w, testHook); got != w.Command {
		t.Errorf("got %q", got)
	}
	w.RunID = ""
	if got := (&Tmux{PaneScope: true}).paneCommand(w, testHook); got != w.Command {
		t.Errorf("a window with no run ID, not a session's, runs as it is: %q", got)
	}
	w = scopedWindow()
	if got := (&Tmux{PaneScope: true}).paneCommand(w, testHook); !strings.HasPrefix(got, "exec /bin/sh -c '") {
		t.Errorf("the scoped command runs under /bin/sh: %q", got)
	}
}

func TestPaneUnit(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]string{
		"boga3-412-a7": "engine-boga3-412-a7.scope",
		"":             "",
		"has space":    "",
		"-leading":     "",
		"a/b":          "",
	} {
		if got := PaneUnit(id); got != want {
			t.Errorf("PaneUnit(%q) = %q, want %q", id, got, want)
		}
	}
}

// Only a Linux host booted with systemd scopes its panes: macOS launches are
// unchanged.
func TestSystemdHost(t *testing.T) {
	t.Parallel()
	isDir := func(string) (os.FileInfo, error) { return dirInfo{}, nil }
	missing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	for _, tc := range []struct {
		name string
		goos string
		stat func(string) (os.FileInfo, error)
		want bool
	}{
		{"linux with systemd", "linux", isDir, true},
		{"linux without systemd", "linux", missing, false},
		{"macOS", "darwin", isDir, false},
	} {
		if got := systemdHost(tc.goos, tc.stat); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	if New().PaneScope != systemdHost(runtime.GOOS, os.Stat) {
		t.Error("New decides the pane scope for this host")
	}
}

func TestOpenScopesTheWindowsCommand(t *testing.T) {
	t.Parallel()
	tm, f := newFake(t)
	tm.PaneScope = true
	tm.Home = t.TempDir()
	w := window(t)
	w.RunID = "boga3-412-a7"
	if _, err := tm.Open(w); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(tm.Home, TmuxLockDir, ShellHookFile)
	if data, err := os.ReadFile(hook); err != nil || string(data) != shellHook {
		t.Errorf("the hook file holds %q, %v", data, err)
	}
	want := "tmux respawn-pane -k -t %1 -c " + w.Dir + " " + tm.paneCommand(w, hook)
	if !strings.Contains(f.dump(), want) {
		t.Errorf("respawn-pane runs the scoped command:\n%s", f.dump())
	}
}

func TestOpenFailsWhenTheHookCannotBeWritten(t *testing.T) {
	t.Parallel()
	tm, f := newFake(t)
	tm.PaneScope = true
	tm.Home = t.TempDir()
	if err := os.WriteFile(filepath.Join(tm.Home, ".local"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w := window(t)
	w.RunID = "boga3-412-a7"
	if _, err := tm.Open(w); err == nil {
		t.Fatal("Open succeeded")
	}
	if strings.Contains(f.dump(), "new-session") {
		t.Errorf("no window opens:\n%s", f.dump())
	}
}

// shellAdj runs script in a bash that reads the hook, with env, and returns
// what it prints.
func shellAdj(t *testing.T, script string, env ...string) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("oom_score_adj is Linux's")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	hook := filepath.Join(t.TempDir(), ShellHookFile)
	if err := os.WriteFile(hook, []byte(shellHook), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "-euc", script)
	// A later entry wins: the session this test runs in may set these.
	cmd.Env = append(os.Environ(), append([]string{"BASH_ENV=" + hook, "ENGINE_BASH_ENV=", "ENGINE_CHILD_OOM_SCORE_ADJ=", "ENGINE_PANE_PID="}, env...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

func ownAdj(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile("/proc/self/oom_score_adj")
	if err != nil {
		t.Skip("no /proc/self/oom_score_adj")
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestShellHookRaisesTheShellsOOMScore(t *testing.T) {
	t.Parallel()
	base := ownAdj(t)
	if base >= 1000 {
		t.Skip("this process already has the highest OOM score")
	}
	target := strconv.Itoa(base + 1)
	if got := shellAdj(t, "cat /proc/self/oom_score_adj", "ENGINE_CHILD_OOM_SCORE_ADJ="+target); strings.TrimSpace(got) != target {
		t.Errorf("a shell runs at %q, want %s with nothing printed", got, target)
	}
}

func TestShellHookNeverLowersTheScore(t *testing.T) {
	t.Parallel()
	base := ownAdj(t)
	want := strconv.Itoa(base)
	for _, target := range []string{strconv.Itoa(base - 1), "not-a-number", ""} {
		if got := shellAdj(t, "cat /proc/self/oom_score_adj", "ENGINE_CHILD_OOM_SCORE_ADJ="+target); strings.TrimSpace(got) != want {
			t.Errorf("target %q: a shell runs at %q, want %s with nothing printed", target, got, want)
		}
	}
}

func TestShellHookReadsTheSessionsOwnBashEnv(t *testing.T) {
	t.Parallel()
	own := filepath.Join(t.TempDir(), "own.bash")
	if err := os.WriteFile(own, []byte("OWN=read\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := shellAdj(t, `echo "$OWN"`, "ENGINE_BASH_ENV="+own); got != "read\n" {
		t.Errorf("got %q", got)
	}
}

func TestShellHookIgnoresAMissingBashEnv(t *testing.T) {
	t.Parallel()
	if got := shellAdj(t, "echo ran", "ENGINE_BASH_ENV="+filepath.Join(t.TempDir(), "gone.bash")); got != "ran\n" {
		t.Errorf("got %q", got)
	}
}

// A session opened inside another, with its hook at another path, reads the
// original BASH_ENV once and raises its shells' score.
func TestNestedSessionsReadTheOriginalBashEnvOnce(t *testing.T) {
	t.Parallel()
	base := ownAdj(t)
	if base > 1000-childOOMRaise {
		t.Skip("no room to raise this process's OOM score")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	outer, inner, own := filepath.Join(dir, "outer.bash"), filepath.Join(dir, "inner.bash"), filepath.Join(dir, "own.bash")
	for path, data := range map[string]string{outer: shellHook, inner: shellHook, own: "OWN=$((${OWN:-0} + 1))\n"} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The environment is the outer session's, as its own steps exported it.
	// The harness stand-in, /bin/sh, starts the bash.
	script := strings.Join(oomSteps(inner), "; ") + `; bash -euc 'echo "$OWN $(cat /proc/self/oom_score_adj)"'`
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append(os.Environ(), "BASH_ENV="+outer, "ENGINE_BASH_ENV="+own, "ENGINE_CHILD_OOM_SCORE_ADJ="+strconv.Itoa(base))
	out, err := cmd.CombinedOutput()
	if want := fmt.Sprintf("1 %d\n", base+childOOMRaise); err != nil || string(out) != want {
		t.Errorf("got %q, %v; want %q", out, err, want)
	}
}

// A hook that names another engine hook as the original BASH_ENV reads it
// once, never itself again.
func TestShellHookNeverRecurses(t *testing.T) {
	t.Parallel()
	other := filepath.Join(t.TempDir(), ShellHookFile)
	if err := os.WriteFile(other, []byte(shellHook), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := shellAdj(t, "echo ran", "ENGINE_BASH_ENV="+other); got != "ran\n" {
		t.Errorf("got %q", got)
	}
}

// A bash wrapper the harness's launch execs through is the pane's process,
// so it keeps the harness's score; the shells it starts are raised.
func TestShellHookLeavesThePanesOwnProcess(t *testing.T) {
	t.Parallel()
	base := ownAdj(t)
	if base > 1000-childOOMRaise {
		t.Skip("no room to raise this process's OOM score")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	hook := filepath.Join(t.TempDir(), ShellHookFile)
	if err := os.WriteFile(hook, []byte(shellHook), 0o644); err != nil {
		t.Fatal(err)
	}
	script := strings.Join(oomSteps(hook), "; ") +
		`; exec bash -c 'read -r a </proc/self/oom_score_adj; echo "$a $(bash -c "cat /proc/self/oom_score_adj")"'`
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append(os.Environ(), "BASH_ENV=", "ENGINE_BASH_ENV=", "ENGINE_CHILD_OOM_SCORE_ADJ=", "ENGINE_PANE_PID=")
	out, err := cmd.CombinedOutput()
	if want := fmt.Sprintf("%d %d\n", base, base+childOOMRaise); err != nil || string(out) != want {
		t.Errorf("got %q, %v; want %q", out, err, want)
	}
}

// The control server's window and the probes carry no run ID: their command,
// and the environment of what they start, stay as they are.
func TestOpenLeavesAWindowWithoutARunIDAsItIs(t *testing.T) {
	t.Parallel()
	tm, f := newFake(t)
	tm.PaneScope = true
	tm.Home = t.TempDir()
	w := window(t)
	if _, err := tm.Open(w); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.dump(), "tmux respawn-pane -k -t %1 -c "+w.Dir+" "+w.Command) {
		t.Errorf("respawn-pane runs the command as it is:\n%s", f.dump())
	}
	if _, err := os.Stat(filepath.Join(tm.Home, TmuxLockDir, ShellHookFile)); !os.IsNotExist(err) {
		t.Errorf("no hook is written: %v", err)
	}
}

// Without a reachable user manager, the script runs the command once,
// unscoped, with the hook in place and the command out of its environment.
func TestPaneScriptRunsTheCommandWithoutSystemd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the script reads Linux's /proc")
	}
	dir := t.TempDir()
	w := Window{Name: "boga3-412", RunID: "boga3-412-a7", Dir: dir,
		Command: `echo "${ENGINE_PANE_COMMAND-unset} $BASH_ENV $$" >> out; echo 'quoted $x' >> out`}
	cmd := exec.Command("/bin/sh", "-c", (&Tmux{PaneScope: true}).paneScript(w, testHook))
	// No directory on PATH: neither systemd-run nor grep can run.
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + filepath.Join(dir, "none")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFile(filepath.Join(dir, "out"))
	if want := fmt.Sprintf("unset %s %d\nquoted $x\n", testHook, cmd.Process.Pid); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Under -x a shell traces its own commands only, never the hook's.
func TestShellHookIsSilentUnderXtrace(t *testing.T) {
	t.Parallel()
	own := filepath.Join(t.TempDir(), "own.bash")
	if err := os.WriteFile(own, []byte("OWN=read\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := shellAdj(t, "set -x; bash -xc 'echo ran'", "ENGINE_CHILD_OOM_SCORE_ADJ=1000"); got != "+ bash -xc 'echo ran'\n+ echo ran\nran\n" {
		t.Errorf("got %q", got)
	}
	// The session's own BASH_ENV is traced, as bash itself would trace it.
	got := shellAdj(t, "bash -xc 'echo $OWN'", "ENGINE_BASH_ENV="+own)
	if strings.Contains(got, "engine_") || strings.Contains(got, "oom_score_adj") || !strings.Contains(got, "OWN=read") || !strings.HasSuffix(got, "+ echo read\nread\n") {
		t.Errorf("got %q", got)
	}
}

// A window that is no run's gets a scope of its own by its ScopeID, and no
// run's tag.
func TestAScopeIDScopesAWindowWithoutTaggingIt(t *testing.T) {
	t.Parallel()
	tm := &Tmux{PaneScope: true}
	w := scopedWindow()
	w.RunID, w.ScopeID = "", "n1.session-5"
	if got := tm.paneCommand(w, ""); !strings.Contains(got, "--unit=engine-n1.session-5.scope") {
		t.Errorf("command %s", got)
	}
}
