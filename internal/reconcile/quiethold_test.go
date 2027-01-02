package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

var quietHost = control.HostRecord{Quiet: &control.QuietHold{By: "demo-goal-n9", Until: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)}}

// A host held quiet takes no task, keyed or not, no planner and no diagnosis;
// the wait and the idle slot name the hold.
func TestPlacementSkipsAQuietHost(t *testing.T) {
	f := twoHosts()
	f.DefaultHarness = "claude"
	f.Hosts[0].Record = quietHost
	if got := f.Place([]Want{{ID: "t1"}, {ID: "t2"}}); len(got) != 2 || got[0].Host != "mac" || got[1].Host != "" {
		t.Fatalf("placement %+v", got)
	}
	if h := f.Hosts[0]; h.Paused || !h.launchPaused("") || !h.launchPaused("team") {
		t.Errorf("the hold is not a launch pause apart from the operator's: %+v", h)
	}
	for _, seat := range f.DiagnosisSeats() {
		if seat.Host == "devbox" {
			t.Errorf("a quiet host seats a diagnosis: %+v", seat)
		}
	}
	one := fleet(2)
	one.Local, one.Hosts[0].Record = "devbox", quietHost
	const why = "held quiet until 10:00 UTC"
	if got := one.Place([]Want{{ID: "t1", Repo: "r2"}}); got[0].Host != "" || got[0].Notify || !strings.Contains(got[0].Wait, "devbox is "+why) || strings.Contains(got[0].Wait, quietHost.Quiet.By) {
		t.Errorf("placement on the quiet host alone: %+v", got)
	}
	if one.LocalFree() != 0 {
		t.Error("a quiet local host starts a planner")
	}
	if use := SlotUses(one, nil)[0]; !use.Paused || use.Idle == nil || use.Idle.Code != control.IdlePaused || use.Idle.Detail != why {
		t.Errorf("its slots: %+v, %+v", use, use.Idle)
	}
}
