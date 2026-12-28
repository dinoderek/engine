package upgrade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// wantChanges fails unless the fleet's changes are exactly want, in order.
func wantChanges(t *testing.T, f *fakeFleet, want ...string) {
	t.Helper()
	if got := f.changes(); !slices.Equal(got, want) {
		t.Fatalf("changes:\n  %s\nwant:\n  %s\noutput:\n%s", strings.Join(got, "\n  "), strings.Join(want, "\n  "), f.out.String())
	}
}

func wantOutput(t *testing.T, f *fakeFleet, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(f.out.String(), p) {
			t.Errorf("output lacks %q:\n%s", p, f.out.String())
		}
	}
}

// fullRun is a three-host run's changes, in order: the staging on every
// host, the outage on box, then the caller's engine and plugins and every
// setup, each other host's staging activated just before it.
var fullRun = []string{"mac: stage", "box: stage", "lab: stage", "box: stop", "box: backup", "box: activate", "box: hold", "box: start",
	"mac: activate", "mac: plug refresh", "mac: plug update", "setup box", "setup mac", "lab: activate", "setup lab"}

// The run on a three-host fleet: stage and check the target on every host,
// stop and back up the server with the binary it ran, activate the staged
// one, hold every host and start the server; then, with it answering,
// update the caller and set up each host as part of the run, which lifts
// its hold. It exits closed with a line per host.
func TestUpgradeRunsInOrder(t *testing.T) {
	f := newFleet(t)
	closed, err := f.run(false)
	if err != nil || !closed {
		t.Fatalf("Run = %v, %v; want closed:\n%s", closed, err, f.out.String())
	}
	wantChanges(t, f, fullRun...)
	stage := `rm -rf "$HOME/.local/bin/.engine-stage" && GOBIN="$HOME/.local/bin/.engine-stage" GOTOOLCHAIN=go1.27.3 go install github.com/dinoderek/engine/cmd/engine@` + mainSHA
	backup := `mkdir -p "$HOME/.local/share/engine/server/backups" && {
timeout -k 30s 480s "$HOME/.local/bin/engine" serve --backup "$HOME/.local/share/engine/server/backups/20261110T190000Z.db" &`
	activate := `mv -f "$HOME/.local/bin/.engine-stage/engine" "$HOME/.local/bin/engine" && { rm -rf "$HOME/.local/bin/.engine-stage" || :; }`
	hold := `"$HOME/.local/bin/engine" serve --upgrade-hold 20261110T190000Z-2a08a0c --commit ` + mainSHA + ` --hosts box,lab,mac`
	if !strings.HasPrefix(f.log[4], "box: "+backup) {
		t.Errorf("backup command %q, want prefix %q", f.log[4], backup)
	}
	for i, want := range map[int]string{0: "mac: " + stage, 1: "box: " + stage, 5: "box: " + activate, 6: "box: " + hold} {
		if f.log[i] != want {
			t.Errorf("change %d = %q; want %q", i, f.log[i], want)
		}
	}
	if f.backupBy != oldSHA || len(f.downSteps) != 0 {
		t.Errorf("the backup ran with %s; %q ran with the server down", f.backupBy, f.downSteps)
	}
	for _, args := range f.setups {
		if !slices.Equal(args[len(args)-2:], []string{"--upgrade", "20261110T190000Z-2a08a0c"}) {
			t.Errorf("setup %q is not part of the run", args)
		}
	}
	wantOutput(t, f, "engine upgrade: 2a08a0c (go1.27.3), the head of main",
		"host  before   after    plugin  setup   dispatch\n",
		"box   d8c1744  2a08a0c  0.9.0   set up  released", "lab   d8c1744  2a08a0c  0.9.0   set up  released", "mac   d8c1744  2a08a0c  0.9.0   set up  released",
		"server: engine-server.service on box was backed up to", "every host is upgraded", "engine ui is not restarted: record its unit as ui in [host.box.services]",
		"fleet readiness: pending; the coordinator probes each active repo on box, lab, mac again, past the old engine's results, before it places work there (engine host status)")
}

// The report measures the outage, from the stop until the started server
// answers, apart from the command's whole length, on the run's clock.
func TestUpgradeReportsTheOutageApartFromTheCommand(t *testing.T) {
	f := newFleet(t)
	f.tick = 10 * time.Second
	if closed, err := f.run(false); err != nil || !closed {
		t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
	}
	// Three stagings come before the stop; the stop, backup, activation,
	// hold and start are the outage; seven changes follow.
	wantOutput(t, f, "backup: 10s, 1290 KiB including archive", "server offline: 50s, from its stop until it answered\nupgrade command: 2m30s\n")
	f = newFleet(t)
	f.tick = 10 * time.Second
	f.afterStop = func() { f.downTries = 1000 }
	wantOpen(t, f)
	wantOutput(t, f, "server offline: since its stop 2m0s ago, not answering\nupgrade command: 2m30s\n")
}

// The maintenance mark is set on the server's host before the stop and
// cleared after the start, so the watcher never starts the server between.
func TestUpgradeHoldsTheMaintenanceMarkWhileTheServerIsStopped(t *testing.T) {
	f := newFleet(t)
	if _, err := f.run(false); err != nil {
		t.Fatal(err)
	}
	start := slices.Index(f.changes(), "box: start")
	want := []string{"box: set after 3", fmt.Sprintf("box: clear after %d", start+1)}
	if !slices.Equal(f.held, want) {
		t.Errorf("mark %q, want %q", f.held, want)
	}
	f = newFleet(t)
	f.nodes["box"].start = 1
	wantOpen(t, f)
	if len(f.held) != 2 || !strings.HasPrefix(f.held[1], "box: clear") {
		t.Errorf("a failed start left the mark: %q", f.held)
	}
}

// A mark that cannot be set stops nothing: the server keeps running.
func TestUpgradeWithoutTheMaintenanceMarkStopsNothing(t *testing.T) {
	f := newFleet(t)
	f.nodes["box"].mark = 1
	wantOpen(t, f)
	wantChanges(t, f, "mac: stage", "box: stage", "lab: stage")
	wantOutput(t, f, "the maintenance mark failed: exit status 1")
	if len(f.held) != 1 {
		t.Errorf("mark %q, want only its failed set", f.held)
	}
}

// The upgrade marks its start on the server after the staging, before the
// stop, and its end after its last change; a dry run marks nothing, nor
// does a run that ends at its staging.
func TestUpgradeMarksItsStartAndEndOnTheServer(t *testing.T) {
	f := newFleet(t)
	if _, err := f.run(true); err != nil || len(f.marks) != 0 {
		t.Fatalf("a dry run: %v, marks %q", err, f.marks)
	}
	if _, err := f.run(false); err != nil {
		t.Fatal(err)
	}
	if want := []string{"start after 3", fmt.Sprintf("end after %d", len(f.log))}; !slices.Equal(f.marks, want) {
		t.Errorf("marks %q; want %q", f.marks, want)
	}
	f = newFleet(t)
	f.nodes["box"].install = 1
	wantOpen(t, f)
	if len(f.marks) != 0 {
		t.Errorf("a run that ended at its staging marked %q", f.marks)
	}
}

// A server that takes no mark, as one older than the marks, leaves a note
// and the upgrade runs, closed.
func TestUpgradeRunsWhenTheServerTakesNoMark(t *testing.T) {
	f := newFleet(t)
	f.markFail = true
	closed, err := f.run(false)
	if err != nil || !closed {
		t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
	}
	wantOutput(t, f, "note: the server did not record the upgrade's start: unknown operation",
		"note: the server did not record the upgrade's end: unknown operation", "every host is upgraded")
}

// The target is read once, and every setup runs the new ~/.local/bin/engine,
// never the running binary.
func TestUpgradeReadsTheTargetOnceAndSetsUpWithTheNewBinary(t *testing.T) {
	f := newFleet(t)
	if _, err := f.run(false); err != nil {
		t.Fatal(err)
	}
	if f.heads != 1 {
		t.Errorf("main's head read %d times; want once", f.heads)
	}
	newBin := filepath.Join(f.home, ".local", "bin", "engine")
	setups := 0
	for _, p := range f.programs {
		switch p {
		case "sh", "ssh":
		case newBin:
			setups++
		default:
			t.Errorf("ran %s; want only sh, ssh and %s", p, newBin)
		}
	}
	if setups != 3 {
		t.Errorf("%d setups ran the new engine; want 3", setups)
	}
}

// When the caller is the server's host, its commands run in sh, one
// staging serves both, activated in the outage, and its setup still comes
// first.
func TestUpgradeOnTheServersHost(t *testing.T) {
	f := newFleet(t)
	toml := strings.Replace(fleetTOML, "[host.box.services]", "[host.mac.services]", 1)
	if err := os.WriteFile(filepath.Join(f.home, ".config", "engine", "hosts.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.home, ".config", "engine", "config.toml"), []byte("[server]\nhost = \"mac\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if closed, err := f.run(false); err != nil || !closed {
		t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
	}
	wantChanges(t, f, "mac: stage", "box: stage", "lab: stage", "mac: stop", "mac: backup", "mac: activate", "mac: hold", "mac: start",
		"mac: plug refresh", "mac: plug update", "setup mac", "box: activate", "setup box", "lab: activate", "setup lab")
	wantOutput(t, f, "4. here: mark maintenance, then systemctl --user stop engine-server.service", "mac   d8c1744  2a08a0c  0.9.0   set up  released")
	if f.backupBy != oldSHA || len(f.downSteps) != 0 {
		t.Errorf("the backup ran with %s; %q ran with the server down", f.backupBy, f.downSteps)
	}
}

// Each refusal names its cause and changes nothing: no stop, install or
// setup runs.
func TestUpgradeRefusesBeforeChangingAnything(t *testing.T) {
	tests := []struct {
		name  string
		setup func(f *fakeFleet)
		want  string
	}{
		{"no services table", func(f *fakeFleet) {
			f.writeConfig("hosts.toml", strings.Replace(fleetTOML, "[host.box.services]\nmanager = \"systemd\"\nserver = \"engine-server.service\"\n", "", 1))
		}, "host box, the server's host, records no [host.box.services] table"},
		{"an unreachable server host", func(f *fakeFleet) { f.nodes["box"].down = true }, "cannot reach box, the server's host"},
		{"an inactive unit", func(f *fakeFleet) { f.active = "inactive" }, "the server's unit engine-server.service on box is inactive, not active; start it first (ssh dev@box 'systemctl --user start engine-server.service')"},
		{"a server that does not answer", func(f *fakeFleet) { f.up = false }, "the server does not answer (unit engine-server.service is active): connection refused"},
		{"no server host", func(f *fakeFleet) { f.writeConfig("config.toml", "[server]\nurl = \"http://box:7331\"\n") }, "config.toml's [server] names no host"},
		{"an unknown server host", func(f *fakeFleet) { f.writeConfig("config.toml", "[server]\nhost = \"gone\"\n") }, `config.toml's server host "gone" is not in hosts.toml`},
		{"no hosts.toml", func(f *fakeFleet) { _ = os.Remove(filepath.Join(f.home, ".config", "engine", "hosts.toml")) }, "hosts.toml"},
		{"a bad config.toml", func(f *fakeFleet) { f.writeConfig("config.toml", "[server]\n") }, "[server] must set exactly one of host and url"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFleet(t)
			tc.setup(f)
			closed, err := f.run(false)
			if err == nil || closed || !strings.Contains(err.Error(), tc.want) || !strings.HasSuffix(err.Error(), "; nothing was changed") {
				t.Fatalf("Run = %v, %v; want a refusal naming %q", closed, err, tc.want)
			}
			wantChanges(t, f)
		})
	}
}

func (f *fakeFleet) writeConfig(name, content string) {
	if err := os.WriteFile(filepath.Join(f.home, ".config", "engine", name), []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// A target that cannot be read refuses too.
func TestUpgradeRefusesWithoutATarget(t *testing.T) {
	f := newFleet(t)
	d := f.deps()
	d.GH = func(string, []string, string, ...string) (string, error) { return "not a sha\n", nil }
	if _, err := Run(false, d, &f.out); err == nil || !strings.Contains(err.Error(), `reads as "not a sha", not a commit; nothing was changed`) {
		t.Fatalf("Run = %v; want the unreadable head", err)
	}
	d.GH = func(_ string, _ []string, _ string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "contents/go.mod") {
			return "module x\n", nil
		}
		return mainSHA, nil
	}
	if _, err := Run(false, d, &f.out); err == nil || !strings.Contains(err.Error(), "has no toolchain line; nothing was changed") {
		t.Fatalf("Run = %v; want the missing toolchain", err)
	}
	d.GH = func(string, []string, string, ...string) (string, error) { return "", os.ErrPermission }
	if _, err := Run(false, d, &f.out); err == nil || !strings.Contains(err.Error(), "could not read the head of main") {
		t.Fatalf("Run = %v; want the failed read", err)
	}
	wantChanges(t, f)
}

// --dry-run runs only the preflight's reads, and prints every step.
func TestUpgradeDryRun(t *testing.T) {
	f := newFleet(t)
	f.nodes["lab"].down = true
	closed, err := f.run(true)
	if err != nil || !closed {
		t.Fatalf("Run = %v, %v", closed, err)
	}
	wantChanges(t, f)
	wantOutput(t, f, "engine upgrade --dry-run: nothing is changed",
		"target: 2a08a0c (go1.27.3), the head of main", "server: engine-server.service on box, active",
		"engine now: box d8c1744, lab unreachable (", "mac d8c1744",
		"1. here: rm -rf \"$HOME/.local/bin/.engine-stage\" && GOBIN=\"$HOME/.local/bin/.engine-stage\" GOTOOLCHAIN=go1.27.3 go install github.com/dinoderek/engine/cmd/engine@"+mainSHA+", then check the staged engine\n2. on box: rm -rf",
		"3. on lab: rm -rf", "4. on box: mark maintenance, then systemctl --user stop engine-server.service\n5. on box: mkdir -p",
		"6. on box: mv -f \"$HOME/.local/bin/.engine-stage/engine\" \"$HOME/.local/bin/engine\" && { rm -rf \"$HOME/.local/bin/.engine-stage\" || :; }\n",
		"7. on box: \"$HOME/.local/bin/engine\" serve --upgrade-hold 20261110T190000Z-2a08a0c --commit "+mainSHA+" --hosts box,lab,mac\n"+
			"8. on box: systemctl --user start engine-server.service, then wait until the server answers and clear the mark\n9. here: mv -f",
		"10. here: plug refresh\n11. here: plug update\n12. here: ~/.local/bin/engine setup --host box --upgrade 20261110T190000Z-2a08a0c\n"+
			"13. here: ~/.local/bin/engine setup --upgrade 20261110T190000Z-2a08a0c\n14. on lab: mv -f",
		", if it was staged\n15. here: ~/.local/bin/engine setup --host lab --upgrade 20261110T190000Z-2a08a0c\n16. on box: remove old backups: the newest 3 stay")
	if len(f.holds) != 0 || len(f.setups) != 0 {
		t.Errorf("a dry run held %q and set up %q", f.holds, f.setups)
	}
}

// An interrupt after the stop takes no further step but the start.
func TestUpgradeInterruptedStillStartsTheServer(t *testing.T) {
	f := newFleet(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.ctx, f.afterStop = ctx, cancel
	closed, err := f.run(false)
	if err != nil || closed {
		t.Fatalf("Run = %v, %v; want open", closed, err)
	}
	wantChanges(t, f, "mac: stage", "box: stage", "lab: stage", "box: stop", "box: start")
	wantOutput(t, f, "the upgrade was interrupted before step 5: engine upgrade", "box   d8c1744  -      -       not run  not held")
	if f.nodes["box"].rev != oldSHA {
		t.Errorf("an interrupted run activated %s on box", f.nodes["box"].rev)
	}
	// The rerun stages afresh over what the interrupted run left, and
	// completes.
	f.ctx, f.afterStop = context.Background(), nil
	if closed, err := f.run(false); err != nil || !closed {
		t.Fatalf("the rerun: %v, %v:\n%s", closed, err, f.out.String())
	}
	if len(f.holds) != 1 {
		t.Errorf("holds %q; want the rerun's", f.holds)
	}
}

// An interrupt once the server host's engine was swapped, or during the
// hold, still writes the hold before the start: the new engine never starts
// with the fleet unheld, and the hosts not set up stay held.
func TestUpgradeInterruptedAfterTheSwapStillHolds(t *testing.T) {
	for _, when := range []string{"after the activation", "during the hold"} {
		t.Run(when, func(t *testing.T) {
			f := newFleet(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.ctx = ctx
			if when == "after the activation" {
				f.afterActivate = cancel
			} else {
				f.duringHold = cancel
			}
			if closed, err := f.run(false); err != nil || closed {
				t.Fatalf("Run = %v, %v; want open", closed, err)
			}
			wantChanges(t, f, "mac: stage", "box: stage", "lab: stage", "box: stop", "box: backup", "box: activate", "box: hold", "box: start")
			wantOutput(t, f, "box   d8c1744  -      -       not run  held", "lab   d8c1744  -      -       not run  held",
				"fleet readiness: no host is released")
			if f.nodes["box"].rev != mainSHA {
				t.Errorf("box runs %s", f.nodes["box"].rev)
			}
		})
	}
}

// An interrupt before the stop changes nothing, and no start is shown.
func TestUpgradeInterruptedBeforeTheStop(t *testing.T) {
	f := newFleet(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.ctx = ctx
	wantOpen(t, f)
	wantChanges(t, f)
	wantOutput(t, f, "OPEN: the upgrade was interrupted before step 1", "was not stopped")
	if strings.Contains(f.out.String(), "8. on box") {
		t.Errorf("the start was shown though nothing stopped:\n%s", f.out.String())
	}
}
