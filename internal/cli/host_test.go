package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
)

func TestHostCommandLine(t *testing.T) {
	t.Parallel()
	none := func(string) string { return "" }
	cases := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"usage", []string{"host"}, 2, "", "usage: engine host <op> --json"},
		{"no --json", []string{"host", "status"}, 2, "", "usage: engine host <op> --json"},
		{"a refusal is a JSON reply", []string{"host", "status", "--json"}, 1, `"refused":true`, ""},
	}
	for _, c := range cases {
		var out, errOut bytes.Buffer
		env := Env{In: strings.NewReader(""), Out: &out, Err: &errOut, Getenv: none, Home: t.TempDir()}
		code := Run(c.args, env)
		if code != c.code || !strings.Contains(out.String(), c.stdout) || !strings.Contains(errOut.String(), c.stderr) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", c.name, code, out.String(), errOut.String())
		}
	}
	var out bytes.Buffer
	if Run([]string{"help"}, Env{Out: &out}) != 0 || !strings.Contains(out.String(), "host <op> --json") {
		t.Errorf("the usage lacks engine host:\n%s", out.String())
	}
}

// engine host diagnose reads its request on stdin and prints one reply in
// the envelope: the answer, or a refusal with its cause.
func TestHostDiagnoseCommandLine(t *testing.T) {
	t.Parallel()
	home, tmp := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{
		".config/engine/host": "devbox\n",
		".config/engine/hosts.toml": `default_harness = "fake"
gb_per_session = 8
reserve_gb = 8

[harness.fake]
max_sessions = 1
launch = "{bin} --model {model} --effort {effort}"
tiers.deep     = { model = "big", effort = "high" }
tiers.standard = { model = "mid", effort = "medium" }
tiers.light    = { model = "small", effort = "low" }

[host.devbox]
address = "me@devbox"
harnesses = ["fake"]
ram_gb = 16
bin = { fake = "~/bin/fake" }
`,
		"bin/fake": "#!/bin/sh\necho '{\"action\":\"wait\"}'\n",
	} {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake := &harnesstest.Fake{Called: "fake"}
	vars := map[string]string{"PATH": os.Getenv("PATH"), "TMPDIR": tmp}
	request := `{"harness":"fake","prompt":"choose","schema":{"type":"object"},"evidence":{"a":1},"timeout_seconds":30}`
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	run := func() (int, map[string]any) {
		var out, errOut bytes.Buffer
		env := Env{In: strings.NewReader(request), Out: &out, Err: &errOut, Getenv: func(k string) string { return vars[k] }, Home: home,
			Now: func() time.Time { return at }, Harnesses: harness.NewAdapters(fake)}
		code := Run([]string{"host", "diagnose", "--json"}, env)
		var reply map[string]any
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatalf("stdout %q, stderr %q: %v", out.String(), errOut.String(), err)
		}
		return code, reply
	}
	code, reply := run()
	if code != 0 || reply["answer"] != `{"action":"wait"}` || reply["model"] != "small" || reply["effort"] != "low" ||
		reply["exit"] != 0.0 || reply["host"] != "devbox" || reply["protocol"] == nil {
		t.Errorf("success: exit %d, reply %v", code, reply)
	}
	fake.Diagnosis.SignedOut = true
	code, reply = run()
	if code != 1 || reply["refused"] != true || reply["cause"] != "config" || !strings.Contains(reply["error"].(string), "signed out") {
		t.Errorf("signed out: exit %d, reply %v", code, reply)
	}
}
