package gatecmd

import (
	"bytes"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// captured captures as g.capture does, and returns the printed line too.
func (g *recordRig) captured() (out, warnings string) {
	g.t.Helper()
	var o, e bytes.Buffer
	env := g.env
	env.Out, env.Err = &o, &e
	if code := Main([]string{"record", "--capture", "local_1-A"}, env); code != 0 {
		g.t.Fatalf("record exit %d", code)
	}
	return o.String(), e.String()
}

// inProcess answers the rig's client without a socket, for a synctest bubble.
func (g *recordRig) inProcess() {
	connect := g.env.Connect
	g.env.Connect = func() (control.Client, error) {
		c, err := connect()
		c.HTTP = &http.Client{Transport: g}
		return c, err
	}
}

// An acknowledged run's observations are sent once, naming the run as the
// server has it, and the record and printed line are those of an unmarked
// capture.
func TestCaptureAttachesObservationsOnce(t *testing.T) {
	t.Parallel()
	g := markedRig(t, unitMarker)
	out, warnings := g.captured()
	if warnings != "" || len(g.uploads) != 1 || len(g.bodies) != 1 {
		t.Fatalf("%d uploads, %d records, %q", len(g.uploads), len(g.bodies), warnings)
	}
	up, run := g.uploads[0], g.submitted()[0].Run
	if up.Repo != run.Repo || up.Run != run.Run || up.Host != run.Host || !up.Started.Equal(run.Started) || up.Attempt != "a7" {
		t.Errorf("sent %+v for %+v", up, run)
	}
	if set, err := gate.DecodeObservations(up.Payload, nil); err != nil || set.Run != run.Run || set.Cases != 2 {
		t.Errorf("payload %+v, %v", set, err)
	}
	plain := markedRig(t, "")
	want, _ := plain.captured()
	if got := strings.Replace(out, run.Run, "RUN", 1); len(plain.uploads) != 0 || got != strings.Replace(want, plain.submitted()[0].Run.Run, "RUN", 1) {
		t.Errorf("printed %q, unmarked %q", out, want)
	}
	// A session found by its worktree reads its attempt from the run.
	bare := markedRig(t, unitMarker)
	clear(bare.vars)
	bare.vars["XDG_DATA_HOME"] = bare.data
	if _, warnings := bare.captured(); warnings != "" || len(bare.uploads) != 1 || bare.uploads[0].Attempt != "a7" {
		t.Errorf("without its environment: %+v, %q", bare.uploads, warnings)
	}
}

// Whatever becomes of the observations, the run stays acknowledged, its
// line and exit code are the same, nothing is kept to send again, and one
// short reason is given.
func TestCaptureOutlivesARefusedAttachment(t *testing.T) {
	t.Parallel()
	refuse := func(status int, message string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"` + message + `"}`))
		}
	}
	for name, c := range map[string]struct {
		attach func(http.ResponseWriter, *http.Request)
		reason string
	}{
		"old field":     {refuse(400, `invalid request JSON: this server does not know the field \"observations\", which a newer client sends`), "the server is too old to keep them"},
		"old operation": {refuse(400, `unknown operation \"gate-observations-submit\"`), "the server is too old to keep them"},
		"low disk":      {refuse(507, "the server's disk is low on space"), "the server's disk is low on space"},
		"server error":  {refuse(500, "control storage operation failed"), "control storage operation failed"},
		"long":          {refuse(400, strings.Repeat("x", 500)), strings.Repeat("x", maxDropped) + "…"},
		"odd answer":    {refuse(200, ""), "the server did not confirm them"},
		"disconnected":  {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "the server did not confirm them"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := markedRig(t, unitMarker)
			g.attach = c.attach
			before := tree(t, g.root)
			out, warnings := g.captured()
			if want := "engine gate record: test observations dropped: " + c.reason + "\n"; warnings != want {
				t.Errorf("warned %q, want %q", warnings, want)
			}
			if !strings.HasPrefix(out, "gate run "+g.sentRuns()[0]+": ") || len(g.uploads) != 1 || len(g.sentRuns()) != 1 {
				t.Errorf("printed %q after %d uploads and %d records", out, len(g.uploads), len(g.sentRuns()))
			}
			if left := tree(t, g.data); len(g.unsent()) != 0 || !slices.Equal(tree(t, g.root), before) || strings.Contains(strings.Join(left, " "), ".gz") {
				t.Errorf("left %v", left)
			}
		})
	}
}

// The one try ends after two seconds, whatever the server is doing.
func TestCaptureBoundsTheAttachment(t *testing.T) {
	t.Parallel()
	g := markedRig(t, unitMarker)
	g.inProcess()
	g.attach = func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		out, warnings := g.captured()
		if took := time.Since(start); took != ObservationLimit || len(g.uploads) != 1 {
			t.Errorf("%d tries took %s", len(g.uploads), took)
		}
		if warnings != "engine gate record: test observations dropped: the server took too long\n" || !strings.HasPrefix(out, "gate run ") {
			t.Errorf("printed %q, warned %q", out, warnings)
		}
	})
}

// A run the server did not take has nothing to attach to: the record is
// kept to send again, as ever, and the retry sends the record alone.
func TestCaptureAttachesNothingToAnUnacknowledgedRun(t *testing.T) {
	t.Parallel()
	for _, status := range []int{503, 400} {
		g := markedRig(t, unitMarker)
		g.set(replyStatus(status))
		_, warnings := g.captured()
		if len(g.uploads) != 0 || !strings.Contains(warnings, "test observations dropped: the server has not taken the run") || strings.Count(warnings, "\n") != 1 {
			t.Errorf("%d: %d uploads, %q", status, len(g.uploads), warnings)
		}
		if want := map[int]int{503: 1, 400: 0}[status]; len(g.unsent()) != want {
			t.Errorf("%d: kept %v", status, g.unsent())
		}
		g.set(replyWith(control.StoredGateRun{}))
		if code, _, _ := g.record(); code != 0 || len(g.uploads) != 0 || len(g.unsent()) != 0 {
			t.Errorf("%d: the ordinary retry sent %d uploads, left %v", status, len(g.uploads), g.unsent())
		}
	}
}

// A capture repeated after an outage sends its frozen record and then its
// observations.
func TestARepeatedCaptureAttachesItsObservations(t *testing.T) {
	t.Parallel()
	g := markedRig(t, unitMarker)
	g.set(replyStatus(503))
	g.captured()
	g.set(replyWith(control.StoredGateRun{}))
	if _, warnings := g.captured(); warnings != "" || len(g.uploads) != 1 || g.uploads[0].Run != g.sentRuns()[0] || len(g.unsent()) != 0 {
		t.Errorf("%d uploads, %q, left %v", len(g.uploads), warnings, g.unsent())
	}
}
