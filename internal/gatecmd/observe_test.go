package gatecmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/session"
)

const (
	junitConfig = "[[gate.report]]\nlane = \"unit\"\nkind = \"tests\"\nformat = \"junit-xml\"\npath = \"junit.xml\"\n"
	junitReport = `<testsuite name="s"><testcase name="c" time="1"/><testcase name="c" time="2"/></testsuite>`
	unitMarker  = `{"version":1,"capture_id":"local_1-A","command":"test","lanes":[{"name":"unit","reports":1}]}`
)

// markedRig is a session's capture of a JUnit lane, with marker unless it
// is empty.
func markedRig(t *testing.T, marker string) *recordRig {
	t.Helper()
	g := captureRig(t)
	files := map[string]string{"engine.toml": junitConfig, "junit.xml": junitReport, gatewrite.MarkerPath: marker}
	for name, text := range files {
		if text == "" {
			continue
		}
		path := filepath.Join(g.root, name)
		writeFile(t, path, text)
		if err := os.Chtimes(path, g.env.Now(), g.env.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// observe captures as g.capture does, and returns what was observed.
func (g *recordRig) observe() (*gatewrite.Observations, string) {
	g.t.Helper()
	var warnings bytes.Buffer
	env := g.env
	env.Out, env.Err = &bytes.Buffer{}, &warnings
	r := &recorder{env: env, root: g.root}
	if err := r.capture("local_1-A"); err != nil {
		g.t.Fatal(err)
	}
	r.flush()
	// The capture decides before it may connect; serverOf decides after.
	if early := r.attemptBound(); early != r.server.session {
		g.t.Errorf("attempt bound %v before the build, session %v after", early, r.server.session)
	}
	return r.observed, warnings.String()
}

// A session's capture is observed only when marked, and the record sent is
// the same whatever the marker holds.
func TestCaptureObservesAMarkedSession(t *testing.T) {
	t.Parallel()
	plain := markedRig(t, "")
	if got, warnings := plain.observe(); got != nil || warnings != "" {
		t.Fatalf("no marker: %+v, %q", got, warnings)
	}
	// Each rig has its own worktree, which its run ID hashes.
	sent := func(g *recordRig) string {
		if len(g.bodies) != 1 {
			t.Fatalf("%d submits", len(g.bodies))
		}
		return strings.Replace(g.bodies[0], g.sentRuns()[0], "RUN", 1)
	}
	g := markedRig(t, unitMarker)
	got, warnings := g.observe()
	if got == nil || warnings != "" {
		t.Fatalf("a marker: %+v, %q", got, warnings)
	}
	set, err := gate.DecodeObservations(got.Payload, nil)
	if err != nil || set.Run != g.sentRuns()[0] || set.Cases != 2 || len(set.Limits) != 2 {
		t.Errorf("observed %+v, %v", set, err)
	}
	if sent(g) != sent(plain) {
		t.Error("a marker changed the record")
	}
	bad := markedRig(t, `{"SENTINEL":1}`)
	if warnings := bad.capture("local_1-A"); warnings != "engine gate record: no test observations: the marker is not valid\n" {
		t.Errorf("a bad marker: %q", warnings)
	}
	if sent(bad) != sent(plain) || len(bad.unsent()) != 0 {
		t.Error("a bad marker changed the record")
	}
}

// A marked gate that was interrupted leaves no complete summary, so there
// is nothing to record or observe.
func TestCaptureObservesNoInterruptedRun(t *testing.T) {
	t.Parallel()
	g := markedRig(t, unitMarker)
	g.publish(strings.Replace(captureText, "Run result: FAIL\n", "", 1))
	r := &recorder{env: g.env, root: g.root}
	if err := r.capture("local_1-A"); err == nil || r.observed != nil || len(g.sentRuns()) != 0 {
		t.Errorf("observed %+v, %v", r.observed, err)
	}
}

// Only an attempt's capture is observed: the operator's never is, and a
// session whose environment is gone is still found by its worktree.
func TestCaptureObservesOnlyAnAttempt(t *testing.T) {
	t.Parallel()
	for _, marker := range []string{unitMarker, "{"} {
		g := markedRig(t, marker)
		for _, name := range []string{"ENGINE_ATTEMPT_ID", "ENGINE_SERVER_TOKEN_FILE", session.RunDirVar} {
			delete(g.vars, name)
		}
		if got, warnings := g.observe(); got != nil || warnings != "" || len(g.sentRuns()) != 1 {
			t.Errorf("the operator's capture: %+v, %q", got, warnings)
		}
	}
	g := markedRig(t, unitMarker)
	clear(g.vars)
	g.vars["XDG_DATA_HOME"] = g.data
	if got, warnings := g.observe(); got == nil || warnings != "" || len(g.sentRuns()) != 1 {
		t.Errorf("a session found by its worktree: %+v, %q", got, warnings)
	}
}
