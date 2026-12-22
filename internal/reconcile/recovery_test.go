package reconcile

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// quietTrigger is a test-only class: it sees every running task whose
// session is quiet, and replaces that task's quiet notices.
type quietTrigger struct{ class recovery.Class }

func (q quietTrigger) Class() recovery.Class { return q.class }

func (q quietTrigger) Observe(v View) []Observation {
	var out []Observation
	for _, t := range v.Tasks {
		if t.Session != nil && t.Session.Working {
			out = append(out, Observation{IncidentKey: control.IncidentKey{Class: "spoofed", Cause: "quiet", Target: t.ID,
				Generation: t.Current.ID}, Attempt: t.Current.ID, Evidence: control.RecoveryEvidence{Summary: "quiet"}})
		}
	}
	return out
}

func (q quietTrigger) Replaces(o Observation, a Action) bool {
	return a.Kind == Notice && a.Item == o.Target && strings.HasPrefix(a.Key, "quiet/")
}

func (quietTrigger) Verified(View, control.Incident, control.RecoveryAction) (bool, string) {
	return false, ""
}

func (quietTrigger) Recheck(View, Decision) string { return "" }

func TestSightingsAreEachTriggersObservationsInItsClass(t *testing.T) {
	v := stalled()
	got := v.Sightings([]Trigger{quietTrigger{class: recovery.Session}})
	if len(got) != 1 || got[0].Observation.Class != "session" || got[0].Observation.Target != "t7" || got[0].Observation.Generation != "a7" {
		t.Fatalf("sightings: %+v", got)
	}
}

func TestSuppressDropsOnlyTheLegacyActionsHandledIncidentsReplace(t *testing.T) {
	v := stalled()
	handled := v.Sightings([]Trigger{quietTrigger{class: recovery.Session}})
	acts := []Action{{Kind: Notice, Item: "t7", Key: "quiet/1"}, {Kind: Notice, Item: "t7", Key: "stall/1"},
		{Kind: Notice, Item: "t6", Key: "quiet/1"}, {Kind: Release, Item: "t7"}}
	got := Suppress(acts, handled)
	if len(got) != 3 || slices.ContainsFunc(got, func(a Action) bool { return a.Item == "t7" && a.Key == "quiet/1" }) {
		t.Fatalf("kept: %+v", got)
	}
	if kept := Suppress(acts, nil); len(kept) != len(acts) {
		t.Fatalf("with nothing handled, legacy actions were dropped: %+v", kept)
	}
	if len(acts) != 4 {
		t.Fatal("suppress changed its input")
	}
}

func TestRecheckRefusesWhatChangedSinceTheDecision(t *testing.T) {
	base := func() (View, Decision) {
		v := stalled()
		v.Root.Coordinating = true
		it := v.Tasks[1]
		return v, Decision{Item: "t7", Attempt: it.Current.ID, Run: it.Current.RunID, Host: "devbox"}
	}
	cases := []struct {
		name   string
		change func(*View, *Decision)
		want   string
	}{
		{"unchanged", func(*View, *Decision) {}, ""},
		{"plan stopped", func(v *View, _ *Decision) { v.Root.Coordinating = false }, "no longer coordinated"},
		{"item gone", func(_ *View, d *Decision) { d.Item = "t9" }, "no longer in plan"},
		{"new attempt", func(v *View, _ *Decision) { v.Tasks[1].Current.ID = "a8" }, "execution changed"},
		{"new run", func(v *View, _ *Decision) { v.Tasks[1].Current.RunID = "run-8" }, "execution changed"},
		{"operator stop", func(v *View, _ *Decision) { v.Tasks[1].Stopped = true }, "operator stopped"},
		{"waits on a task", func(v *View, _ *Decision) {
			v.Tasks[1].Stopped, v.Tasks[1].Current.Reason = true, control.EndWaiting
		}, "waits on another task"},
		{"question", func(v *View, _ *Decision) { v.Tasks[1].Question = 40 }, "waits on the operator"},
		{"hard stop", func(v *View, _ *Decision) { v.Tasks[1].State = "needs-human" }, "waits on the operator"},
		{"host gone", func(_ *View, d *Decision) { d.Host = "gone" }, "no longer in hosts.toml"},
		{"host unread", func(v *View, _ *Decision) { v.Fleet.Hosts[0].Unreachable = "timeout" }, "could not be read"},
		{"host action on an unread host", func(v *View, d *Decision) { v.Fleet.Hosts[0].Unreachable = "timeout"; d.Item = "" }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, d := base()
			tc.change(&v, &d)
			got := v.Recheck(d)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("recheck %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDiagnosisSeatsSkipHostsAndHarnessesThatCannotRunOne(t *testing.T) {
	f := Fleet{Now: t0, DefaultHarness: "codex", QuotaThresholds: map[string]int{"week": 90}, Hosts: []HostLoad{
		// Every worker slot is full: a diagnosis runs outside them.
		{Name: "a", Harnesses: []string{"claude", "codex"}, FreeSlots: 0},
		{Name: "b", Harnesses: []string{"claude"}, Unreachable: "timeout"},
		{Name: "c", Harnesses: []string{"claude"}, Paused: true},
		{Name: "d", Harnesses: []string{"claude", "codex"}, Status: hostops.Status{SignedOut: []string{"claude"},
			Unlaunchable: map[string]string{"codex": "missing"}}},
		{Name: "e", Harnesses: []string{"claude", "codex"}},
	}}
	f.Limits = []control.HarnessLimit{{Host: "e", Harness: "claude", ResetsAt: t0.Add(time.Hour).Unix(), Ended: t0.Add(-time.Minute)}}
	got := f.DiagnosisSeats()
	want := []Seat{{"a", "codex"}, {"e", "codex"}, {"a", "claude"}}
	if !slices.Equal(got, want) {
		t.Fatalf("seats %v, want %v", got, want)
	}
	// A harness near full on quota runs none.
	f.Hosts[0].Status.Quota = map[string]session.Quota{"codex": {Harness: "codex", ObservedAt: t0.Unix(),
		Windows: map[string]session.QuotaWindow{"week": {Used: 95, ResetsAt: t0.Add(time.Hour).Unix()}}}}
	if got := f.DiagnosisSeats(); !slices.Equal(got, []Seat{{"a", "claude"}}) {
		t.Fatalf("near-full seats %v", got)
	}
}

func TestRecoveryViewHoldsTheIncidentsTarget(t *testing.T) {
	other := view(Item{Item: control.Item{ID: "p2", Kind: "plan"}})
	views := []View{other, stalled()}
	if v, ok := RecoveryView(views, quietIncident()); !ok || v.Root.ID != "p1" {
		t.Fatalf("view %s, %v", v.Root.ID, ok)
	}
	host := control.Incident{IncidentKey: control.IncidentKey{Class: "host", Cause: "lost", Host: "devbox"}}
	if v, ok := RecoveryView(views, host); !ok || v.Root.ID != "p2" {
		t.Fatalf("a host incident's view %s, %v", v.Root.ID, ok)
	}
	if _, ok := RecoveryView(views[:1], quietIncident()); ok {
		t.Fatal("a view without the target held it")
	}
	if _, ok := RecoveryView(nil, host); ok {
		t.Fatal("no view held a host incident")
	}
}

func TestUnreadAndOperatorHoldsReadTheIncidentsTarget(t *testing.T) {
	v := stalled()
	task := control.Incident{IncidentKey: control.IncidentKey{Class: string(recovery.Session), Target: "t7"}}
	onHost := control.Incident{IncidentKey: control.IncidentKey{Class: string(recovery.Host), Host: "devbox"}}
	if v.Unread(task) || v.Unread(onHost) || v.OperatorHolds(task) || v.OperatorHolds(onHost) {
		t.Fatal("a read, unheld target reads as unread or held")
	}
	v.Fleet.Hosts[0].Unreachable = "timeout"
	if !v.Unread(task) || !v.Unread(onHost) {
		t.Fatal("an unread host's incidents read as observed")
	}
	for _, hold := range []func(*Item){func(it *Item) { it.Stopped = true }, func(it *Item) { it.Question = 40 }} {
		w := stalled()
		hold(&w.Tasks[1])
		if !w.OperatorHolds(task) || w.OperatorHolds(onHost) {
			t.Fatalf("hold on %+v", w.Tasks[1])
		}
	}
}
