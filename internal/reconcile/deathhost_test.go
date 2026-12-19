package reconcile

import (
	"slices"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// A host's record shows its latest loss and burst as the host trigger
// keys them, each until HostSettle after it.
func TestHostEventsAreTheHostTriggersKeys(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	rec := control.HostRecord{LostAt: now.Add(-time.Minute), Deaths: []control.HostEvent{
		{Item: "t1", Attempt: "a1", At: now.Add(-5 * time.Minute)}, {Item: "t2", Attempt: "a2", At: now.Add(-2 * time.Minute)}}}
	got := HostEvents("devbox", rec, now)
	want := []control.IncidentKey{hostKey("devbox", CauseLost, generation(rec.LostAt)), hostKey("devbox", CauseFailures, generation(rec.Deaths[0].At))}
	if !slices.Equal(got, want) {
		t.Errorf("events %+v, want %+v", got, want)
	}
	v := View{Now: now, Fleet: Fleet{Hosts: []HostLoad{{Name: "devbox", Record: rec}}}}
	for _, k := range want {
		if !slices.ContainsFunc(v.hostEvents(v.Fleet.Hosts[0]), func(e hostEvent) bool { return hostKey("devbox", e.cause, e.generation) == k }) {
			t.Errorf("the host trigger does not key %+v", k)
		}
	}
	if got := HostEvents("devbox", rec, now.Add(HostSettle)); len(got) != 0 {
		t.Errorf("settled events %+v", got)
	}
	rec.Deaths = rec.Deaths[1:]
	if got := HostEvents("devbox", control.HostRecord{Deaths: rec.Deaths}, now); len(got) != 0 {
		t.Errorf("one death is a burst: %+v", got)
	}
}
