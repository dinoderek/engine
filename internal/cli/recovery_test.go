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

// engine recovery status is a server command: it reads the server, and its
// usage is its own.
func TestRecoveryStatusCommandLine(t *testing.T) {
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
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err = os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile}[k]
	}
	for _, c := range []struct {
		args         []string
		code         int
		stdout, errs string
	}{
		{[]string{"recovery"}, 2, "", "usage: engine recovery status [--json]"},
		{[]string{"recovery", "status"}, 0, "No active incidents.", ""},
		{[]string{"recovery", "status", "--json"}, 0, `"active": []`, ""},
	} {
		var out, errOut bytes.Buffer
		code := Run(c.args, Env{In: strings.NewReader(""), Out: &out, Err: &errOut, Getenv: getenv, Home: t.TempDir()})
		if code != c.code || !strings.Contains(out.String(), c.stdout) || !strings.Contains(errOut.String(), c.errs) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, out.String(), errOut.String())
		}
	}
	workerFile := filepath.Join(t.TempDir(), "worker")
	if err = os.WriteFile(workerFile, []byte(workerToken(t, svc)), 0o600); err != nil {
		t.Fatal(err)
	}
	asWorker := func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": workerFile}[k]
	}
	var errOut bytes.Buffer
	if code := Run([]string{"recovery", "status"}, Env{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &errOut, Getenv: asWorker, Home: t.TempDir()}); code != 1 || !strings.Contains(errOut.String(), "requires the operator") {
		t.Errorf("a worker's recovery status: exit %d, stderr %q", code, errOut.String())
	}
	var out bytes.Buffer
	if Run([]string{"help"}, Env{Out: &out}) != 0 || !strings.Contains(out.String(), "recovery status [--json]") {
		t.Errorf("the usage lacks engine recovery status:\n%s", out.String())
	}
}

// workerToken is the execution credential of a task dispatched on svc.
func workerToken(t *testing.T, svc control.Service) string {
	t.Helper()
	operator := control.Actor{Name: "operator", Role: "operator"}
	do := func(r control.Request) control.Response {
		r.Key = control.Secret()
		out, err := svc.Execute(operator, r)
		if err != nil {
			t.Fatalf("%s: %v", r.Op, err)
		}
		return out
	}
	repo := do(control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "ssh://example.test/demo"}}).Item
	plan := do(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "Feature", Body: "Requirements"}}).Item
	task := do(control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Task", Body: "## Outcome\nWorks\n"}}).Item
	do(control.Request{Op: "approve", ID: plan.ID, Version: 1})
	return do(control.Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}).Credential
}
