package control

import (
	"fmt"
	"testing"
	"time"
)

// status runs the recovery-status op as the operator.
func status(t *testing.T, s Service) RecoveryStatus {
	t.Helper()
	out := call(t, s, op, Request{Op: "recovery-status"})
	if out.Recovery == nil {
		t.Fatal("recovery-status sent no status")
	}
	return *out.Recovery
}

func TestRecoveryStatusIsAnOperatorRead(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, worker, _ := running(t, s)
	for _, a := range []Actor{worker, coord} {
		reject(t, s, a, Request{Op: "recovery-status"}, 403)
	}
	got := status(t, s)
	if got.Policy != nil || got.Active == nil || got.Recent == nil || got.Budgets == nil || len(got.Active)+len(got.Recent)+len(got.Budgets) != 0 {
		t.Fatalf("an empty server without a coordinator: %+v", got)
	}
	held := RecoveryPolicyStatus{Read: true, Error: "bad", LastGood: true, Revision: "abc", Mode: "auto"}
	s.RecoveryPolicy = func() RecoveryPolicyStatus { return held }
	if got = status(t, s); got.Policy == nil || got.Policy.Revision != "abc" || !got.Policy.LastGood || got.Policy.Error != "bad" {
		t.Fatalf("the held policy: %+v", got.Policy)
	}
}

// Active incidents come by ID; closed ones newest closed first, at most
// RecentIncidents; each budget once, whatever incidents share it.
func TestRecoveryStatusListsIncidentsAndTheirBudgets(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	clock := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	var ids []string
	for i := range RecentIncidents + 2 {
		out := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "session", Cause: fmt.Sprintf("idle-%d", i), Target: task.ID, Generation: at.ID}}})
		ids = append(ids, out.Incident.ID)
	}
	call(t, s, coord, incidentOp("incident-round-start", ids[0], round("r1")))
	// Close all but the first two, the newest opened first.
	for i := len(ids) - 1; i >= 2; i-- {
		call(t, s, coord, incidentOp("incident-close", ids[i], IncidentRequest{Reason: "recovered"}))
	}
	host := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox"}}}).Incident

	got := status(t, s)
	if len(got.Active) != 3 || got.Active[0].ID != ids[0] || got.Active[0].State != IncidentDiagnosing || got.Active[1].ID != ids[1] || got.Active[2].ID != host.ID {
		t.Fatalf("active: %+v", got.Active)
	}
	if len(got.Recent) != RecentIncidents || got.Recent[0].ID != ids[2] || got.Recent[RecentIncidents-1].ID != ids[RecentIncidents+1] {
		t.Fatalf("recent: %v", incidentIDs(got.Recent))
	}
	if len(got.Budgets) != 2 || got.Budgets[0].Subject != task.ID || got.Budgets[0].Rounds != 1 || got.Budgets[1].Subject != "devbox" {
		t.Fatalf("budgets: %+v", got.Budgets)
	}
}

func incidentIDs(incidents []Incident) []string {
	out := make([]string, len(incidents))
	for i, inc := range incidents {
		out[i] = inc.ID
	}
	return out
}

// Closes within one second come newest first, whatever digits their times
// trim.
func TestRecentIncidentsAreInCloseTimeOrder(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	second := time.Date(2026, 11, 7, 9, 0, 5, 0, time.UTC)
	var ids []string
	for i, offset := range []time.Duration{0, 123456789, 300 * time.Millisecond} {
		s.Now = func() time.Time { return second.Add(offset) }
		out := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "session", Cause: fmt.Sprintf("idle-%d", i), Target: task.ID, Generation: at.ID}}})
		call(t, s, coord, incidentOp("incident-close", out.Incident.ID, IncidentRequest{Reason: "recovered"}))
		ids = append(ids, out.Incident.ID)
	}
	if got := incidentIDs(status(t, s).Recent); fmt.Sprint(got) != fmt.Sprint([]string{ids[2], ids[1], ids[0]}) {
		t.Fatalf("recent %v, closed in the order %v", got, ids)
	}
}
