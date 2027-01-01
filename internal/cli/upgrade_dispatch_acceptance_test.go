package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
)

// The acceptance test of the dispatch an upgrade holds: the real control
// server and coordinator of opsfleet_test.go, the hold written as engine
// upgrade writes it, by the new engine on the stopped server's database.

// holdOffline stops the fleet's server, writes the upgrade's hold on its
// database as `engine serve --upgrade-hold` does there, and starts it
// again, with a new coordinator and nothing it cached.
func (f *opsFleet) holdOffline(run, commit string, names ...string) {
	f.t.Helper()
	f.stop()
	home := f.hosts[f.names[0]].home
	db := filepath.Join(home, controlcmd.ServerDBPath)
	var out strings.Builder
	if code := Run([]string{"serve", "--upgrade-hold", run, "--commit", commit, "--hosts", strings.Join(names, ","),
		"--db", db, "--token-file", f.opFile}, Env{Out: &out, Err: &out, Home: home, Getenv: func(string) string { return "" }}); code != 0 {
		f.t.Fatalf("the hold exited %d: %s", code, out.String())
	}
	// A process a parallel test forked may hold the lock until it execs.
	awaitUnlocked(f.t, db)
	f.start()
}

// probedByOldEngine marks every readiness result cached on h as the old
// engine's, as on a host whose engine the upgrade swapped.
func probedByOldEngine(t *testing.T, h *opsHost) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(h.home, ".local/share/engine/readiness/*/*/result.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no cached readiness on %s: %v", h.name, err)
	}
	for _, file := range files {
		var cached map[string]any
		data, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(data, &cached)
		}
		if err != nil {
			t.Fatal(err)
		}
		cached["engine"] = "engine v0.0.0-20261110131219-d8c1744aa2b3 (d8c1744, go1.27.2)"
		data, err = json.Marshal(cached)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, file, string(data))
	}
}

func (f *opsFleet) hostRecord(name string) control.HostRecord {
	f.t.Helper()
	var rec control.HostRecord
	if err := f.store.Read(context.Background(), func(tx *control.Tx) error { rec = tx.Host(name); return nil }); err != nil {
		f.t.Fatal(err)
	}
	return rec
}

// A held host takes no work and is not probed across the server's restart;
// a release by another run lifts nothing; the upgrade's own release lifts
// its hold and leaves the operator's pause. On an unchanged head, the
// released host's result cached by the old engine does not answer: it is
// probed again, and takes work only once that probe has answered.
func TestAnUpgradesHoldGuardsDispatchUntilAFreshProbeAfterItsSetup(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	mac, box := f.hosts["mac"], f.hosts["box"]
	f.pass() // readiness, before the upgrade
	if code, out, errOut := f.engine("host", "pause", "box"); code != 0 {
		t.Fatalf("pause: %s %s", out, errOut)
	}
	commit := strings.Repeat("2a", 20)
	f.holdOffline("run-a", commit, "box", "mac")
	probedByOldEngine(t, mac)
	probedByOldEngine(t, box)
	before := map[string]int{"mac": probes(mac), "box": probes(box)}

	task := f.task("Add a flag")
	f.passes(3)
	if got := f.get(task.ID).Attempt; got != "" {
		t.Fatalf("a held fleet placed the task: attempt %s", got)
	}
	for name, h := range map[string]*opsHost{"mac": mac, "box": box} {
		if probes(h) != before[name] {
			t.Errorf("held %s was probed", name)
		}
	}
	_, status, _ := f.engine("host", "status", "--all")
	wantIn(t, status, "(held until engine upgrade's setup of it passes)")

	stale := f.call(control.Request{Op: "upgrade", State: control.UpgradeRelease, ID: "mac", Upgrade: &control.UpgradeRequest{Run: "run-b"}, Key: control.Secret()})
	if stale.Host == nil || stale.Host.Released != nil || f.hostRecord("mac").Upgrade == nil {
		t.Fatalf("another run's release lifted the hold: %+v", stale.Host)
	}
	for _, name := range []string{"box", "mac"} {
		f.call(control.Request{Op: "upgrade", State: control.UpgradeRelease, ID: name, Upgrade: &control.UpgradeRequest{Run: "run-a"}, Key: control.Secret()})
	}
	if rec := f.hostRecord("box"); rec.Upgrade != nil || !rec.Paused {
		t.Fatalf("box after its release: hold %+v, paused %v; want the operator's pause kept", rec.Upgrade, rec.Paused)
	}

	// A fast probe can answer during the pass that asked for it. Hold
	// mac's reply until placement has run with the answer still pending.
	release := make(chan struct{})
	f.hostReply = func(host string, args []string, env Env) int {
		code := Run(args, env)
		if host == "mac" && args[1] == "ready" {
			<-release
		}
		return code
	}
	func() {
		defer close(release)
		if err := f.coord.Pass(t.Context()); err != nil {
			t.Fatalf("pass: %v\n%s", err, f.logs)
		}
		if got := f.get(task.ID).Attempt; got != "" {
			t.Fatalf("the task was placed before the fresh probe answered: attempt %s", got)
		}
	}()
	f.coord.Ready.Settle()
	f.obs.Settle()
	if probes(mac) != before["mac"]+1 {
		t.Fatalf("released mac was probed %d time(s) on an unchanged head; want one probe past the old engine's result", probes(mac)-before["mac"])
	}
	f.passes(2)
	if at := f.current(task); at.Host != "mac" || at.State != "running" {
		t.Fatalf("the task went to %s (%s); want mac", at.Host, at.State)
	}
	if rec := f.hostRecord("box"); !rec.Paused {
		t.Errorf("the operator's pause of box was lifted")
	}
}
