package controlcmd

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

var coordinator = control.Actor{Name: "coordinator", Role: "coordinator"}

// heldPolicy is a policy as the coordinator holds it after an invalid read
// that followed a good one.
func heldPolicy() control.RecoveryPolicyStatus {
	return control.RecoveryPolicyStatus{Read: true, Error: "[recovery] unknown mode \"manual\"\nsecond line", LastGood: true,
		ErrorSince: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Revision: "a1b2c3", Mode: "auto",
		Limits:  []control.RecoveryLimit{{Key: "max_diagnoses", Value: 3}, {Key: "max_interventions", Value: 2}},
		Classes: []control.RecoveryClassPolicy{{Class: "merge", Mode: "auto", Actions: []string{"wait", "escalate"}}, {Class: "host", Mode: "advise", Actions: []string{"escalate"}}}}
}

// recoveryEnv is a command environment whose server's coordinator holds
// policy, and the service to record incidents through.
func recoveryEnv(t *testing.T, policy func() control.RecoveryPolicyStatus) (Env, control.Service) {
	t.Helper()
	e, svc := environment(t)
	svc.RecoveryPolicy = policy
	return serving(t, e, svc), svc
}

// serving points e at a server answering with svc.
func serving(t *testing.T, e Env, svc control.Service) Env {
	t.Helper()
	token := control.Secret()
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	e.Client = &control.Client{URL: server.URL, Token: token}
	return e
}

// record runs an incident operation as the coordinator.
func record(t *testing.T, svc control.Service, op, id string, in control.IncidentRequest) *control.Incident {
	t.Helper()
	out, err := svc.Execute(coordinator, control.Request{Op: op, ID: id, Key: control.Secret(), Incident: &in})
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out.Incident
}

// incidentOn opens the incident under key at generation g1.
func incidentOn(t *testing.T, svc control.Service, key control.IncidentKey) *control.Incident {
	t.Helper()
	key.Generation = "g1"
	return record(t, svc, "incident-open", "", control.IncidentRequest{IncidentKey: key})
}

func act(key, target, mode string) control.IncidentRequest {
	return control.IncidentRequest{Action: &control.RecoveryAction{Key: key, Action: "probe", Target: target, Mode: mode, Reason: "check"}}
}

// incidentsInEveryState records one incident in each state on the server.
func incidentsInEveryState(t *testing.T, e Env, svc control.Service) {
	t.Helper()
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", "## Outcome\nWorks\n").Item
	incidentOn(t, svc, control.IncidentKey{Class: "session", Cause: "idle", Target: task.ID})
	diagnosing := incidentOn(t, svc, control.IncidentKey{Class: "death", Cause: "crash", Target: task.ID})
	record(t, svc, "incident-round-start", diagnosing.ID, control.IncidentRequest{Round: &control.RecoveryRound{Key: "r1", Harness: "fake"}})
	acting := incidentOn(t, svc, control.IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox"})
	record(t, svc, "incident-action", acting.ID, act("x1", "devbox", "auto"))
	verifying := incidentOn(t, svc, control.IncidentKey{Class: "host", Cause: "tmux-lost", Host: "mac"})
	record(t, svc, "incident-action", verifying.ID, act("x1", "mac", "auto"))
	record(t, svc, "incident-apply", verifying.ID, control.IncidentRequest{Action: &control.RecoveryAction{Key: "x1"}})
	escalated := incidentOn(t, svc, control.IncidentKey{Class: "merge", Cause: "checks-pending", Target: task.ID})
	record(t, svc, "incident-escalate", escalated.ID, control.IncidentRequest{Reason: "no safe action"})
	closed := incidentOn(t, svc, control.IncidentKey{Class: "cleanup", Cause: "overdue", Target: task.ID})
	record(t, svc, "incident-round-start", closed.ID, control.IncidentRequest{Round: &control.RecoveryRound{Key: "r1", Harness: "fake"}})
	record(t, svc, "incident-round-end", closed.ID, control.IncidentRequest{Round: &control.RecoveryRound{Key: "r1", Outcome: "wait"}})
	record(t, svc, "incident-action", closed.ID, act("x1", task.ID, "advise"))
	record(t, svc, "incident-close", closed.ID, control.IncidentRequest{Reason: "recovered"})
}

func TestRecoveryStatusShowsTheHeldPolicyAndIncidentsInEveryState(t *testing.T) {
	e, svc := recoveryEnv(t, heldPolicy)
	incidentsInEveryState(t, e, svc)
	out := e.Out.(*bytes.Buffer)
	out.Reset()
	if code := Main([]string{"recovery", "status"}, e); code != 0 {
		t.Fatalf("text: %d: %s", code, e.Err)
	}
	got := out.String()
	for _, want := range []string{
		"Recovery policy revision a1b2c3, mode auto",
		"The [recovery] table is invalid since 2026-12-01T09:00:00Z, so this is the last good policy: [recovery] unknown mode \"manual\"\n",
		"max_diagnoses 3, max_interventions 2",
		"merge  auto    wait, escalate",
		"host   advise  escalate",
		"Active incidents",
		"i4  session  idle            t3 (g1)           open",
		"diagnosing",
		"1, last running",
		"host devbox (g1)",
		"acting",
		"probe devbox intent",
		"verifying",
		"probe mac applied",
		"escalated",
		"1 of 3 rounds, 0 of 2 interventions",
		"Recently closed incidents (newest 10)",
		"cleanup  overdue",
		"1, last wait",
		"probe t3 proposed",
		"recovered",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "second line") {
		t.Errorf("a cell holds more than one line:\n%s", got)
	}

	out.Reset()
	if code := Main([]string{"recovery", "status", "--json"}, e); code != 0 {
		t.Fatalf("json: %d: %s", code, e.Err)
	}
	var status control.RecoveryStatus
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	states := map[string]bool{}
	for _, inc := range append(status.Active, status.Recent...) {
		states[inc.State] = true
	}
	if status.Policy == nil || !status.Policy.LastGood || status.Policy.Revision != "a1b2c3" || len(states) != 6 || len(status.Active) != 5 || len(status.Recent) != 1 {
		t.Fatalf("json: policy %+v, states %v, %d active, %d recent", status.Policy, states, len(status.Active), len(status.Recent))
	}
}

func TestRecoveryStatusEmptyAndUnreadPolicies(t *testing.T) {
	for name, c := range map[string]struct {
		policy func() control.RecoveryPolicyStatus
		want   string
	}{
		"no coordinator": {nil, "This server runs no coordinator, so it holds no recovery policy."},
		"unread": {func() control.RecoveryPolicyStatus {
			return control.RecoveryPolicyStatus{Revision: "off1", Mode: "legacy"}
		}, "No pass has read hosts.toml yet"},
		"invalid at first": {func() control.RecoveryPolicyStatus {
			return control.RecoveryPolicyStatus{Read: true, Error: "bad bound", Revision: "off1", Mode: "legacy"}
		}, "no read was valid, so recovery is legacy everywhere: bad bound"},
	} {
		e, _ := recoveryEnv(t, c.policy)
		if code := Main([]string{"recovery", "status"}, e); code != 0 {
			t.Fatalf("%s: %d: %s", name, code, e.Err)
		}
		got := e.Out.(*bytes.Buffer).String()
		if !strings.Contains(got, c.want) || !strings.Contains(got, "No active incidents.") || !strings.Contains(got, "No closed incidents.") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

func TestRecoveryStatusUsageAndRefusals(t *testing.T) {
	e, svc := recoveryEnv(t, heldPolicy)
	for _, args := range [][]string{{"recovery"}, {"recovery", "show"}, {"recovery", "status", "extra"}, {"recovery", "--json"}} {
		e.Err.(*bytes.Buffer).Reset()
		if code := Main(args, e); code != 2 || e.Err.(*bytes.Buffer).String() != "usage: engine recovery status [--json]\n" {
			t.Errorf("%v: %d: %s", args, code, e.Err)
		}
	}
	if !strings.Contains(Usage, "engine recovery status [--json]\n") {
		t.Error("the usage does not show recovery status")
	}
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", "## Outcome\nWorks\n").Item
	command(t, e, "plan", "approve", plan.ID, "--version", "1")
	operator := control.Actor{Name: "operator", Role: "operator"}
	out, err := svc.Execute(operator, control.Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude", Key: "dispatch"})
	if err != nil {
		t.Fatal(err)
	}
	worker := e
	worker.Client = &control.Client{URL: e.Client.URL, Token: out.Credential}
	worker.Out, worker.Err = &bytes.Buffer{}, &bytes.Buffer{}
	if code := Main([]string{"recovery", "status"}, worker); code != 1 || !strings.Contains(worker.Err.(*bytes.Buffer).String(), "requires the operator") {
		t.Errorf("a worker's recovery status exited %d: %s", code, worker.Err)
	}
	e.Client = &control.Client{URL: "http://127.0.0.1:1", Token: control.Secret()}
	if code := Main([]string{"recovery", "status", "--json"}, e); code != 1 {
		t.Errorf("an unreachable server: %d", code)
	}
}

// An outage the watcher reported shows among the closed incidents, its
// rounds and its verified start with it.
func TestRecoveryStatusShowsAReportedOutage(t *testing.T) {
	e, svc := recoveryEnv(t, heldPolicy)
	since := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	rep := control.OutageReport{Host: "devbox", Outage: "devbox@2026-12-01T08:00:00Z", Since: since, Last: since.Add(3 * time.Minute), Ended: since.Add(4 * time.Minute), Failures: 4,
		Rounds:  []control.RecoveryRound{{Key: "r1", Harness: "claude", Started: since.Add(time.Minute), Ended: since.Add(2 * time.Minute), Outcome: "start-service"}},
		Actions: []control.RecoveryAction{{Key: "start-service/r1", Action: "start-service", Target: "host:devbox", Mode: "auto", Status: control.ActionVerified, Result: "the server answers again"}},
		Outcome: "the server answers again after recovery started its unit"}
	if _, err := svc.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "outage-report", Key: "outage/1", Outage: &rep}); err != nil {
		t.Fatal(err)
	}
	out := e.Out.(*bytes.Buffer)
	out.Reset()
	if code := Main([]string{"recovery", "status"}, e); code != 0 {
		t.Fatalf("exit %d: %s", code, e.Err)
	}
	for _, want := range []string{"server  unanswered", "host devbox (devbox@2026-12-01T08:00:00Z)", "closed", "1, last start-service",
		"start-service host:devbox verified: the server answers again", "the server answers again after recovery started its unit"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
