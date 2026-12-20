package reconcile

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// heldHost is an upgrade's hold, as the host's record carries it.
var heldHost = control.HostRecord{Upgrade: &control.UpgradeHold{Run: "run-a", Commit: "2a08a0c"}, ReadyGen: 1}

// A host an upgrade holds takes no task, keyed or not, and the wait names
// the hold; the other host takes the work. Its operator pause is not set.
func TestPlacementSkipsAHostAnUpgradeHolds(t *testing.T) {
	f := twoHosts()
	f.Hosts[0].Record = heldHost
	got := f.Place([]Want{{ID: "t1"}, {ID: "t2"}})
	if len(got) != 2 || got[0].Host != "mac" || got[1].Host != "" {
		t.Fatalf("placement %+v", got)
	}
	one := fleet(2)
	one.Hosts[0].Record = heldHost
	if got := one.Place([]Want{{ID: "t1"}}); got[0].Host != "" || !strings.Contains(got[0].Wait, "devbox is held until engine upgrade's setup of it passes") {
		t.Errorf("placement on the held host alone: %+v", got)
	}
	if h := f.Hosts[0]; h.Paused || !h.launchPaused("") || !h.launchPaused("team") {
		t.Errorf("the hold is not a launch pause apart from the operator's: %+v", h)
	}
	f = fleet(2)
	f.Local = "devbox"
	if f.LocalFree() == 0 {
		t.Fatal("an unheld local host has no free slot")
	}
	f.Hosts[0].Record = heldHost
	if f.LocalFree() != 0 {
		t.Error("a held local host starts a planner")
	}
}

// A readiness answer asked under an earlier generation, as before an
// upgrade's hold was lifted, is no answer: the host waits for a probe of
// its upgraded setup, without a notice; an answer of the current
// generation places.
func TestPlacementIgnoresReadinessOfAnEarlierGeneration(t *testing.T) {
	f := fleet(2)
	f.Hosts[0].Record = control.HostRecord{ReadyGen: 2}
	f.Hosts[0].Ready = map[string]Readiness{"r1": {Known: true, Gen: 1}}
	got := f.Place([]Want{{ID: "t1", Repo: "r1"}})
	if got[0].Host != "" || got[0].Notify || !strings.Contains(got[0].Wait, "devbox waits for its readiness probe") {
		t.Fatalf("a stale answer placed: %+v", got)
	}
	f.Hosts[0].Ready["r1"] = Readiness{Known: true, Gen: 2}
	if got := f.Place([]Want{{ID: "t1", Repo: "r1"}}); got[0].Host != "devbox" {
		t.Errorf("a current answer did not place: %+v", got)
	}
}

// A held host runs no recovery diagnosis.
func TestADiagnosisSeatsNoHeldHost(t *testing.T) {
	f := twoHosts()
	f.DefaultHarness = "claude"
	f.Hosts[0].Record = heldHost
	for _, seat := range f.DiagnosisSeats() {
		if seat.Host == "devbox" {
			t.Errorf("a held host seats a diagnosis: %+v", seat)
		}
	}
}
