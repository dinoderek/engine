package controlrun

import (
	"reflect"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	gaterecord "github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/hostops"
)

// An upload carries the gate run its run summary names, with its elapsed
// time and result, so the server can build the run when no record of it
// arrives; a summary naming no lane, or no summary, names none.
func TestAnUploadCarriesTheGateRunItsSummaryNames(t *testing.T) {
	t.Parallel()
	target := control.ArchiveTarget{Attempt: "a4", Task: "t3", Run: "demo-3-a4"}
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	elapsed := 120.0
	gates := gaterecord.Summary{Started: now.Add(-time.Hour), Lanes: []gaterecord.SummaryLane{{Lane: "unit", Passed: true, Seconds: 90}},
		Elapsed: &elapsed, Result: gaterecord.Fail}
	up := uploadOf(target, hostops.Archived{Summary: &hostops.RunSummary{Gates: gates}}, now)
	if up.Gates == nil || !reflect.DeepEqual(*up.Gates, gates) {
		t.Errorf("the upload's gate run: %+v", up.Gates)
	}
	unread := hostops.RunSummary{Problems: []string{"no summary.md"}}
	for name, a := range map[string]hostops.Archived{"no lane": {Summary: &unread}, "no summary": {}} {
		if up := uploadOf(target, a, now); up.Gates != nil {
			t.Errorf("%s: the upload names a gate run: %+v", name, up.Gates)
		}
	}
}
