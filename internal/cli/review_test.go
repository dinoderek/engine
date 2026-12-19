package cli

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// engine review, timeline and export are server commands: a session submits
// its round, and the operator reads a task's rounds, metrics, timeline and
// exports.
func TestReviewCommandLine(t *testing.T) {
	t.Parallel()
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	token := control.Secret()
	svc := control.Service{Store: store}
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	operatorFile, workerFile := filepath.Join(t.TempDir(), "token"), filepath.Join(t.TempDir(), "worker")
	if err = os.WriteFile(operatorFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(workerFile, []byte(workerToken(t, svc)), 0o600); err != nil {
		t.Fatal(err)
	}
	as := func(file string) func(string) string {
		return func(k string) string {
			return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": file}[k]
		}
	}
	report := "Verdict: APPROVED\n\n```engine-findings\n[]\n```\n"
	submit := []string{"review", "submit", "t3", "--round", "1", "--reason", "initial", "--base", strings.Repeat("1", 40), "--head", strings.Repeat("2", 40),
		"--harness", "harness-x", "--model", "model-y", "--started", "2026-01-02T15:04:05Z", "--report-file", "-"}
	for _, c := range []struct {
		args         []string
		getenv       func(string) string
		code         int
		stdout, errs string
	}{
		{[]string{"review"}, as(operatorFile), 2, "", "usage: engine review submit <task-id>"},
		{[]string{"review", "list", "t3"}, as(operatorFile), 0, "No review rounds.", ""},
		{submit, as(operatorFile), 1, "", "only the task's execution can submit"},
		{submit, as(workerFile), 0, `"verdict": "APPROVED"`, ""},
		{[]string{"review", "list", "t3", "--json"}, as(operatorFile), 0, `"findings_state": "parsed"`, ""},
		{[]string{"review", "metrics", "--task", "t3"}, as(operatorFile), 0, "Tasks reviewed", ""},
		{[]string{"timeline", "t3"}, as(operatorFile), 0, "round 1 (initial) by model-y: APPROVED", ""},
		{[]string{"export", "reviews"}, as(operatorFile), 0, `"verdict":"APPROVED"`, ""},
	} {
		var out, errOut bytes.Buffer
		code := Run(c.args, Env{In: strings.NewReader(report), Out: &out, Err: &errOut, Getenv: c.getenv, Home: t.TempDir()})
		if code != c.code || !strings.Contains(out.String(), c.stdout) || !strings.Contains(errOut.String(), c.errs) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, out.String(), errOut.String())
		}
	}
	var out bytes.Buffer
	if Run([]string{"help"}, Env{Out: &out}) != 0 || !strings.Contains(out.String(), "review submit|dispose|list|metrics") || !strings.Contains(out.String(), "export reviews|timeline") {
		t.Errorf("the usage lacks engine review:\n%s", out.String())
	}
}
