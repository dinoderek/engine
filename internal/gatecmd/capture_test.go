package gatecmd

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/session"
)

const captureText = "Run started: 2026-12-19T20:16:48Z\n- PASS unit (8s)\n- PASS b (5s)\n- PASS c (4s)\nRun elapsed: 12s\nRun result: FAIL\nCapture ID: local_1-A\n"

func captureRig(t *testing.T) *recordRig {
	t.Helper()
	g := sessionRig(t)
	dir := g.vars[session.RunDirVar]
	writeFile(t, filepath.Join(dir, "server-session.json"), `{"Attempt":"a7","URL":"`+g.vars["ENGINE_SERVER_URL"]+`"}`)
	writeFile(t, g.vars["ENGINE_SERVER_TOKEN_FILE"], strings.Repeat("x", 32))
	g.env.Run = func(name string, args ...string) (string, error) {
		if args[len(args)-1] == "--show-toplevel" {
			return g.root, nil
		}
		return fakeRun(name, args...)
	}
	g.publish(captureText)
	return g
}

func (g *recordRig) publish(text string) {
	g.t.Helper()
	dir := filepath.Join(g.root, gate.ResultsDir)
	writeFile(g.t, filepath.Join(dir, gate.SummaryFile), text)
	for _, name := range []string{"go-test.jsonl", gate.SummaryFile} {
		if err := os.Chtimes(filepath.Join(dir, name), g.env.Now(), g.env.Now()); err != nil {
			g.t.Fatal(err)
		}
	}
}

func (g *recordRig) capture(id string) string {
	g.t.Helper()
	var out, warnings bytes.Buffer
	env := g.env
	env.Out, env.Err = &out, &warnings
	if code := Main([]string{"record", "--capture", id}, env); code != 0 {
		g.t.Fatalf("record exit %d", code)
	}
	return warnings.String()
}

func TestCaptureRefusesBeforeBacklog(t *testing.T) {
	t.Parallel()
	g := captureRig(t)
	g.keepRecord(g.env.Now().Add(-time.Minute), "owner/demo", g.root)
	for _, id := range []string{"", "../bad", "local_1-A\n", "other", strings.Repeat("x", 65)} {
		if warning := g.capture(id); warning == "" {
			t.Errorf("accepted %q", id)
		}
	}
	for _, summary := range []string{"", recordSummary, captureText + "Capture ID: local_1-A\n",
		strings.Replace(captureText, "12s", "7s", 1), strings.Replace(captureText, "20:16", "20:10", 1),
		strings.Replace(captureText, "Run result: FAIL", "", 1), captureText + "- PASS truncated"} {
		g.publish(summary)
		if g.capture("local_1-A") == "" {
			t.Errorf("accepted %q", summary)
		}
	}
	g.publish(captureText)
	g.vars["ENGINE_ATTEMPT_ID"] = "a8"
	if g.capture("local_1-A") == "" {
		t.Error("accepted mismatched attempt")
	}
	g.vars["ENGINE_ATTEMPT_ID"] = "a7"
	if err := session.WriteRecord(filepath.Join(g.home, session.RunsDir, "next"), session.Record{
		Worktree: g.root, Spawned: g.env.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if g.capture("local_1-A") == "" || len(g.submitted()) != 0 || len(g.unsent()) != 1 {
		t.Error("accepted superseded session or touched backlog")
	}
}

func TestCaptureFreezesReportSetAndSummary(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"summary", "report", "wildcard", "config", "missing", "stale"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			g := captureRig(t)
			dir := filepath.Join(g.root, gate.ResultsDir)
			report := filepath.Join(dir, "go-test.jsonl")
			switch change {
			case "wildcard":
				writeFile(t, filepath.Join(g.root, "engine.toml"), strings.Replace(recordConfig, "go-test.jsonl", "*.jsonl", 1))
			case "missing":
				if err := os.Remove(report); err != nil {
					t.Fatal(err)
				}
			case "stale":
				old := g.env.Now().Add(-time.Hour)
				if err := os.Chtimes(report, old, old); err != nil {
					t.Fatal(err)
				}
			}
			connect := g.env.Connect
			g.env.Connect = func() (control.Client, error) {
				switch change {
				case "summary":
					g.publish(strings.Replace(captureText, "FAIL", "PASS", 1))
				case "report":
					writeFile(t, report, "replaced")
				case "wildcard":
					writeFile(t, filepath.Join(dir, "extra.jsonl"), "{}")
				case "config":
					writeFile(t, filepath.Join(g.root, "engine.toml"), "")
				}
				return connect()
			}
			if g.capture("local_1-A") == "" || len(g.submitted()) != 0 {
				t.Error("accepted changed inputs")
			}
		})
	}
}

func TestCaptureRetryAndLateSample(t *testing.T) {
	t.Parallel()
	g := captureRig(t)
	now := g.env.Now()
	g.env.Now = func() time.Time { return now.Add(10 * time.Second) }
	g.set(replyStatus(503))
	if g.capture("local_1-A") == "" || len(g.unsent()) != 1 {
		t.Fatal("missing offline record")
	}
	rec := g.submitted()[0]
	if rec.Run.CPUs != 0 || rec.Run.Seconds != 12 || rec.Run.Result != gate.Fail || len(rec.Tests) != 1 {
		t.Fatalf("late sample or incorrect record %+v", rec)
	}
	before := len(g.sentRuns())
	g.set(replyWith(control.StoredGateRun{}))
	if warning := g.capture("local_1-A"); warning != "" || len(g.unsent()) != 0 {
		t.Fatalf("retry: %s", warning)
	}
	if len(g.sentRuns()) != before+1 {
		t.Fatal("repeat sent more than one copy")
	}
	for _, run := range g.sentRuns() {
		if run != rec.Run.Run {
			t.Fatal("repeat generated another identity")
		}
	}
}

func TestCaptureBacklogDeadline(t *testing.T) {
	t.Parallel()
	g := captureRig(t)
	for i := 1; i <= 4; i++ {
		g.keepRecord(g.env.Now().Add(-time.Duration(i)*time.Minute), "owner/demo", g.root)
	}
	connect := g.env.Connect
	g.env.Connect = func() (control.Client, error) {
		c, err := connect()
		c.HTTP = &http.Client{Transport: g}
		return c, err
	}
	g.set(func(_ http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if warnings := g.capture("local_1-A"); !strings.Contains(warnings, context.DeadlineExceeded.Error()) {
			t.Errorf("warnings %s", warnings)
		}
		if elapsed := time.Since(start); elapsed != 3*SubmitLimit {
			t.Errorf("two backlog timeouts plus current submit took %s", elapsed)
		}
	})
	if len(g.unsent()) != 5 || len(g.submitted()) != 3 || g.submitted()[2].Run.Load1 != 64 {
		t.Error("missing frozen sample or wrong retry count")
	}
}

func TestCaptureRetryHonoursFractionalSpawn(t *testing.T) {
	t.Parallel()
	g := captureRig(t)
	spawn := g.env.Now().Add(-time.Minute + 500*time.Millisecond)
	if err := session.WriteRecord(g.vars[session.RunDirVar], session.Record{Worktree: g.root, Spawned: spawn}); err != nil {
		t.Fatal(err)
	}
	before := g.keepRecord(spawn.Add(-time.Nanosecond), "owner/demo", g.root)
	own := g.keepRecord(spawn, "owner/demo", g.root)
	if warning := g.capture("local_1-A"); warning != "" {
		t.Fatal(warning)
	}
	if sent, left := g.sentRuns(), g.unsent(); len(sent) != 2 || sent[0] != own || len(left) != 1 || left[0] != before {
		t.Fatalf("sent %v, left %v", sent, left)
	}
}
