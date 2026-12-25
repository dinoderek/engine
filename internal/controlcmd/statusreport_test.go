package controlcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestStatusReport(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 19, 15, 0, 0, time.UTC)
	r := control.StatusReport{At: now, HostsAt: now.Add(-time.Minute), Sessions: 1,
		Hosts: []control.StatusHost{
			{HeavyBusy: 1, HostRow: control.HostRow{Name: "mac", Slots: 3, HeavySlots: 1, FreeSlots: 2, Quota: []control.HostQuota{{Harness: "demo", Minutes: 10080, Used: 74, ResetsAt: now.Unix()}}}, Sessions: map[string]int{"demo": 1}},
			{HostRow: control.HostRow{Name: "remote", Unreachable: "offline"}},
			{HostRow: control.HostRow{Name: "other", Paused: true, Unready: "broken"}},
		},
		Running: []control.SummaryPlan{{Name: "demo-p2", Title: "Build", Done: 1, Total: 2, Integrated: 1, Sessions: []control.SummarySession{{ID: "t3", Host: "mac", Harness: "demo", State: "running", Observed: "working", Started: now.Add(-29 * time.Minute), Step: &control.UpdateRef{At: now.Add(-4 * time.Minute), Summary: "Full gate"}}}}},
		Next:    []control.StatusWait{{ID: "t4", Title: "Map", Reason: "needs a heavy slot"}}, More: 2,
		Stuck: []control.Stuck{{Name: "demo-p5", Title: "Review", Text: "Needs input", Since: now.Add(-time.Hour), Next: "engine inbox"}},
	}
	want, err := os.ReadFile("testdata/status.golden")
	if got := statusText(r, time.UTC); err != nil || got != string(want) {
		t.Errorf("%v\n%s", err, got)
	}
	var out bytes.Buffer
	var got control.StatusReport
	if err := printStatus(&out, &r, true); err != nil || json.Unmarshal(out.Bytes(), &got) != nil || !reflect.DeepEqual(got, r) {
		t.Fatal(&out)
	}
	for _, args := range [][]string{{"report", "status"}, {"report", "status", "--json"}} {
		e := fleetEnv(t, control.HostStatus{})
		if Main(args, e) != 0 {
			t.Fatal(e.Err)
		}
		if len(args) == 2 && !strings.Contains(e.Out.(*bytes.Buffer).String(), "Hosts not read yet") {
			t.Fatal(e.Out)
		}
		if len(args) == 3 && !json.Valid(e.Out.(*bytes.Buffer).Bytes()) {
			t.Fatal(e.Out)
		}
	}
}

func TestStatusHostCannotLaunch(t *testing.T) {
	t.Parallel()
	h := control.StatusHost{HostRow: control.HostRow{Name: "test", Slots: 1, FreeSlots: 1}, StatusLaunch: control.StatusLaunch{Broken: true, Unlaunchable: map[string]string{"demo": "missing"}}}
	if got := statusHost(h); !strings.Contains(got, "cannot launch demo: missing") || strings.Contains(got, "light work") {
		t.Fatal(got)
	}
}
