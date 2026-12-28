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

// goldenInitiative is a round that waits, and plans of its initiative around
// one that has none.
func goldenInitiative(at time.Time) (control.WaitingRound, []control.SummaryPlan, []control.ProgressWork) {
	in := &control.InitiativeRef{ID: "n9", Name: "demo-goal-n9", Title: "Reach the goal"}
	round := control.WaitingRound{Initiative: *in, Number: 2, Kind: control.RoundInvites, Since: at.Add(-3 * time.Hour), Text: "The next step is ready: Pick one", Next: "engine attach n9"}
	session := []control.SummarySession{{ID: "t3", Host: "mac", Harness: "demo", State: "running", Observed: "working", Started: at.Add(-time.Hour)}}
	return round, []control.SummaryPlan{{Name: "demo-p2", Title: "Build", Total: 2, Initiative: in, Sessions: session}, {Name: "demo-p3", Title: "Alone", Total: 1}, {Name: "demo-p4", Title: "Test", Total: 1, Initiative: in}},
		[]control.ProgressWork{
			{Name: "demo-p2", Title: "Build", Completed: at, Initiative: in, Tasks: []control.ProgressTask{{Name: "demo-t3", Title: "One"}}},
			{Name: "demo-p3", Title: "Alone", Completed: at, Tasks: []control.ProgressTask{{Name: "demo-t4", Title: "Two"}}},
			{Name: "demo-p4", Title: "Test", OneShot: true, Completed: at, Initiative: in, Tasks: []control.ProgressTask{{Name: "demo-t5", Title: "Three"}}},
		}
}

func TestTheReportsGroupAnInitiativesPlans(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 24, 19, 15, 0, 0, time.UTC)
	round, running, work := goldenInitiative(at)
	status := statusText(control.StatusReport{At: at, Waiting: []control.WaitingRound{round}, Running: running}, time.UTC)
	for _, want := range []string{
		"0 stuck · 1 waiting for you\n\nWAITING FOR YOU\ndemo-goal-n9  Reach the goal  The next step is ready: Pick one (3 h)  engine attach n9\n\nSLOTS",
		"RUNNING\nInitiative demo-goal-n9  Reach the goal\n  demo-p2  0 of 2  Build\n    t3  mac  demo  1 h  running · working  No step\n  demo-p4  0 of 1  Test\ndemo-p3  0 of 1  Alone\n\nNEXT",
	} {
		if !strings.Contains(status, want) {
			t.Errorf("the status has no\n%s\n\nin\n%s", want, status)
		}
	}
	progress := progressText(control.ProgressReport{From: at.Add(-time.Hour), To: at, Delivered: []control.ProgressRepo{{Title: "Demo", Work: work}}}, time.UTC)
	want := "DELIVERED\nDemo\n  Initiative demo-goal-n9  Reach the goal\n    ✓ demo-p2  Build\n        ✓ demo-t3  One\n    ✓ demo-t5  Three\n  ✓ demo-p3  Alone\n      ✓ demo-t4  Two\n"
	if !strings.Contains(progress, want) {
		t.Errorf("the progress has no\n%s\n\nin\n%s", want, progress)
	}
}

func TestStatusHostCannotLaunch(t *testing.T) {
	t.Parallel()
	h := control.StatusHost{HostRow: control.HostRow{Name: "test", Slots: 1, FreeSlots: 1}, StatusLaunch: control.StatusLaunch{Broken: true, Unlaunchable: map[string]string{"demo": "missing"}}}
	if got := statusHost(h); !strings.Contains(got, "cannot launch demo: missing") || strings.Contains(got, "light work") {
		t.Fatal(got)
	}
}
