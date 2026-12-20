package setup

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/version"
)

func wantOut(t *testing.T, r *rig, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(r.out.String(), p) {
			t.Errorf("lacks %q:\n%s", p, r.out.String())
		}
	}
}

// An upgrade's setup leaves the readiness sweep to the coordinator, probing
// nothing, and lifts the run's hold once its other steps pass.
func TestAnUpgradesSetupDefersReadinessAndLiftsItsRunsHold(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.box.clones = []string{"o/r"}
	r.upgrade = "run-a"
	r.release = func(string, string, string) (bool, error) { return true, nil }
	if !mustRun(t, r, "box") {
		t.Fatalf("open:\n%s", r.out.String())
	}
	wantOut(t, r, "10. readiness: ok (left to the coordinator, which probes each active repo again, past the old engine's results, once the upgrade's hold is lifted",
		"11. upgrade hold: changed (lifted; the coordinator probes the host's repos again, past the old engine's results, before it places work there)")
	if len(r.probed) != 0 || !slices.Equal(r.released, []string{"box run-a"}) {
		t.Errorf("probed %v; released %v", r.probed, r.released)
	}
	// A server that cannot lift it leaves the step open, with the manual
	// setup that lifts it by commit.
	r.release = func(string, string, string) (bool, error) { return false, errors.New("connection refused") }
	if mustRun(t, r, "box") {
		t.Fatalf("closed with the hold unlifted:\n%s", r.out.String())
	}
	wantOut(t, r, "11. upgrade hold: OPEN (the server did not lift the hold: connection refused)", "11. upgrade hold: engine setup --host box")
	r.release = nil
	if mustRun(t, r, "box") {
		t.Fatalf("closed with no server to lift the hold:\n%s", r.out.String())
	}
	wantOut(t, r, "11. upgrade hold: OPEN (no control server answers to lift the hold)")
}

// The hold stays while a required step is open, and is not asked about.
func TestTheHoldStaysWhileARequiredStepIsOpen(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.upgrade = "run-a"
	r.box.gh, r.box.ghCode = "You are not logged into any GitHub hosts.", 1
	r.release = func(string, string, string) (bool, error) { return true, nil }
	if mustRun(t, r, "box") {
		t.Fatalf("closed:\n%s", r.out.String())
	}
	wantOut(t, r, "11. upgrade hold: ok (kept while the items above are open)")
	if len(r.released) != 0 {
		t.Errorf("released %v with gh signed out", r.released)
	}
}

// The operator's setup probes afresh and lifts the hold of its own commit
// even when a repo is unready, which only that repo's placement waits on;
// a server it cannot ask is a note, not an open item.
func TestTheOperatorsSetupLiftsTheHoldOfItsCommit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.box.clones = []string{"o/r", "o/x"}
	r.ready = func(repo string) (bool, error) { return repo == "o/r", nil }
	r.release = func(string, string, string) (bool, error) { return false, nil }
	if mustRun(t, r, "box") {
		t.Fatalf("closed with o/x unready:\n%s", r.out.String())
	}
	wantOut(t, r, "10. readiness: OPEN (unready for o/x", "11. upgrade hold: ok (none to lift)")
	if !slices.Equal(r.probed, []string{"o/r", "o/x"}) || !slices.Equal(r.released, []string{"box " + callerRev}) {
		t.Errorf("probed %v; released %v", r.probed, r.released)
	}
	r.ready = func(string) (bool, error) { return true, nil }
	r.release = func(string, string, string) (bool, error) { return false, errors.New(`unknown field "upgrade"`) }
	if !mustRun(t, r, "box") {
		t.Fatalf("an old server opened the setup:\n%s", r.out.String())
	}
	wantOut(t, r, `11. upgrade hold: ok (could not ask the server about an upgrade hold: unknown field "upgrade")`)
	r.release = nil
	if !mustRun(t, r, "box") {
		t.Fatalf("no server opened the setup:\n%s", r.out.String())
	}
	wantOut(t, r, "11. upgrade hold: ok (no control server is configured)")
}

// A build of a modified tree lifts no hold by commit.
func TestADirtyBuildLiftsNoHold(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.info = version.Info{Revision: callerRev, Modified: true}
	r.release = func(string, string, string) (bool, error) { return true, nil }
	mustRun(t, r, "")
	wantOut(t, r, "upgrade hold: ok (this engine is no pushed commit's build, so it lifts no upgrade hold)")
	if len(r.released) != 0 {
		t.Errorf("released %v", r.released)
	}
}
