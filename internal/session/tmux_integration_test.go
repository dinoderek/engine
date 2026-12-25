package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// privateTmux returns a Tmux on a socket of its own, and kills that server
// when the test ends. It never touches the default server, where the
// operator's real `engine` session lives. The test skips without tmux.
func privateTmux(t *testing.T) *Tmux {
	t.Helper()
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	socket := fmt.Sprintf("engine-test-%d-%d-%d", os.Getpid(), started, sockets.Add(1))
	// -f /dev/null: the server reads no tmux.conf, so the operator's own
	// configuration can neither run commands nor change a result. Run's args
	// begin with `-L <socket>`.
	isolated := func(name string, args ...string) (string, error) {
		return Exec(name, append([]string{args[0], args[1], "-f", "/dev/null"}, args[2:]...)...)
	}
	// The cleanup has a Tmux of its own: a test may give the returned one a
	// runner that no longer works once the test's directories are removed.
	own := &Tmux{Run: isolated, Bin: bin, Socket: socket}
	t.Cleanup(func() {
		path, _ := own.tmux("display-message", "-p", "#{socket_path}")
		_, _ = own.tmux("kill-server")
		eventually(t, "the tmux server on "+socket+" to end", func() bool {
			_, running, err := own.ServerPid()
			return err == nil && !running
		})
		// kill-server leaves the socket file behind.
		if path = strings.TrimSpace(path); strings.Contains(path, socket) {
			_ = os.Remove(path)
		}
	})
	return &Tmux{Run: isolated, Bin: bin, Socket: socket}
}

// eventually polls for something another process does asynchronously, such
// as a pane log filling. It asserts on the content, never on a duration; the
// deadline only ends a test whose condition can never hold.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readFile(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func show(t *testing.T, tm *Tmux, args ...string) string {
	t.Helper()
	out, err := tm.tmux(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRealSessionWindowAndPaneLog(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	if ok, err := tm.HasSession(); ok || err != nil {
		t.Fatalf("a fresh server has no session: %v, %v", ok, err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "runs", "r1", "pane.log")
	got, err := tm.Open(Window{Name: "boga3-412", Dir: dir, Command: "pwd; echo started; sleep 60", Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := tm.HasSession(); !ok || err != nil {
		t.Fatalf("session: %v, %v", ok, err)
	}
	if ok, err := tm.HasWindow("boga3-412"); !ok || err != nil {
		t.Errorf("window: %v, %v", ok, err)
	}
	if ok, _ := tm.HasWindow("boga3"); ok {
		t.Error("a prefix is not a window")
	}
	windows, err := tm.Windows()
	if err != nil || len(windows) != 1 || windows[0] != got.WindowInfo || windows[0].Dead {
		t.Errorf("windows = %+v, %v", windows, err)
	}
	// The command's own output; pwd proves the directory (macOS temp
	// directories are symlinks, so either spelling counts).
	eventually(t, "the pane log", func() bool { return strings.Contains(readFile(log), "started") })
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if text := readFile(log); !strings.Contains(text, dir) && !strings.Contains(text, resolved) {
		t.Errorf("the command did not run in %s:\n%s", dir, text)
	}
}

func TestRealOptions(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := t.TempDir()
	got, err := tm.Open(Window{Name: "a-1", Dir: dir, Command: "sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	sess := show(t, tm, "show-options", "-t", sessionTarget)
	for _, want := range []string{"mouse on", "history-limit 50000"} {
		if !strings.Contains(sess, want) {
			t.Errorf("session options lack %q:\n%s", want, sess)
		}
	}
	win := show(t, tm, "show-options", "-w", "-t", got.ID)
	for _, want := range []string{"allow-rename off", "automatic-rename off", "window-size latest", "remain-on-exit on"} {
		if !strings.Contains(win, want) {
			t.Errorf("window options lack %q:\n%s", want, win)
		}
	}
	// A second window gets the same options, and the server's global ones stay.
	second, err := tm.Open(Window{Name: "next.js-9", Dir: dir, Command: "sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	if win := show(t, tm, "show-options", "-w", "-t", second.ID); !strings.Contains(win, "remain-on-exit on") {
		t.Errorf("second window options:\n%s", win)
	}
	if g := show(t, tm, "show-options", "-g", "remain-on-exit"); !strings.Contains(g, "remain-on-exit off") {
		t.Errorf("the global option changed: %s", g)
	}
	names := []string{}
	windows, _ := tm.Windows()
	for _, w := range windows {
		names = append(names, w.Name)
	}
	if strings.Join(names, ",") != "a-1,next.js-9" {
		t.Errorf("windows = %v: the holding command must leave no extra window", names)
	}
	if _, err := tm.Open(Window{Name: "a-1", Dir: dir, Command: "true"}); err == nil {
		t.Error("a second window with the same name was opened")
	}
}

func TestRealCrashedCommandKeepsItsScreenAndLog(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "pane.log")
	if _, err := tm.Open(Window{Name: "crash-1", Dir: dir, Command: "echo boom; exit 3", Log: log}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the window to die", func() bool {
		w, err := tm.Windows()
		return err == nil && len(w) == 1 && w[0].Dead
	})
	eventually(t, "the log", func() bool { return strings.Contains(readFile(log), "boom") })
	// The dead pane stays readable. History is included because newer tmux
	// scrolls the screen when it marks the pane dead.
	screen := show(t, tm, "capture-pane", "-p", "-S", "-", "-t", "=engine:crash-1")
	if !strings.Contains(screen, "boom") {
		t.Errorf("last screen lost:\n%s", screen)
	}
}

func TestRealCommandsAreTypedLiterally(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "pane.log")
	// A trailing semicolon, a backslash-semicolon, quotes and format syntax.
	command := `echo "#{pane_id} ##"; echo done; echo x\;`
	if _, err := tm.Open(Window{Name: "lit-1", Dir: dir, Command: command, Log: log}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the log", func() bool { return strings.Contains(readFile(log), "x;") })
	text := readFile(log)
	for _, want := range []string{"done", "x;", "#{pane_id} ##"} {
		if !strings.Contains(text, want) {
			t.Errorf("log lacks %q:\n%s", want, text)
		}
	}
}

func TestRealDirectoryAndLogPathsWithSpecialCharacters(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := filepath.Join(t.TempDir(), "it's #S {x}")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "p'ane #{pane_id}.log")
	if _, err := tm.Open(Window{Name: "odd-1", Dir: dir, Command: "pwd; echo ok", Log: log}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the log", func() bool { return strings.Contains(readFile(log), "ok") })
	if text := readFile(log); !strings.Contains(text, "it's #S {x}") {
		t.Errorf("the command ran in the wrong directory:\n%s", text)
	}
}

func TestRealKeepAwakeRunsCaffeinateOnThePanePid(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := t.TempDir()
	// A stand-in that records what it was started with. Never the real one.
	record := filepath.Join(dir, "awake.txt")
	fakeBin := filepath.Join(dir, "fake caffeinate")
	script := "#!/bin/sh\necho \"$@\" > '" + record + "'\n"
	if err := writeExec(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	tm.Awake = fakeBin
	got, err := tm.Open(Window{Name: "awake-1", Dir: dir, Command: "sleep 60"})
	if err != nil || got.AwakeErr != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	eventually(t, "the stand-in to run", func() bool { return strings.HasSuffix(readFile(record), "\n") })
	pid := strings.TrimSpace(show(t, tm, "display-message", "-p", "-t", got.PaneID, "#{pane_pid}"))
	if want := "-s -w " + pid + "\n"; readFile(record) != want {
		t.Errorf("caffeinate got %q, want %q", readFile(record), want)
	}
}

// A failed run-shell job is reported in its target pane, in view mode, where
// the pane swallows keystrokes. run-shell without -b waits until tmux has
// handled the job's result, so no waiting is needed.
func TestRealFailingKeepAwakeLeavesThePaneUsable(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := t.TempDir()
	failing := filepath.Join(dir, "failing")
	if err := writeExec(failing, []byte("#!/bin/sh\necho oops >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	quiet, err := tm.Open(Window{Name: "awake-2", Dir: dir, Command: "sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	loud, err := tm.Open(Window{Name: "awake-3", Dir: dir, Command: "sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	// The job as engine runs it, with a stand-in that prints and fails.
	_, _ = tm.tmux("run-shell", "-t", quiet.PaneID, awakeScript(failing))
	// Positive control: the same failure, unsilenced, does put a pane in view mode.
	_, _ = tm.tmux("run-shell", "-t", loud.PaneID, "echo oops >&2; exit 1")
	mode := func(pane string) string {
		return strings.TrimSpace(show(t, tm, "display-message", "-p", "-t", pane, "#{pane_in_mode}"))
	}
	if got := mode(loud.PaneID); got != "1" {
		t.Fatalf("control: pane_in_mode = %s, want 1 (the check cannot fail)", got)
	}
	if got := mode(quiet.PaneID); got != "0" {
		t.Errorf("pane_in_mode = %s: keystrokes would be swallowed", got)
	}
}

// history-limit is a session option set after the first pane exists, so the
// first window of a fresh session is the one to check.
func TestRealFirstWindowKeepsTheLongScrollback(t *testing.T) {
	t.Parallel()
	tm := privateTmux(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "pane.log")
	if _, err := tm.Open(Window{Name: "hist-1", Dir: dir, Command: "seq 1 5000; sleep 60", Log: log}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the output", func() bool { return strings.Contains(readFile(log), "5000") })
	size := func() int {
		n, _ := strconv.Atoi(strings.TrimSpace(show(t, tm, "display-message", "-p", "-t", "=engine:hist-1", "#{history_size}")))
		return n
	}
	eventually(t, "the scrollback to pass tmux's default of 2000 lines", func() bool { return size() > 2500 })
}
