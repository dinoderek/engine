package upgrade

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// wantOpen runs the upgrade and fails unless it ends open, without a refusal.
func wantOpen(t *testing.T, f *fakeFleet) {
	t.Helper()
	closed, err := f.run(false)
	if err != nil || closed {
		t.Fatalf("Run = %v, %v; want open:\n%s", closed, err, f.out.String())
	}
}

// stagings are the three hosts' stagings, which come before any outage.
var stagings = []string{"mac: stage", "box: stage", "lab: stage"}

func after(stages []string, more ...string) []string { return append(slices.Clone(stages), more...) }

// A caller's or server host's staging that fails, or stages an engine that
// does not run or is not the target, stops the run before the stop: the
// server keeps serving, nothing is activated and no host is held.
func TestUpgradeRefusesTheOutageWithoutAStagedTarget(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(f *fakeFleet)
		want   []string
		says   string
	}{
		{"the caller's install", func(f *fakeFleet) { f.nodes["mac"].install = 1 }, []string{"mac: stage"}, "OPEN: stage engine failed: exit status 1"},
		{"the server host's install", func(f *fakeFleet) { f.nodes["box"].install = 1 }, []string{"mac: stage", "box: stage"}, "stage engine failed: exit status 1: ssh dev@box 'rm -rf"},
		{"a staged engine that does not run", func(f *fakeFleet) { f.nodes["box"].installs = "broken" }, []string{"mac: stage", "box: stage"}, "the staged engine on box does not run: exit status 126"},
		{"a staged engine on another commit", func(f *fakeFleet) { f.nodes["mac"].installs = oldSHA }, []string{"mac: stage"}, "the engine staged here is d8c1744 go1.27.3, not 2a08a0c go1.27.3: engine upgrade"},
		{"a staged engine of another Go", func(f *fakeFleet) { f.nodes["box"].stagedGo = "go1.27.2" }, []string{"mac: stage", "box: stage"}, "the engine staged on box is 2a08a0c go1.27.2, not 2a08a0c go1.27.3"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFleet(t)
			c.break_(f)
			wantOpen(t, f)
			wantChanges(t, f, c.want...)
			wantOutput(t, f, c.says, "server: engine-server.service on box was not stopped", "server offline: not stopped", "box   d8c1744  -      -       not run  not held")
			for _, n := range f.nodes {
				if n.rev != oldSHA {
					t.Errorf("%s runs %s after a refused outage", n.name, n.rev)
				}
			}
			if !f.up || len(f.marks) != 0 || len(f.holds) != 0 {
				t.Errorf("server up %v, marks %q, holds %q", f.up, f.marks, f.holds)
			}
		})
	}
}

// Another host's staging that fails is open and the run goes on: that
// host's setup installs the engine itself.
func TestUpgradeGoesOnPastAnotherHostsStaging(t *testing.T) {
	f := newFleet(t)
	f.nodes["lab"].install = 1
	wantOpen(t, f)
	wantChanges(t, f, "mac: stage", "box: stage", "lab: stage", "box: stop", "box: backup", "box: activate", "box: hold", "box: start",
		"mac: activate", "mac: plug refresh", "mac: plug update", "setup box", "setup mac", "setup lab")
	wantOutput(t, f, "stage engine failed: exit status 1: ssh dev@lab 'rm -rf", "skipped: nothing is staged on lab; its setup installs the engine",
		"lab   d8c1744  2a08a0c  0.9.0   set up  released")
}

// A failure after the stop still starts the server, and the report says so.
func TestUpgradeStartsTheServerAfterAFailure(t *testing.T) {
	t.Run("the server host's setup", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["box"].setup = 1
		wantOpen(t, f)
		wantChanges(t, f, fullRun...)
		wantOutput(t, f, "box   d8c1744  2a08a0c  0.9.0   OPEN    held",
			"box: setup ended open; its report is above: ~/.local/bin/engine setup --host box\n", "and started and answers",
			"held: box take no new work until their setup passes")
	})
	t.Run("the activation", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["box"].activate = 1
		wantOpen(t, f)
		wantChanges(t, f, after(stagings, "box: stop", "box: backup", "box: activate", "box: start")...)
		wantOutput(t, f, "activate staged engine failed: exit status 1", "skipped: box runs engine d8c1744, not the target, and holds nothing",
			"lab   d8c1744  -      -       not run  not held",
			"lab was not set up: the upgrade stopped first: engine upgrade", "and started and answers")
		if len(f.holds) != 0 {
			t.Errorf("held %q without the new engine", f.holds)
		}
	})
	t.Run("an activation that lands and still fails", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["box"].activate, f.nodes["box"].activateLands = 1, true
		wantOpen(t, f)
		wantChanges(t, f, after(stagings, "box: stop", "box: backup", "box: activate", "box: hold", "box: start")...)
		wantOutput(t, f, "activate staged engine failed: exit status 1", "box   d8c1744  -      -       not run  held",
			"lab   d8c1744  -      -       not run  held")
	})
	t.Run("the caller's activation", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["mac"].activate = 1
		wantOpen(t, f)
		wantChanges(t, f, after(stagings, "box: stop", "box: backup", "box: activate", "box: hold", "box: start", "mac: activate")...)
		wantOutput(t, f, "box   d8c1744  -      -       not run  held", "fleet readiness: no host is released")
	})
	t.Run("the backup", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["box"].backup = 1
		wantOpen(t, f)
		wantChanges(t, f, after(stagings, "box: stop", "box: backup", "box: start")...)
		wantOutput(t, f, "the backup failed: exit status 1: ssh dev@box 'mkdir -p", "was not backed up; it started and answers")
		if f.nodes["box"].rev != oldSHA {
			t.Errorf("box activated %s without a backup", f.nodes["box"].rev)
		}
	})
	t.Run("the stop", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["box"].stop = 1
		wantOpen(t, f)
		wantChanges(t, f, after(stagings, "box: stop", "box: start")...)
		wantOutput(t, f, "the server's stop failed: exit status 1: ssh dev@box 'systemctl --user stop engine-server.service'")
	})
	t.Run("a server host lost after the stop", func(t *testing.T) {
		f := newFleet(t)
		f.afterStop = func() { f.nodes["box"].down = true }
		wantOpen(t, f)
		wantChanges(t, f, after(stagings, "box: stop")...)
		wantOutput(t, f, "the backup failed: host box is unreachable over ssh", "the server did not start: host box is unreachable over ssh")
	})
}

// A hold the new engine cannot write is open, and the run goes on: every
// host is upgraded by its full setup, whose readiness sweep probes afresh,
// and the report says placement was not guarded.
func TestUpgradeGoesOnPastAFailedHold(t *testing.T) {
	f := newFleet(t)
	f.nodes["box"].hold = 1
	wantOpen(t, f)
	wantChanges(t, f, fullRun...)
	wantOutput(t, f, "hold dispatch failed: exit status 1", "lab   d8c1744  2a08a0c  0.9.0   set up  not held",
		"no hold was written, so it runs as ~/.local/bin/engine setup --host lab, probing every repo afresh",
		"fleet readiness: not guarded; the coordinator places work on each host as its probes answer")
	for _, args := range f.setups {
		if slices.Contains(args, "--upgrade") {
			t.Errorf("an unheld run's setup deferred its readiness: %q", args)
		}
	}
	if len(f.setups) != 3 {
		t.Errorf("setups %q; want three", f.setups)
	}
}

// A start that fails, or a server that never answers, names the journalctl
// command that reads its log; one that answers late is waited for.
func TestUpgradeServerStart(t *testing.T) {
	journal := "ssh dev@box 'journalctl --user -u engine-server.service'"
	t.Run("a failed start", func(t *testing.T) {
		f := newFleet(t)
		f.nodes["box"].start = 1
		wantOpen(t, f)
		wantOutput(t, f, "the server did not start: exit status 1; read its log: "+journal, "is open: see below")
	})
	t.Run("a server that does not answer", func(t *testing.T) {
		f := newFleet(t)
		f.afterStop = func() { f.downTries = 1000 }
		wantOpen(t, f)
		wantOutput(t, f, "the server started but did not answer within 30s; read its log: "+journal)
		if f.sleeps != answerTries-1 {
			t.Errorf("slept %d times; want %d", f.sleeps, answerTries-1)
		}
	})
	t.Run("a server that answers late", func(t *testing.T) {
		f := newFleet(t)
		f.afterStop = func() { f.downTries = 3 }
		if closed, err := f.run(false); err != nil || !closed {
			t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
		}
		if f.sleeps != 3 {
			t.Errorf("slept %d times; want 3", f.sleeps)
		}
	})
}

// An unreachable host and one whose setup stays open leave the others set
// up, are open and held in the report, and the run exits open.
func TestUpgradeGoesOnPastAHostThatStaysOpen(t *testing.T) {
	f := newFleet(t)
	f.nodes["lab"].down = true
	f.nodes["mac"].setup = 1
	wantOpen(t, f)
	wantChanges(t, f, "mac: stage", "box: stage", "box: stop", "box: backup", "box: activate", "box: hold", "box: start",
		"mac: activate", "mac: plug refresh", "mac: plug update", "setup box", "setup mac")
	wantOutput(t, f, "3. on lab: rm -rf", "   skipped: lab could not be reached at the preflight",
		"15. here: ~/.local/bin/engine setup --host lab --upgrade 20261110T190000Z-2a08a0c\n   skipped: lab could not be reached at the preflight",
		"box   d8c1744  2a08a0c  0.9.0   set up             released", "lab   unknown  -        -       OPEN: unreachable  held",
		"mac   d8c1744  2a08a0c  0.9.0   OPEN               held", "2 open item(s)",
		"mac: setup ended open; its report is above: ~/.local/bin/engine setup\n",
		"lab could not be reached (host lab is unreachable over ssh (dev@lab): ssh: connect to host lab port 22: No route to host): ~/.local/bin/engine setup --host lab\n",
		"fleet readiness: pending; the coordinator probes each active repo on box again, past the old engine's results, before it places work there",
		"held: lab, mac take no new work until their setup passes")
	if !strings.Contains(f.holds[0], "--hosts box,lab,mac") {
		t.Errorf("the unreachable host was not held: %q", f.holds)
	}
}

// A plugin update that fails, or that its adapter cannot give, stays open
// and the run goes on.
func TestUpgradePluginUpdateStaysOpen(t *testing.T) {
	t.Run("a failed command", func(t *testing.T) {
		f := newFleet(t)
		f.pluginFail["plug refresh"] = true
		wantOpen(t, f)
		wantChanges(t, f, fullRun...)
		wantOutput(t, f, "plug refresh failed: exit status 1: plug refresh")
	})
	t.Run("no commands", func(t *testing.T) {
		f := newFleet(t)
		f.adapter.PluginUpdate, f.adapter.PluginUpdateErr = nil, errors.New("host mac has no bin")
		wantOpen(t, f)
		wantOutput(t, f, "10. here: claude's plugin update: host mac has no bin\n   OPEN: claude's plugin update: host mac has no bin")
		if !strings.Contains(strings.Join(f.changes(), ","), "setup lab") {
			t.Errorf("the run stopped: %v", f.changes())
		}
	})
}

// A server host that records its dashboard's unit gets it restarted after
// the server starts and before the caller's engine and every setup.
func TestUpgradeRestartsTheDashboard(t *testing.T) {
	f := newFleet(t).withUI()
	if closed, err := f.run(false); err != nil || !closed {
		t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
	}
	wantChanges(t, f, withRestart...)
	wantOutput(t, f, "9. on box: systemctl --user restart engine-ui.service\n", "engine ui: engine-ui.service on box restarted")
	if strings.Contains(f.out.String(), "not restarted") {
		t.Errorf("a restarted dashboard is not reported as not restarted:\n%s", f.out.String())
	}
}

// A dashboard restart that fails is open, and the rest of the fleet is
// still set up.
func TestUpgradeDashboardRestartStaysOpen(t *testing.T) {
	f := newFleet(t).withUI()
	f.nodes["box"].ui = 1
	wantOpen(t, f)
	wantChanges(t, f, withRestart...)
	wantOutput(t, f, "the dashboard's restart failed: exit status 1",
		"ssh dev@box 'systemctl --user restart engine-ui.service'", "engine ui: engine-ui.service on box was not restarted")
}

// A failure before the start skips the dashboard's restart, and says so.
func TestUpgradeSkipsTheDashboardAfterAFailure(t *testing.T) {
	f := newFleet(t).withUI()
	f.nodes["box"].backup = 1
	wantOpen(t, f)
	wantChanges(t, f, after(stagings, "box: stop", "box: backup", "box: start")...)
	wantOutput(t, f, "engine ui: engine-ui.service on box was not restarted")
}

// withRestart is fullRun with the dashboard restarted once the server
// answers.
var withRestart = append(slices.Clone(fullRun[:8]), append([]string{"box: restart"}, fullRun[8:]...)...)
