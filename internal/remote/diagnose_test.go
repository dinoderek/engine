package remote

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/hostops"
)

// diagnoseHome is a host, devbox, whose harness "fake" is a script that
// prints the evidence it reads back as its answer.
func diagnoseHome(t *testing.T) hostops.Deps {
	t.Helper()
	home, tmp := t.TempDir(), t.TempDir()
	files := map[string]string{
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
tiers.diagnostician = { model = "tiny", effort = "minimal" }

[host.devbox]
address = "me@devbox"
harnesses = ["fake"]
ram_gb = 16
bin = { fake = "~/bin/fake" }
`,
		"bin/fake": "#!/bin/sh\ncat\n",
	}
	for name, content := range files {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vars := map[string]string{"PATH": os.Getenv("PATH"), "TMPDIR": tmp}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return hostops.Deps{Home: home, Getenv: func(k string) string { return vars[k] }, Now: func() time.Time { return at },
		Harnesses: harness.NewAdapters(&harnesstest.Fake{Called: "fake"})}
}

// A diagnosis runs the real op and process alike in process and over SSH,
// the request travelling on the op's standard input.
func TestDiagnoseRepliesAlikeOverSSHAndLocally(t *testing.T) {
	d := diagnoseHome(t)
	r := hostops.DiagnoseRequest{Harness: "fake", Prompt: "choose", Schema: json.RawMessage(`{"type":"object"}`),
		Evidence: json.RawMessage(`{"seen":"it"}`), TimeoutSeconds: 30}
	local, err := Local{Deps: d}.Diagnose(r)
	if err != nil || local.Answer != `{"seen":"it"}` || local.Model != "tiny" || local.Effort != "minimal" || local.Failed != "" {
		t.Fatalf("local: %+v, %v", local, err)
	}
	var lines []string
	exec := inProcess(d)
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(in io.Reader, out, errOut io.Writer, name string, args ...string) (int, error) {
		lines = append(lines, args[len(args)-1])
		return exec(in, out, errOut, name, args...)
	}}
	remote, err := ssh.Diagnose(r)
	if err != nil || remote != local {
		t.Fatalf("ssh %+v, %v; local %+v", remote, err, local)
	}
	if len(lines) != 1 || lines[0] != "'engine' 'host' 'diagnose' '--json'" {
		t.Errorf("ssh ran %q; the request belongs on stdin", lines)
	}
	r.Harness = ""
	var refused *hostops.RefusedError
	for name, c := range map[string]Client{"local": Local{Deps: d}, "ssh": ssh} {
		if got, err := c.Diagnose(r); !errors.As(err, &refused) || !strings.Contains(err.Error(), "no harness") {
			t.Errorf("%s: %+v, %v; want the op's refusal", name, got, err)
		}
	}
}

// A host whose engine predates the op is told to run engine setup.
func TestDiagnoseOnAnOlderHost(t *testing.T) {
	older := SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
		_, err := io.WriteString(out, `{`+envelope+`,"error":"unknown op \"diagnose\"; nothing was changed","refused":true}`)
		return 1, err
	}}
	var outdated *OutdatedError
	if _, err := older.Diagnose(hostops.DiagnoseRequest{}); !errors.As(err, &outdated) || outdated.Op != "diagnose" {
		t.Errorf("an older host: %v", err)
	}
}
