package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The records these tests store are the end states the recovery scenario
// suite in internal/controlrun proves a stalled merge request reaches: in
// auto a closed incident whose rework was verified, in advise an open one
// whose rework is only proposed.

// policyView is p as a coordinator shows it to the recovery-status op once a
// pass has read hosts.toml.
func policyView(p recovery.Policy) control.RecoveryPolicyStatus {
	out := control.RecoveryPolicyStatus{Read: true, Revision: p.Revision, Mode: string(p.Mode)}
	for _, b := range recovery.Bounds {
		out.Limits = append(out.Limits, control.RecoveryLimit{Key: b.Key, Value: p.Limit(b.Key)})
	}
	for _, class := range recovery.Classes {
		cp := p.Class(class)
		row := control.RecoveryClassPolicy{Class: string(class), Mode: string(cp.Mode), Actions: []string{}}
		for _, a := range cp.Actions {
			row.Actions = append(row.Actions, string(a))
		}
		out.Classes = append(out.Classes, row)
	}
	return out
}

// stalledMerge is a merge incident on t3 whose one diagnosis decided rework,
// the action in status; settled closes the incident.
func stalledMerge(policy recovery.Policy, status string, settled bool) control.Incident {
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	inc := control.Incident{
		ID:          "i1",
		IncidentKey: control.IncidentKey{Class: string(recovery.Merge), Cause: "checks-pending", Target: "t3", Generation: "a1"},
		Attempt:     "a1", Opened: at, Seen: at, Observations: 1,
		Evidence: control.RecoveryEvidence{Summary: "its checks were pending past the bound"},
		Rounds: []control.RecoveryRound{{Key: "r1", Policy: policy.Revision, Started: at, Ended: at.Add(time.Minute),
			Millis: 60000, Outcome: "decided " + string(recovery.Rework)}},
		Actions: []control.RecoveryAction{{Key: "x1", Round: "r1", Action: string(recovery.Rework), Target: "t3",
			Reason: "the head's checks will not finish", Mode: string(policy.Mode), Status: status, Recorded: at.Add(time.Minute)}},
	}
	if settled {
		inc.Actions[0].Applied, inc.Actions[0].Settled = at.Add(2*time.Minute), at.Add(3*time.Minute)
		inc.Closed, inc.Reason = at.Add(3*time.Minute), "the task requested its merge at a new head"
	}
	return inc
}

// recoveryStatus runs engine recovery status with args against a server whose
// store holds inc and whose coordinator holds policy.
func recoveryStatus(t *testing.T, policy recovery.Policy, inc control.Incident, args ...string) string {
	t.Helper()
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.Write(context.Background(), func(tx *control.Tx) error { tx.PutIncident(inc); return nil }); err != nil {
		t.Fatal(err)
	}
	token := control.Secret()
	svc := control.Service{Store: store, RecoveryPolicy: func() control.RecoveryPolicyStatus { return policyView(policy) }}
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err = os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile}[k]
	}
	var out, errOut bytes.Buffer
	if code := Run(append([]string{"recovery", "status"}, args...), Env{In: strings.NewReader(""), Out: &out, Err: &errOut,
		Getenv: getenv, Home: t.TempDir()}); code != 0 {
		t.Fatalf("engine recovery status %v: exit %d: %s", args, code, errOut.String())
	}
	return out.String()
}

// After a stalled merge request is returned for rework under the shipped
// default, engine recovery status shows the default policy, and the closed
// incident with its evidence, its round and the rework verified.
func TestRecoveryStatusAfterAnAutoRework(t *testing.T) {
	t.Parallel()
	policy := recovery.Default()
	inc := stalledMerge(policy, control.ActionVerified, true)
	got := recoveryStatus(t, policy, inc)
	for _, want := range []string{
		"Recovery policy revision " + policy.Revision + ", mode auto",
		"session   auto  wait, wake, restart, move, escalate",
		"No active incidents.",
		"Recently closed incidents (newest 10)",
		"merge  checks-pending",
		"1, last decided rework",
		"rework t3 verified",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	var st control.RecoveryStatus
	if err := json.Unmarshal([]byte(recoveryStatus(t, policy, inc, "--json")), &st); err != nil {
		t.Fatal(err)
	}
	if st.Policy == nil || st.Policy.Revision != policy.Revision || len(st.Active) != 0 || len(st.Recent) != 1 {
		t.Fatalf("json: %+v", st)
	}
	r := st.Recent[0]
	if r.Evidence.Summary == "" || len(r.Rounds) != 1 || r.Rounds[0].Policy != policy.Revision ||
		len(r.Actions) != 1 || r.Actions[0].Status != control.ActionVerified || r.Actions[0].Reason == "" {
		t.Fatalf("json incident: %+v", r)
	}
}

// After an advised one, the status shows the advise policy and the action
// only proposed.
func TestRecoveryStatusAfterAnAdvisedRework(t *testing.T) {
	t.Parallel()
	policy := recovery.Effective(recovery.Settings{Mode: recovery.Advise})
	got := recoveryStatus(t, policy, stalledMerge(policy, control.ActionProposed, false))
	for _, want := range []string{"mode advise", "Active incidents", "rework t3 proposed", "No closed incidents."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
