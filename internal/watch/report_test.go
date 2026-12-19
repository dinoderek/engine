package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

func (r *rig) stateBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(r.w.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (r *rig) writeState(t *testing.T, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.w.StatePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.w.StatePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A report that cannot be sent waits, through a restart of the watcher,
// and is sent again unchanged: the server records it once.
func TestAReportIsResentUntilRecorded(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.Wait, 30)}
	r.passesOK(t, 3)
	r.up, f.reportErr = true, errBoom
	if err := r.pass(t); err == nil || !strings.Contains(err.Error(), "report outage devbox@2026-11-22T17:03:00Z: boom") {
		t.Fatalf("pass error %v", err)
	}
	pending := r.state(t).Reports
	if len(pending) != 1 {
		t.Fatalf("pending %+v", pending)
	}
	r.restart(f)
	f.reportErr = nil
	r.passesOK(t, 2)
	if f.sends != 2 || len(f.reports) != 1 || len(r.state(t).Reports) != 0 {
		t.Errorf("sends %d, reports %d", f.sends, len(f.reports))
	}
	if got := f.reports[pending[0].ID]; got.Outcome != pending[0].report().Outcome || len(got.Rounds) != 1 {
		t.Errorf("recorded %+v", got)
	}
}

// A report the server refuses is dropped, logged, not resent forever.
func TestARefusedReportIsDropped(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	var logged []string
	r.w.Logf = func(format string, _ ...any) { logged = append(logged, format) }
	f.answers = []string{answer(recovery.Wait, 30)}
	r.passesOK(t, 3)
	r.up, f.reportErr = true, &control.Problem{Status: 400, Message: "unknown operation"}
	r.passesOK(t, 2)
	if f.sends != 1 || len(r.state(t).Reports) != 0 || !strings.Contains(strings.Join(logged, "\n"), "refused the report") {
		t.Errorf("sends %d, logged %q", f.sends, logged)
	}
}

// A recovery message that fails to send is retried with the next pass.
func TestARecoveryMessageIsRetried(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.diagErr = errBoom
	r.passesOK(t, 1)
	r.sendErr = errBoom
	if err := r.pass(t); err == nil {
		t.Fatal("a failed send was not reported")
	}
	r.sendErr = nil
	r.passesOK(t, 1)
	if len(r.sentWith("Engine server down")) != 1 || len(r.sentWith("recovery escalated")) != 1 {
		t.Errorf("sent %q", r.sent)
	}
}

// The report is the outage in the server's records' shape.
func TestTheReportCarriesTheOutage(t *testing.T) {
	o := Outage{ID: "devbox@x", Host: "devbox", Since: start, Unit: strings.Repeat("u", 3000), Outcome: "the server answers again"}
	rep := o.report()
	if rep.Failures != 1 || !rep.Last.Equal(start) || len(rep.Evidence.Summary) > 2000 ||
		rep.Evidence.Refs[0] != "probe:service-status:host:devbox" || rep.Outage != "devbox@x" {
		t.Errorf("report %+v", rep)
	}
}

// Messages escape what they quote.
func TestRecoveryMessagesEscape(t *testing.T) {
	for _, msg := range []string{StartedMessage("a<b", "u<v", "r<s"), AdviseMessage("a<b", "r<s"), EscalationMessage("a<b", "r<s")} {
		if strings.Contains(msg, "a<b") || strings.Contains(msg, "r<s") || !strings.Contains(msg, "a&lt;b") {
			t.Errorf("not escaped: %q", msg)
		}
	}
}

// A report the watcher builds from a recovered outage passes the server's
// own checks and is recorded, closed at the outage's end.
func TestAWatcherReportIsRecordedByTheServer(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	f.answers = []string{answer(recovery.StartService, 5)}
	f.onStart = func() { r.up = true }
	r.passesOK(t, 4)
	rep, ok := f.reports[outageID("devbox", outageAt)]
	if !ok {
		t.Fatal("no report")
	}
	store, err := control.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	svc := control.Service{Store: store}
	out, err := svc.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "outage-report", Key: "outage/" + rep.Outage, Outage: &rep})
	if err != nil {
		t.Fatal(err)
	}
	if inc := out.Incident; inc.State != control.IncidentClosed || !inc.Closed.Equal(rep.Ended) || len(inc.Actions) != 1 ||
		inc.Actions[0].Status != control.ActionVerified {
		t.Errorf("recorded %+v", inc)
	}
}
