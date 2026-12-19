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
	"time"
)

// userManager skips a test when no systemd user manager can start a scope
// whose memory it caps: without the memory controller, the test's runaway
// shell would take the host's memory.
func userManager(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("systemd scopes are Linux's: macOS launches are unscoped")
	}
	script := filepath.Join(t.TempDir(), "max.sh")
	if err := os.WriteFile(script, []byte(`read -r c </proc/self/cgroup; cat "/sys/fs/cgroup${c#0::}/memory.max"`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("systemd-run", "--user", "--scope", "--quiet", "--collect", "-p", "MemoryMax=64M", "/bin/sh", script).CombinedOutput()
	if err != nil {
		t.Skipf("no systemd user manager is reachable: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if got := strings.TrimSpace(string(out)); got != strconv.Itoa(64<<20) {
		t.Skipf("the user manager does not cap a scope's memory: memory.max is %q", got)
	}
}

// scopedPrivateTmux is privateTmux whose server starts in a scope under the
// user's manager, as the engine server starts it, so its panes run under
// that manager wherever the test runs.
func scopedPrivateTmux(t *testing.T) *Tmux {
	t.Helper()
	tm := privateTmux(t)
	tm.Scope = ScopeCommand
	run := tm.Run
	tm.Run = func(name string, args ...string) (string, error) {
		if name != tm.Scope[0] {
			return run(name, args...)
		}
		// -f /dev/null goes after the scope's options, tmux and -L <socket>.
		at := len(tm.Scope) + 2
		return Exec(name, append(append(args[:at:at], "-f", "/dev/null"), args[at:]...)...)
	}
	return tm
}

func readInt(t *testing.T, path string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(readFile(path)))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return n
}

// A session's harness stand-in starts a shell that runs out of memory in the
// window's scope. The kernel kills only that shell: the stand-in sees its
// non-zero exit and runs on, with a lower OOM score than the shell had.
func TestRealPaneScopeOutlivesAnOOMKill(t *testing.T) {
	t.Parallel()
	userManager(t)
	if base := ownAdj(t); base > 1000-childOOMRaise {
		t.Skipf("no room to raise this process's OOM score %d above itself", base)
	}
	tm := scopedPrivateTmux(t)
	tm.Home = t.TempDir()
	tm.PaneScope = true
	// A cap on the window's scope stands in for a host out of memory. The
	// stand-in's $$ and ${$} reach its shell unexpanded by systemd-run.
	tm.paneProps = []string{"MemoryMax=64M", "MemorySwapMax=0"}
	dir := t.TempDir()
	standIn := `bash -c 'cat /proc/self/oom_score_adj > child.adj; x=a; while :; do x=$x$x; done'; ` +
		`echo $? > child.exit; cat /proc/$$/cgroup > standin.cgroup; ` +
		`echo "${ENGINE_PANE_COMMAND-unset}" > standin.env; cat /proc/${$}/oom_score_adj > standin.adj; sleep 300`
	runID := fmt.Sprintf("oomtest-%d-%d", os.Getpid(), time.Now().UnixNano())
	w := Window{Name: "oom-1", RunID: runID, Dir: dir, Command: standIn, Log: filepath.Join(dir, "pane.log")}
	opened, err := tm.Open(w)
	if err != nil || opened.ScopeErr != nil {
		t.Fatalf("got %+v, %v", opened, err)
	}
	eventually(t, "the stand-in to read the shell's exit", func() bool { return readFile(filepath.Join(dir, "standin.adj")) != "" })
	if code := readInt(t, filepath.Join(dir, "child.exit")); code != 128+9 {
		t.Errorf("the shell exited %d, want killed by SIGKILL (137)", code)
	}
	if cgroup := readFile(filepath.Join(dir, "standin.cgroup")); !strings.Contains(cgroup, "/"+PaneUnit(runID)+"\n") {
		t.Errorf("the stand-in runs in %q, want the run's scope %s", cgroup, PaneUnit(runID))
	}
	if harness, child := readInt(t, filepath.Join(dir, "standin.adj")), readInt(t, filepath.Join(dir, "child.adj")); harness >= child {
		t.Errorf("the stand-in's oom_score_adj %d is not below its shell's %d", harness, child)
	}
	if env := strings.TrimSpace(readFile(filepath.Join(dir, "standin.env"))); env != "unset" {
		t.Errorf("the stand-in inherits ENGINE_PANE_COMMAND=%q", env)
	}
	windows, err := tm.Windows()
	if err != nil || len(windows) != 1 || windows[0].Dead {
		t.Errorf("the window's stand-in runs on: %+v, %v\n%s", windows, err, readFile(w.Log))
	}
}
