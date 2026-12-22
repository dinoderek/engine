package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

var timingsStart = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)

// timingsRecord is a passing run of one lane, unit, on trunk: one package
// and one test, the test taking testSeconds, and total and package
// coverage.
func timingsRecord(run string, started time.Time, testSeconds float64, covered int) gate.Record {
	return gate.Record{
		Run: gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: run, Repo: "owner/demo", Host: "mac", OS: "linux", CPUs: 4, Commit: "0123456789abcdef" + run,
			Branch: "trunk", Lanes: "unit", Started: started, Seconds: 10, Result: gate.Pass, Writer: "0.29.0"},
		Lanes:    []gate.Lane{{Kind: gate.KindLane, Name: "unit", Seconds: 10, Result: gate.Pass, Level: gate.LevelCoverage}},
		Packages: []gate.Package{{Kind: gate.KindPackage, Lane: "unit", Name: "internal/x", Seconds: 8, Result: gate.Pass}},
		Tests:    []gate.Test{{Kind: gate.KindTest, Lane: "unit", Name: "internal/x TestA", Seconds: testSeconds, Result: gate.Pass}},
		Coverage: []gate.Coverage{{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopeTotal, Unit: gate.UnitStatements, Covered: covered, Total: 100},
			{Kind: gate.KindCoverage, Lane: "unit", Scope: gate.ScopePackage, Name: "internal/x", Unit: gate.UnitStatements, Covered: covered, Total: 100}},
	}
}

// timingsWorld is a control server holding owner/demo (r1), with seven
// default-branch runs whose last has a straggling test, a task run of a
// done plan, and owner/other (r2) with no history; the environment that
// reaches it as the operator; and a fake gh answering trunk, counting its
// calls.
type timingsWorld struct {
	store   *control.Store
	svc     control.Service
	server  *httptest.Server
	token   string
	getenv  func(string) string
	ghCalls atomic.Int32
	ghReply string
}

func newTimingsWorld(t *testing.T) *timingsWorld {
	t.Helper()
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	token := control.Secret()
	now := timingsStart.Add(24 * time.Hour)
	svc := control.Service{Store: store, Now: func() time.Time { return now },
		FreeSpace: func(string) (uint64, error) { return 100 << 30, nil }}
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	operator := control.Actor{Name: "operator", Role: "operator"}
	for _, slug := range []string{"owner/demo", "owner/other"} {
		_, err = svc.Execute(operator, control.Request{Op: "create", Key: control.Secret(), Item: control.Item{Kind: "repo", Title: slug, Slug: slug, Remote: "ssh://example.test/" + slug}})
		if err != nil {
			t.Fatal(err)
		}
	}
	err = store.Write(context.Background(), func(tx *control.Tx) error {
		tx.PutItem(control.Item{ID: "p10", Kind: "plan", Repo: "r1", State: "done"})
		tx.AppendUpdate(operator, control.Request{ID: "p10"}, "state", "done", now)
		tx.PutItem(control.Item{ID: "t11", Kind: "task", Repo: "r1", Plan: "p10", State: "done"})
		put := func(task, arrival string, rec gate.Record) {
			tx.PutGateRun(control.StoredGateRun{RepoID: "r1", Task: task, Run: rec.Run, Arrival: arrival, Stored: rec.Run.Started}, rec, rec.Run.Started.Add(90*24*time.Hour))
		}
		for i := range 7 {
			test := 1.0
			if i == 6 {
				test = 5
			}
			put("", control.ArrivalSubmitted, timingsRecord(fmt.Sprintf("run-%d", i), timingsStart.Add(time.Duration(i)*10*time.Minute), test, 80))
		}
		task := timingsRecord("task-run", timingsStart.Add(2*time.Hour), 1, 83)
		task.Run.Branch, task.Run.Dirty = "feat/x", true
		put("t11", control.ArrivalArchived, task)
		return tx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err = os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &timingsWorld{store: store, svc: svc, server: server, token: token, ghReply: `{"defaultBranchRef":{"name":"trunk"}}`}
	w.getenv = func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile}[k]
	}
	return w
}

func (w *timingsWorld) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	gh := func(_ context.Context, args ...string) ([]byte, error) {
		w.ghCalls.Add(1)
		if strings.Join(args, " ") != "repo view owner/demo --json defaultBranchRef" {
			return nil, fmt.Errorf("unexpected gh %q", args)
		}
		return []byte(w.ghReply), nil
	}
	code := Run(append([]string{"timings"}, args...), Env{In: strings.NewReader(""), Out: &out, Err: &errOut, Getenv: w.getenv, Home: t.TempDir(), GH: gh,
		Now: func() time.Time { return timingsStart }})
	return code, out.String(), errOut.String()
}

// Every view prints in text and as JSON, the same for the repository named
// by ID or by slug; trend takes a key as slow prints it; coverage asks gh
// for the default branch; --adoption reports every repository.
func TestTimingsCommandLineViews(t *testing.T) {
	t.Parallel()
	w := newTimingsWorld(t)
	key := "test:unit:internal/x TestA"
	for _, c := range []struct {
		args  []string
		lines []string
	}{
		{nil, []string{"r1 runs: 8 runs selected (limit 20)", "task-run  mac   t11", "unit coverage pass 10.0s", "provisional"}},
		{[]string{"runs", "--host", "mac", "--limit", "2"}, []string{"r1 runs: 2 runs selected (limit 2, host mac)", "task-run", "run-6"}},
		{[]string{"slow"}, []string{"lane     10.0s   8", "package  8.0s    8", "test     1.0s    8", key}},
		{[]string{"trend", key}, []string{"r1 trend " + key + ": 8 runs selected", "run-0", "run-6     mac   -     pass", "5.0s     pass"}},
		{[]string{"stragglers"}, []string{"run-6", "5.0s     1.0s       6", key}},
		{[]string{"coverage"}, []string{"default branch trunk from gh", "0123456789ab  unit  statements  package-rows", "t11   unit  statements  +3.00 pp",
			"83.00% 83/100 task-run 2026-12-19T11:00:00Z 0123456789ab dirty"}},
		{[]string{"adoption"}, []string{"r1 adoption: 1 repository\n", "r1 owner/demo: plan p10, routes archived 1", "lane unit: highest coverage; coverage archived 1"}},
	} {
		checkView(t, w, c.args, c.lines)
	}
	code, out, _ := w.run(t, "--adoption", "--limit", "1")
	if code != 0 || !strings.HasPrefix(out, "adoption: 1 repository (limit 1)\nr1 owner/demo: plan p10") ||
		!strings.HasSuffix(out, "next page: engine timings --adoption --limit 1 --cursor "+cursorOf(t, out)+"\n") {
		t.Fatalf("--adoption --limit 1: exit %d\n%s", code, out)
	}
	code, out, _ = w.run(t, "--adoption", "--limit", "1", "--cursor", cursorOf(t, out), "--json")
	var page control.GateReport
	if code != 0 || json.Unmarshal([]byte(out), &page) != nil || len(page.Adoption) != 1 || page.Adoption[0].Repo != "r2" ||
		page.Adoption[0].Detail != control.NoCompletedPlan || page.Next != "" {
		t.Errorf("the next adoption page: exit %d\n%s", code, out)
	}
	if n := w.ghCalls.Load(); n != 4 {
		t.Errorf("gh ran %d times, want once a coverage call", n)
	}
}

// checkView runs args against r1 by ID and by slug, in text and JSON: each
// succeeds, its text holds lines, its JSON names r1, and the ID and slug
// print the same.
func checkView(t *testing.T, w *timingsWorld, args, lines []string) {
	t.Helper()
	var outs []string
	for _, repo := range []string{"r1", "owner/demo"} {
		code, out, errOut := w.run(t, append([]string{repo}, args...)...)
		if code != 0 || errOut != "" {
			t.Fatalf("%s %q: exit %d, stderr %q\n%s", repo, args, code, errOut, out)
		}
		for _, line := range lines {
			if !strings.Contains(out, line) {
				t.Errorf("%s %q lacks %q:\n%s", repo, args, line, out)
			}
		}
		_, js, _ := w.run(t, append([]string{repo, "--json"}, args...)...)
		var reply map[string]any
		if err := json.Unmarshal([]byte(js), &reply); err != nil || reply["repo"] != "r1" {
			t.Errorf("%s %q --json: %v\n%s", repo, args, err, js)
		}
		outs = append(outs, out, js)
	}
	if outs[0] != outs[2] || outs[1] != outs[3] {
		t.Errorf("%q differs by ID and slug:\n%s\n%s", args, outs[0], outs[2])
	}
}

// cursorOf is the cursor a text page's last line names.
func cursorOf(t *testing.T, out string) string {
	t.Helper()
	_, cursor, ok := strings.Cut(out, "--cursor ")
	if !ok {
		t.Fatalf("no cursor in:\n%s", out)
	}
	return strings.TrimSpace(cursor)
}

// An empty history exits 0 in every view; gh failing leaves coverage's gap
// labelled and says why.
func TestTimingsCommandLineEmptyAndUnresolved(t *testing.T) {
	t.Parallel()
	w := newTimingsWorld(t)
	for _, args := range [][]string{{"runs"}, {"slow"}, {"stragglers"}, {"adoption"}, {"coverage", "--default-branch", "main"}} {
		if code, out, errOut := w.run(t, append([]string{"owner/other"}, args...)...); code != 0 || errOut != "" || !strings.Contains(out, "no") {
			t.Errorf("%q of an empty history: exit %d\n%s%s", args, code, out, errOut)
		}
	}
	if code, out, _ := w.run(t, "owner/other", "trend", "run"); code != 0 || !strings.Contains(out, "no run in this selection") {
		t.Errorf("trend of an empty history: exit %d\n%s", code, out)
	}
	w.ghReply = "not json"
	if code, out, errOut := w.run(t, "owner/demo", "coverage"); code != 0 || !strings.Contains(out, "default branch unknown; no-default-branch") ||
		!strings.Contains(errOut, "the reply is not gh's JSON; name it with --default-branch") {
		t.Errorf("gh failing: exit %d\n%s%s", code, out, errOut)
	}
}

// A bad argument is a usage error, as is a cursor the server refuses; an
// unknown repository or an unreachable server is a read error, and neither
// reaches gh. Help names every view.
func TestTimingsCommandLineErrors(t *testing.T) {
	t.Parallel()
	w := newTimingsWorld(t)
	for _, args := range [][]string{nil, {"owner/demo", "fast"}, {"owner/demo", "--limit", "0"}, {"owner/demo", "trend", "lane"}, {"owner/demo", "--all"},
		{"owner/demo", "coverage", "--host", "mac"}, {"--adoption", "owner/demo"}} {
		if code, out, errOut := w.run(t, args...); code != 2 || out != "" || !strings.Contains(errOut, "usage: engine timings <repo>") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if code, _, errOut := w.run(t, "owner/demo", "--cursor", "garbled"); code != 2 || !strings.Contains(errOut, "engine timings: invalid gate-report cursor") {
		t.Errorf("a refused cursor: exit %d, %q", code, errOut)
	}
	for _, repo := range []string{"owner/unknown", "r9"} {
		if code, out, errOut := w.run(t, repo, "coverage"); code != 1 || out != "" || !strings.Contains(errOut, "no repository "+repo+" is registered") {
			t.Errorf("%s: exit %d, %q", repo, code, errOut)
		}
		if code, _, errOut := w.run(t, repo); code != 1 || !strings.Contains(errOut, "no repository "+repo+" is registered") {
			t.Errorf("%s runs: exit %d, %q", repo, code, errOut)
		}
	}
	if n := w.ghCalls.Load(); n != 0 {
		t.Errorf("gh ran %d times", n)
	}
	down := httptest.NewServer(nil)
	down.Close()
	getenv := w.getenv
	w.getenv = func(k string) string {
		if k == "ENGINE_SERVER_URL" {
			return down.URL
		}
		return getenv(k)
	}
	if code, _, errOut := w.run(t, "owner/demo"); code != 1 || !strings.Contains(errOut, "engine timings:") {
		t.Errorf("an unreachable server: exit %d, %q", code, errOut)
	}
	var help, top bytes.Buffer
	if Run([]string{"timings", "--help"}, Env{Out: &help}) != 0 || !strings.Contains(help.String(), "trend <key>  one measurement in each run") ||
		!strings.Contains(help.String(), "engine timings <repo> observations <run-id> --json\n") {
		t.Errorf("help:\n%s", help.String())
	}
	if Run([]string{"help"}, Env{Out: &top}) != 0 || !strings.Contains(top.String(), "timings <repo> [runs|slow|trend <key>|stragglers|coverage|adoption]") ||
		!strings.Contains(top.String(), "timings <repo> observations <run-id> --json\n") {
		t.Errorf("the usage lacks engine timings:\n%s", top.String())
	}
}
