package codex

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Codex's updater replaces the daemon with a new process, and a daemon
// started by hand has no receipt: neither matches what setup recorded.
func TestSetupRestartsAnIdleDaemonItDidNotRecord(t *testing.T) {
	t.Parallel()
	for name, receipt := range map[string]string{"never recorded": "", "replaced": "987 Mon Nov 2 10:00:00 2026"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := settledCodex(boxHome)
			c.environment = receipt
			r := newCodexRig(t, c)
			if !mustRun(t, r) || !strings.Contains(r.out.String(), "11. codex daemon: changed (restarted; remote control on, connected)") {
				t.Fatal(r.out.String())
			}
			if c.stops != 1 || c.started != 1 || c.environment != c.instance {
				t.Fatalf("%d stops, %d starts, receipt %q", c.stops, c.started, c.environment)
			}
			if !mustRun(t, r) || c.stops != 1 || c.started != 1 {
				t.Fatal("settled daemon restarted")
			}
		})
	}
}

func TestSetupNeverStopsADaemonThatMayBeInUse(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ threads, why string }{
		"a session":    {strings.Replace(noThreads, "[]", `["01a2"]`, 1), "it has sessions loaded (1; an ended one clears in about a minute)"},
		"no reply":     {"", "whether a session uses it cannot be read"},
		"a cut reply":  {strings.TrimSuffix(noThreads, `],"nextCursor":null}}`), "cannot be read"},
		"an error":     {`{"id":2,"error":{"code":-32601}}`, "cannot be read"},
		"no list":      {`{"id":2,"result":{}}`, "cannot be read"},
		"another type": {`{"id":2,"result":{"data":"none"}}`, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := settledCodex(boxHome)
			c.environment, c.threads = "987 Mon Nov 2 10:00:00 2026", tt.threads
			r := newCodexRig(t, c)
			if mustRun(t, r) || c.stops != 0 || c.started != 0 || len(r.box.mutations) != 0 {
				t.Fatalf("%d stops, %d starts, mutations %q\n%s", c.stops, c.started, r.box.mutations, &r.out)
			}
			for _, want := range []string{"11. codex daemon: OPEN", tt.why, "finish its sessions", "app-server daemon stop"} {
				if !strings.Contains(r.out.String(), want) {
					t.Errorf("no %q in\n%s", want, &r.out)
				}
			}
		})
	}
}

func TestSetupDoesNotRecordADaemonThatSurvivesTheStop(t *testing.T) {
	t.Parallel()
	c := settledCodex(boxHome)
	c.environment, c.stopFail = "", true
	r := newCodexRig(t, c)
	if mustRun(t, r) || c.started != 0 || c.environment != "" || !strings.Contains(r.out.String(), "still runs after a stop (Error: the daemon did not stop)") {
		t.Fatalf("%d starts, receipt %q\n%s", c.started, c.environment, &r.out)
	}
}

// The updater can launch a daemon between setup's stop and its start, which
// then starts nothing.
func TestSetupDoesNotRecordADaemonTheUpdaterLaunched(t *testing.T) {
	t.Parallel()
	for _, parent := range []string{"updater", ""} {
		c := freshCodex(boxHome)
		c.startParent = parent
		r := newCodexRig(t, c)
		if mustRun(t, r) || c.environment != "" || !strings.Contains(r.out.String(), "11. codex daemon: OPEN (engine's daemon may be one Codex's updater launched") {
			t.Fatalf("parent %q: receipt %q\n%s", parent, c.environment, &r.out)
		}
	}
}

func TestSetupDoesNotAcceptAnUnrecordedStart(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		c := freshCodex(boxHome)
		if missing {
			c.instance = ""
		} else {
			c.environmentWriteFail = true
		}
		r := newCodexRig(t, c)
		if mustRun(t, r) {
			t.Fatal("unrecorded start accepted")
		}
		if c.environment != "" {
			t.Fatal("failed start recorded")
		}
		if !strings.Contains(r.out.String(), "11. codex daemon: OPEN") {
			t.Fatal(r.out.String())
		}
	}
}

func TestDaemonInstanceIdentifiesOnlyItsOwnProcess(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"sh", "ps", "awk", "bash", "sleep"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	home := filepath.Join(t.TempDir(), "codex")
	read := func() string {
		out, err := exec.Command("sh", "-c", daemonInstanceCommand(home)).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := read(); got != "" {
		t.Fatal(got)
	}
	program := filepath.Join(home, "packages", "release", "bin", "codex")
	startProcess(t, program, "app-server --remote-control")
	awaitRemoteOn(t, home, "on")
	got := read()
	if len(strings.Fields(got)) != 6 {
		t.Fatalf("missing process identity: %q", got)
	}
	if again := read(); again != got {
		t.Fatalf("unstable instance %q, %q", got, again)
	}
	// Codex's daemon updater runs beside the daemon from the same packages,
	// as does a daemon subcommand without remote control.
	startProcess(t, program, "app-server daemon pid-update-loop")
	awaitPs(t, program+" app-server daemon pid-update-loop")
	startProcess(t, program, "app-server --listen unix://")
	awaitPs(t, program+" app-server --listen unix://")
	if again := read(); again != got {
		t.Fatalf("the updater or a daemon without remote control changed the instance: %q, want %q", again, got)
	}
	operators := filepath.Join(t.TempDir(), ".codex", "packages", "release", "bin", "codex")
	startProcess(t, operators, "app-server --remote-control")
	awaitPs(t, operators+" app-server --remote-control")
	if again := read(); again != got {
		t.Fatalf("another home's daemon changed the instance: %q, want %q", again, got)
	}
	second := filepath.Join(home, "packages", "second", "bin", "codex")
	startProcess(t, second, "app-server --remote-control")
	// Wait for the second process to appear before checking ambiguous identity.
	// The process list is a real boundary; no duration is asserted.
	awaitPs(t, second+" app-server --remote-control")
	if got := read(); got != "" {
		t.Fatalf("ambiguous identity accepted: %q", got)
	}
}

func TestDaemonReceiptUsesRealShellQuoting(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon environment")
	instance := "123 Mon Nov 2 12:00:00 2026"
	cmd := daemonReceiptCommand("'"+path+"'", instance)
	if out, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	out, err := exec.Command("cat", path).Output()
	if err != nil || string(out) != instance+"\n" {
		t.Fatalf("%q, %v", out, err)
	}
}
