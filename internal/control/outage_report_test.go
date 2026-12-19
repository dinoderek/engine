package control

import (
	"strings"
	"testing"
	"time"
)

// outageReport is a watcher's report of one outage, its unit started once
// and verified.
func outageReport() OutageReport {
	since := time.Date(2026, 11, 7, 8, 40, 0, 0, time.UTC)
	return OutageReport{Host: "devbox", Outage: "devbox@2026-11-07T08:40:00Z", Since: since, Last: since.Add(5 * time.Minute), Ended: since.Add(6 * time.Minute), Failures: 6,
		Evidence: RecoveryEvidence{Summary: "engine-server.service on devbox: failed (failed), result exit-code", Refs: []string{"probe:service-status:host:devbox"}},
		Rounds: []RecoveryRound{{Key: "r1", Harness: "fake", Policy: "rev-1", Prompt: "diagnosis-1", Started: since.Add(time.Minute),
			Ended: since.Add(2 * time.Minute), Outcome: "start-service"}},
		Actions: []RecoveryAction{{Key: "start", Round: "r1", Action: "start-service", Target: "host:devbox", Mode: "auto", Status: ActionVerified,
			Reason: "the unit failed", Evidence: []string{"probe:service-status:host:devbox"}, Success: "the server answers",
			Recorded: since.Add(2 * time.Minute), Applied: since.Add(2 * time.Minute), Settled: since.Add(4 * time.Minute), Result: "the server answers again"}},
		Outcome: "the server answers again"}
}

// The report is recorded as one closed server incident that recovery
// status lists with its rounds and actions; a resend replays it.
func TestAnOutageReportRecordsOneClosedServerIncident(t *testing.T) {
	t.Parallel()
	s := service(t)
	rep := outageReport()
	first := call(t, s, op, Request{Op: "outage-report", Key: "outage/1", Outage: &rep}).Incident
	if first == nil || first.State != IncidentClosed || first.Class != ServerClass || first.Cause != OutageCause ||
		first.Host != "devbox" || first.Generation != rep.Outage || first.Observations != 6 || !first.Opened.Equal(rep.Since) ||
		first.Reason != "the server answers again" || !first.Closed.Equal(rep.Ended) || len(first.Rounds) != 1 || len(first.Actions) != 1 {
		t.Fatalf("recorded %+v", first)
	}
	// A watcher that restarted resends under a fresh key: the same incident.
	again := call(t, s, op, Request{Op: "outage-report", Key: "outage/2", Outage: &rep}).Incident
	if again.ID != first.ID || again.Version != first.Version {
		t.Errorf("resend recorded %s v%d, want %s v%d", again.ID, again.Version, first.ID, first.Version)
	}
	st := call(t, s, op, Request{Op: "recovery-status"}).Recovery
	if len(st.Active) != 0 || len(st.Recent) != 1 || st.Recent[0].ID != first.ID {
		t.Errorf("status %+v", st)
	}
	// Another outage is another incident.
	next := outageReport()
	next.Outage = "devbox@2026-11-07T09:10:00Z"
	if other := call(t, s, op, Request{Op: "outage-report", Outage: &next}).Incident; other.ID == first.ID {
		t.Error("a second outage joined the first")
	}
}

// Only the operator reports an outage, only outage-report takes one, and a
// report missing a part, over a bound or with an action in flight is refused.
func TestAnOutageReportIsChecked(t *testing.T) {
	t.Parallel()
	s := service(t)
	rep := outageReport()
	reject(t, s, coord, Request{Op: "outage-report", Outage: &rep}, 403)
	reject(t, s, op, Request{Op: "outage-report"}, 400)
	reject(t, s, op, Request{Op: "list", State: "repo", Outage: &rep}, 400)
	long := strings.Repeat("x", 1001)
	for name, change := range map[string]func(*OutageReport){
		"no host":            func(r *OutageReport) { r.Host = "" },
		"no outcome":         func(r *OutageReport) { r.Outcome = "" },
		"no start":           func(r *OutageReport) { r.Since = time.Time{} },
		"last before":        func(r *OutageReport) { r.Last = r.Since.Add(-time.Minute) },
		"ended early":        func(r *OutageReport) { r.Ended = r.Last.Add(-time.Second) },
		"no failure":         func(r *OutageReport) { r.Failures = 0 },
		"long outage":        func(r *OutageReport) { r.Outage = strings.Repeat("o", 201) },
		"long summary":       func(r *OutageReport) { r.Evidence.Summary = strings.Repeat("s", 2001) },
		"long escalation":    func(r *OutageReport) { r.Escalation = long },
		"too many rounds":    func(r *OutageReport) { r.Rounds = make([]RecoveryRound, 51) },
		"round without key":  func(r *OutageReport) { r.Rounds[0].Key = "" },
		"round running":      func(r *OutageReport) { r.Rounds[0].Ended = time.Time{} },
		"long round outcome": func(r *OutageReport) { r.Rounds[0].Outcome = long },
		"long harness":       func(r *OutageReport) { r.Rounds[0].Harness = strings.Repeat("h", 201) },
		"action in flight":   func(r *OutageReport) { r.Actions[0].Status = ActionApplied },
		"action no mode":     func(r *OutageReport) { r.Actions[0].Mode = "" },
		"long reason":        func(r *OutageReport) { r.Actions[0].Reason = long },
		"long target":        func(r *OutageReport) { r.Actions[0].Target = strings.Repeat("t", 201) },
		"empty reference":    func(r *OutageReport) { r.Actions[0].Evidence = []string{""} },
	} {
		bad := outageReport()
		change(&bad)
		t.Run(name, func(t *testing.T) { reject(t, s, op, Request{Op: "outage-report", Outage: &bad}, 400) })
	}
}
