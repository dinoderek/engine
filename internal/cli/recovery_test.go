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
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	token := control.Secret()
	server := httptest.NewServer(control.Handler(control.Service{Store: store}, token, t.Logf))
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
	var out bytes.Buffer
	if Run([]string{"help"}, Env{Out: &out}) != 0 || !strings.Contains(out.String(), "recovery status [--json]") {
		t.Errorf("the usage lacks engine recovery status:\n%s", out.String())
	}
}
