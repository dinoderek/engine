package controlrun_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/cli"
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlrun"
	"github.com/dinoderek/engine/internal/recovery"
)

// status runs engine recovery status with args against a server on c's
// store, whose recovery-status op reads the policy c holds.
func status(t *testing.T, c *controlrun.Coordinator, args ...string) string {
	t.Helper()
	svc := c.Service
	svc.RecoveryPolicy = c.RecoveryStatus
	token := control.Secret()
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile}[k]
	}
	var out, errOut bytes.Buffer
	if code := cli.Run(append([]string{"recovery", "status"}, args...), cli.Env{In: strings.NewReader(""), Out: &out, Err: &errOut,
		Getenv: getenv, Home: t.TempDir()}); code != 0 {
		t.Fatalf("engine recovery status %v: exit %d: %s", args, code, errOut.String())
	}
	return out.String()
}

// After a stalled merge request is returned for rework under the shipped
// default, engine recovery status shows the default policy, and the closed
// incident with its evidence, its round and the rework verified.
func TestRecoveryStatusAfterAnAutoScenario(t *testing.T) {
	t.Parallel()
	c := controlrun.RunScenario(t, recovery.Merge, "stalled", recovery.Auto)
	got := status(t, c)
	for _, want := range []string{
		"Recovery policy revision " + recovery.Default().Revision + ", mode auto",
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
	if err := json.Unmarshal([]byte(status(t, c, "--json")), &st); err != nil {
		t.Fatal(err)
	}
	if st.Policy == nil || st.Policy.Revision != recovery.Default().Revision || len(st.Active) != 0 || len(st.Recent) != 1 {
		t.Fatalf("json: %+v", st)
	}
	inc := st.Recent[0]
	if inc.Evidence.Summary == "" || len(inc.Rounds) != 1 || inc.Rounds[0].Policy != recovery.Default().Revision ||
		len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionVerified || inc.Actions[0].Reason == "" {
		t.Fatalf("json incident: %+v", inc)
	}
}

// After an advised scenario, the status shows the advise policy and the
// action only proposed.
func TestRecoveryStatusAfterAnAdvisedScenario(t *testing.T) {
	t.Parallel()
	c := controlrun.RunScenario(t, recovery.Merge, "stalled", recovery.Advise)
	got := status(t, c)
	for _, want := range []string{"mode advise", "Active incidents", "rework t3 proposed"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
