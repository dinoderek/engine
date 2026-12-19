package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// journalOOMKill is the journal's message ID for a kill by the kernel's OOM
// killer in a unit.
const journalOOMKill = "fe6faa94e7774663a0da52717891d8ef"

// oomKilledScope runs a shell that allocates without bound in a new scope
// under the user's systemd manager, made as engine makes a session window's
// scope and capped at 64M, and returns the scope's unit once the journal
// holds the kernel's OOM kill in it. The shell stands in for the window's
// harness. It skips when no user manager is reachable or it does not cap the
// scope's memory.
func oomKilledScope(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("systemd scopes are Linux's")
	}
	unit := fmt.Sprintf("engine-oomaccept-%d-%d.scope", os.Getpid(), time.Now().UnixNano())
	cmd := exec.Command("systemd-run", "--user", "--scope", "--quiet", "--unit="+unit, "-p", session.PaneScopeProperty,
		"-p", "MemoryMax=64M", "-p", "MemorySwapMax=0", "/bin/sh", "-c", `ulimit -v 2097152; x=a; while :; do x=$x$x; done`)
	out, err := cmd.CombinedOutput()
	t.Cleanup(func() { _ = exec.Command("systemctl", "--user", "reset-failed", unit).Run() })
	// The ulimit is a backstop: a manager that does not cap the scope ends
	// the shell without the kernel's kill.
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Skipf("no systemd user manager is reachable, or it did not cap the scope's memory: %v: %s", err, strings.TrimSpace(string(out)))
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		journal, _ := session.Exec("journalctl", "--user", "-u", unit, "--no-pager", "-o", "json")
		if strings.Contains(journal, journalOOMKill) {
			return unit
		}
	}
	t.Fatalf("the kernel killed %s for memory, but the user journal never logged it", unit)
	return ""
}

// A task's session window whose scope the kernel OOM-killed, under the
// user's real systemd manager and engine's own OOM policy, dies early. The
// host's status reads the kill from systemd, with the memory peak when
// systemd logged one, and the operator's notice of the death names an
// out-of-memory kill, with that peak, ahead of the pane log's tail, rather
// than a plain early death; engine host status lists the ended window. The
// death counts as a plain early death: the task is dispatched again.
func TestAnOOMKilledSessionScopeIsReportedAsAnOutOfMemoryDeath(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "box")
	box := f.hosts["box"]
	// systemd stamps the journal with the wall clock, which the pane log's
	// last write is compared with.
	f.clock.mu.Lock()
	f.clock.at = time.Now().UTC()
	f.clock.mu.Unlock()
	f.pass() // readiness
	task := f.task("Add a flag")
	f.pass()
	at := f.current(task)
	if at.State != "running" {
		t.Fatalf("the task's attempt is %+v", at)
	}
	box.units = map[string]string{session.PaneUnit(at.RunID): oomKilledScope(t)}
	f.clock.add(time.Since(f.clock.now()))
	ended := f.endEarly(box, task, "Killed\n")
	if ended.Reason != control.EndEarlyDeath || !ended.Early || f.get(task.ID).State != "todo" {
		t.Fatalf("the OOM death left %+v, task %s; want a plain early death", ended, f.get(task.ID).State)
	}
	code, status, errOut := f.engine("host", "status", "--all")
	if code != 0 {
		t.Fatalf("engine host status: exit %d: %s", code, errOut)
	}
	row := regexp.MustCompile(fmt.Sprintf(`(?m)^box\s+%s\s+oom-kill\s+(\d+\.\d [KMG]iB|-)\s+%s \(%s\)$`, opsWindow(task), task.ID, at.ID)).FindStringSubmatch(status)
	if row == nil {
		t.Fatalf("engine host status lacks the ended window's OOM kill:\n%s", status)
	}
	// Under OOMPolicy=continue systemd logs the scope's peak as it stops on
	// some hosts and not on others; the notice names it when it is known.
	kill := "was killed for running out of memory"
	if row[1] != "-" {
		kill += " (memory peak " + row[1] + ")"
	}
	notices := containing(f.noticesOn(task.ID), kill)
	if len(notices) != 1 {
		t.Fatalf("the operator was told %q; want one notice with %q\n%s", f.noticesOn(task.ID), kill, f.logs)
	}
	if pos, tail := strings.Index(notices[0], kill), strings.Index(notices[0], "Pane log tail of"); tail < 0 || pos > tail || !strings.Contains(notices[0], "Killed") {
		t.Errorf("the notice names the kill ahead of the pane tail: %s", notices[0])
	}
	f.clock.add(time.Minute)
	f.pass()
	if next := f.current(task); next.ID == at.ID || next.State != "running" {
		t.Errorf("the task was not dispatched again after its OOM death: %+v", next)
	}
}
