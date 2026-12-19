package serverops

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hosts"
)

var startCmd = startLine("systemctl --user start engine-server.service")

// The reads of a failed unit, a running one, a clean stop and a marked
// maintenance window, each through ssh from another host.
func TestControlReadsTheUnitAndTheMark(t *testing.T) {
	line := readLine("engine-server.service")
	for _, tc := range []struct {
		name, out                      string
		failed, stopped, marked        bool
		active, result, maintenance, s string
	}{
		{name: "failed", out: "ActiveState=failed\nSubState=failed\nResult=exit-code\n", failed: true, active: "failed", result: "exit-code",
			s: "engine-server.service on devbox: failed (failed), result exit-code"},
		{name: "running", out: "ActiveState=active\nSubState=running\nResult=success\n", active: "active", result: "success"},
		{name: "stopped", out: "ActiveState=inactive\nSubState=dead\nResult=success\n", stopped: true, active: "inactive", result: "success"},
		{name: "marked", out: "ActiveState=inactive\nSubState=dead\nResult=success\nMaintenance=2026-11-22T17:00:00Z\n", stopped: true, marked: true,
			active: "inactive", result: "success", maintenance: "2026-11-22T17:00:00Z", s: "maintenance mark set 2026-11-22T17:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, "mac")
			r.host.replies[line] = answer{out: tc.out}
			u, err := Control{Home: r.home, Exec: r.host.exec}.Read()
			if err != nil {
				t.Fatal(err)
			}
			if u.Failed() != tc.failed || u.Stopped() != tc.stopped || u.Marked != tc.marked || u.Active != tc.active ||
				u.Result != tc.result || u.Maintenance != tc.maintenance || u.Host != "devbox" || u.Name != "engine-server.service" {
				t.Errorf("read %+v", u)
			}
			if !strings.Contains(u.String(), tc.s) {
				t.Errorf("String() = %q, want %q", u.String(), tc.s)
			}
			if !slices.Equal(r.host.ssh, []string{"dev@devbox " + line}) {
				t.Errorf("ssh %q", r.host.ssh)
			}
		})
	}
}

// The command line reads the unit's properties and the mark under the
// server host's home, quoting the unit.
func TestControlReadLine(t *testing.T) {
	want := `systemctl --user show --property=ActiveState,SubState,Result engine-server.service && ` +
		`{ [ ! -e "$HOME/` + hosts.MaintenanceMark + `" ] || printf 'Maintenance=%s\n' "$(head -c 100 "$HOME/` + hosts.MaintenanceMark + `")"; }`
	if got := readLine("engine-server.service"); got != want {
		t.Errorf("readLine =\n%s\nwant\n%s", got, want)
	}
}

// An unreachable host, a failing systemctl and output without the state
// are each an error, never a failed unit.
func TestControlReadErrors(t *testing.T) {
	line := readLine("engine-server.service")
	for name, set := range map[string]func(*host){
		"unreachable": func(h *host) { h.down = true },
		"systemctl":   func(h *host) { h.replies[line] = answer{err: "Failed to connect to bus", code: 1} },
		"no state":    func(h *host) { h.replies[line] = answer{out: "SubState=dead\n"} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, "mac")
			set(r.host)
			u, err := Control{Home: r.home, Exec: r.host.exec}.Read()
			if err == nil || u.Failed() {
				t.Errorf("read %+v, %v; want an error and no failed unit", u, err)
			}
		})
	}
	if _, err := (Control{Home: t.TempDir()}).Read(); err == nil {
		t.Error("a home without hosts.toml read a unit")
	}
}

// Start runs systemctl's start through the path engine upgrade takes, and
// reports a refusal with what systemctl said.
func TestControlStartsTheUnit(t *testing.T) {
	r := newRig(t, "devbox")
	r.host.replies[startCmd] = answer{}
	c := Control{Home: r.home, Exec: r.host.exec}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.host.sh, []string{startCmd}) {
		t.Errorf("sh %q", r.host.sh)
	}
	r.host.replies[startCmd] = answer{err: "Job for engine-server.service failed", code: 1}
	if err := c.Start(); err == nil || !strings.Contains(err.Error(), "Job for engine-server.service failed") {
		t.Errorf("Start = %v", err)
	}
	r.host.replies[startCmd] = answer{code: markedCode}
	if err := c.Start(); !errors.Is(err, ErrMarked) {
		t.Errorf("a marked start = %v", err)
	}
	if err := (Control{Home: t.TempDir()}).Start(); err == nil {
		t.Error("a home without hosts.toml started a unit")
	}
}

// The read line runs in a real sh: it exits 0 with no mark, and prints the
// mark's time when there is one.
func TestControlReadLineRunsInSh(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	home, bin := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\nprintf 'ActiveState=failed\\nSubState=failed\\nResult=exit-code\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		cmd := exec.Command(sh, "-c", readLine("engine-server.service"))
		cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	if out := run(); strings.Contains(out, "Maintenance") || !strings.Contains(out, "Result=exit-code") {
		t.Errorf("no mark: %q", out)
	}
	mark := exec.Command(sh, "-c", hosts.MarkMaintenanceLine())
	mark.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if out, err := mark.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out := run(); !strings.Contains(out, "Maintenance=20") {
		t.Errorf("marked: %q", out)
	}
	guarded := exec.Command(sh, "-c", startLine("echo started"))
	guarded.Env = mark.Env
	if out, err := guarded.Output(); !errors.As(err, new(*exec.ExitError)) || guarded.ProcessState.ExitCode() != markedCode || len(out) != 0 {
		t.Errorf("a marked start ran: %q, %v", out, err)
	}
	clear := exec.Command(sh, "-c", hosts.ClearMaintenanceLine())
	clear.Env = mark.Env
	if out, err := clear.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out := run(); strings.Contains(out, "Maintenance") {
		t.Errorf("cleared: %q", out)
	}
}
