package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// gateRunsServer is a control server holding owner/demo with two stored
// runs, and the environment that reaches it as the operator.
func gateRunsServer(t *testing.T) func(string) string {
	t.Helper()
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	token := control.Secret()
	svc := control.Service{Store: store, Now: func() time.Time { return time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC) }}
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	operator := control.Actor{Name: "operator", Role: "operator"}
	do := func(r control.Request) {
		r.Key = control.Secret()
		if _, err := svc.Execute(operator, r); err != nil {
			t.Fatalf("%s: %v", r.Op, err)
		}
	}
	do(control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "ssh://example.test/demo"}})
	for i, id := range []string{"20261219T201500Z-4f2a", "20261219T203000Z-77aa"} {
		rec := gate.Record{
			Run: gate.Run{Run: id, Repo: "owner/demo", Host: "mac", Lanes: "lint,unit", Started: time.Date(2026, 12, 19, 20, 15+15*i, 0, 0, time.UTC),
				Seconds: 84.2, Result: gate.Pass, Writer: "0.27.0"},
			Lanes: []gate.Lane{{Name: "lint", Seconds: 3.1, Result: gate.Pass, Level: gate.LevelLane},
				{Name: "unit", Seconds: 84.2, Result: gate.Pass, Level: gate.LevelCoverage}},
			Coverage: []gate.Coverage{{Lane: "unit", Scope: gate.ScopeTotal, Unit: gate.UnitStatements, Covered: 812, Total: 960}},
		}
		data, err := gate.Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		do(control.Request{Op: "gate-submit", Body: string(data)})
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err = os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile}[k]
	}
}

func gateRuns(t *testing.T, getenv func(string) string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"gate", "runs"}, args...), Env{In: strings.NewReader(""), Out: &out, Err: &errOut, Getenv: getenv, Home: t.TempDir()})
	return code, out.String(), errOut.String()
}

// engine gate runs prints a repository's stored runs, newest first, a line
// each or as JSON; an unknown repository or a usage error is its own exit.
func TestGateRunsCommandLine(t *testing.T) {
	t.Parallel()
	getenv := gateRunsServer(t)
	code, out, errOut := gateRuns(t, getenv, "owner/demo")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || errOut != "" || len(lines) != 3 {
		t.Fatalf("text: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(lines[0], "LOAD") || strings.Contains(lines[0], "VERDICT") {
		t.Error(lines[0])
	}
	for i, want := range []string{"STARTED               RUN", "2026-12-19T20:30:00Z  20261219T203000Z-77aa  mac   pass    -     84.2     submitted  lint lane pass 3.1s, unit coverage pass 84.2s  unit 84.6% statements  -",
		"2026-12-19T20:15:00Z  20261219T201500Z-4f2a"} {
		if !strings.HasPrefix(lines[i], want) {
			t.Errorf("line %d: %q\nwant %q", i, lines[i], want)
		}
	}
	code, out, _ = gateRuns(t, getenv, "--json", "owner/demo", "--limit", "1")
	var runs []control.StoredGateRun
	if code != 0 || json.Unmarshal([]byte(out), &runs) != nil || len(runs) != 1 || runs[0].Run.Run != "20261219T203000Z-77aa" ||
		runs[0].Arrival != control.ArrivalSubmitted || len(runs[0].Lanes) != 2 || len(runs[0].Coverage) != 1 {
		t.Errorf("--json --limit 1: exit %d, %s", code, out)
	}
	if j := runs[0].Judgement; j == nil || j.Baseline != 1 || !strings.Contains(out, `"overlaps": 0`) || strings.Contains(out, "verdict") {
		t.Errorf("--json: the run's judgement %+v, want one baseline run", j)
	}
	if code, out, errOut = gateRuns(t, getenv, "owner/unknown"); code != 1 || out != "" || !strings.Contains(errOut, "engine gate runs: no repository owner/unknown is registered") {
		t.Errorf("an unknown repo: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, args := range [][]string{nil, {"a", "b"}, {"owner/demo", "--limit"}, {"owner/demo", "--limit", "0"}, {"owner/demo", "--all"}} {
		if code, _, errOut := gateRuns(t, getenv, args...); code != 2 || !strings.Contains(errOut, "usage: engine gate record") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	var help bytes.Buffer
	if Run([]string{"help"}, Env{Out: &help}) != 0 || !strings.Contains(help.String(), "gate runs <repo> [--json] [--limit <n>]") {
		t.Errorf("the usage lacks engine gate runs:\n%s", help.String())
	}
}

// A reply the server cut says so on stderr, after the runs it holds. Each
// line names its run's load and drift, a run with none a dash.
func TestGateRunsSaysWhenTheReplyLeftRunsOut(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		drift := []gate.Drift{{Kind: gate.KindRun, Seconds: 15, Baseline: 10}, {Kind: gate.KindLane, Name: "unit", Seconds: 5, Baseline: 10},
			{Kind: gate.KindPackage, Lane: "unit", Name: "internal/cli", Seconds: 3, Baseline: 2}}
		_ = json.NewEncoder(w).Encode(control.Response{GateRuns: []control.StoredGateRun{{Run: gate.Run{Run: "r1"}, Arrival: control.ArrivalSummary},
			{Run: gate.Run{Run: "r2"}, Load: &gate.Load{Peak: 1.25, End: &gate.Sample{}}, Overlaps: 2, Judgement: &gate.Judgement{Drift: drift}}}, GateRunsCut: true})
	}))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(control.Secret()), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile}[k]
	}
	code, out, errOut := gateRuns(t, getenv, "owner/demo")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 3 || errOut != "engine gate runs: the 2 newest runs fill the reply; older ones are left out\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(lines[1], " r1 ") || !strings.HasSuffix(lines[1], "  -") {
		t.Errorf("a run with no judgement: %q", lines[1])
	}
	if !strings.Contains(lines[2], "1.25 (2 overlaps)") || !strings.HasSuffix(lines[2], "run +50%, lane unit -50%, package unit/internal/cli +50%") {
		t.Errorf("a run with drift: %q", lines[2])
	}
}
