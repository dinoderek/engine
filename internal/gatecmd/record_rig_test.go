package gatecmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
)

const recordSummary = "# Quality gate results\n\nRun started: 2026-12-19T20:15:00Z\n\n" +
	"- PASS lint (3.1s) — .test-ai-results/lint.txt\n- PASS unit (61.5s) — .test-ai-results/unit.txt\n\nOverall: PASS\n"

const recordConfig = `[[gate.report]]
lane = "unit"
kind = "tests"
format = "go-test-json"
path = ".test-ai-results/go-test.jsonl"
`

// recordRig is a worktree after a gate run, a home with a host file, a
// data directory, and a fake control server whose replies a test sets.
type recordRig struct {
	t                *testing.T
	root, home, data string
	env              Env
	vars             map[string]string

	mu     sync.Mutex
	reply  func(w http.ResponseWriter, r *http.Request)
	bodies []string
	// uploads are the observations sent, answered by attach, or kept when
	// it is nil. Neither shows in bodies or authors.
	uploads []control.ObservationUpload
	attach  func(w http.ResponseWriter, r *http.Request)
	authors []string
}

func newRecordRig(t *testing.T, files map[string]string) *recordRig {
	t.Helper()
	g := &recordRig{t: t, root: t.TempDir(), home: t.TempDir(), data: t.TempDir()}
	files[".git/HEAD"] = "ref: refs/heads/main\n"
	for name, text := range files {
		writeFile(t, filepath.Join(g.root, name), text)
	}
	writeFile(t, filepath.Join(g.home, ".config", "engine", "host"), "mac\n")
	server := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeFile(t, tokenFile, "operator-token")
	g.vars = map[string]string{"XDG_DATA_HOME": g.data, "ENGINE_SERVER_URL": server.URL}
	g.env = Env{Dir: g.root, Home: g.home, Getenv: func(k string) string { return g.vars[k] }, Run: fakeRun,
		Hostname: func() (string, error) { return "machine.local", nil }, Writer: "test",
		Now: func() time.Time { return time.Date(2026, 12, 19, 20, 17, 0, 0, time.UTC) },
		Connect: func() (control.Client, error) {
			return control.Client{URL: g.vars["ENGINE_SERVER_URL"], Token: "operator-token"}, nil
		}}
	g.reply = replyWith(control.StoredGateRun{Judgement: &gate.Judgement{Baseline: 5}})
	return g
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeRun answers git and the load probe as a worktree of owner/demo on a
// loaded host would.
func fakeRun(name string, args ...string) (string, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	for suffix, out := range map[string]string{
		"remote get-url origin":       "git@github.com:owner/demo.git\n",
		"rev-parse HEAD":              "c27abec\n",
		"rev-parse --abbrev-ref HEAD": "feat/x\n",
		"status --porcelain":          " M a.go\n",
		"vm.loadavg":                  "{ 64.00 2.00 1.00 }\n",
		"/proc/loadavg":               "64.00 2.00 1.00 1/2 3\n",
		"comm=":                       " 99.0 42 go test\n 1.0 7 tmux\n",
	} {
		if strings.HasSuffix(cmd, suffix) {
			return out, nil
		}
	}
	return "", os.ErrNotExist
}

// replyWith answers each submit with stored, its run that of the record.
func replyWith(stored control.StoredGateRun) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var req control.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		rec, _ := gate.Decode([]byte(req.Body))
		stored.Run = rec.Run
		_ = json.NewEncoder(w).Encode(control.Response{Gate: &stored})
	}
}

// replyStatus answers each submit with status.
func replyStatus(status int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
	}
}

func (g *recordRig) serve(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	var req control.Request
	_ = json.Unmarshal(data, &req)
	g.mu.Lock()
	if up := req.Observations; up != nil {
		g.uploads = append(g.uploads, *up)
		attach := g.attach
		g.mu.Unlock()
		if attach == nil {
			attach = func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(control.Response{Observations: &control.ObservationsKept{Run: up.Run}})
			}
		}
		attach(w, r)
		return
	}
	g.bodies = append(g.bodies, req.Body)
	g.authors = append(g.authors, r.Header.Get("Authorization"))
	reply := g.reply
	g.mu.Unlock()
	r.Body = io.NopCloser(bytes.NewReader(data))
	reply(w, r)
}

// set makes the server answer with reply from now on.
func (g *recordRig) set(reply func(http.ResponseWriter, *http.Request)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reply = reply
}

// submitted are the records the server was sent, in order.
func (g *recordRig) submitted() []gate.Record {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []gate.Record
	for _, b := range g.bodies {
		rec, err := gate.Decode([]byte(b))
		if err != nil {
			g.t.Fatalf("an invalid record was sent: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

// RoundTrip runs the rig's handler inside the caller's synctest bubble.
// A handler waiting for cancellation advances fake time to the submit
// deadline, while a healthy request never races a wall-clock timer.
func (g *recordRig) RoundTrip(r *http.Request) (*http.Response, error) {
	defer func() { _ = r.Body.Close() }()
	w := httptest.NewRecorder()
	g.serve(w, r.Clone(r.Context()))
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return w.Result(), nil
}

// recordWithTimeouts exercises the real submit deadline without socket I/O.
func (g *recordRig) recordWithTimeouts() (code int, out, errOut string) {
	g.t.Helper()
	connect := g.env.Connect
	defer func() { g.env.Connect = connect }()
	g.env.Connect = func() (control.Client, error) {
		client, err := connect()
		client.HTTP = &http.Client{Transport: g}
		return client, err
	}
	synctest.Test(g.t, func(t *testing.T) {
		code, out, errOut = g.record()
	})
	return
}

// record runs engine gate record and returns its exit code and output. It
// fails the test when the worktree changed or stderr holds more than one
// line.
func (g *recordRig) record() (int, string, string) {
	g.t.Helper()
	before := tree(g.t, g.root)
	var out, errOut bytes.Buffer
	env := g.env
	env.Out, env.Err = &out, &errOut
	code := Main([]string{"record"}, env)
	if after := tree(g.t, g.root); !slices.Equal(before, after) {
		g.t.Errorf("the worktree changed: %v, then %v", before, after)
	}
	if n := strings.Count(errOut.String(), "\n"); n > 1 {
		g.t.Errorf("%d warning lines, want at most one:\n%s", n, errOut.String())
	}
	return code, out.String(), errOut.String()
}

// unsent are the run IDs kept unsent.
func (g *recordRig) unsent() []string {
	g.t.Helper()
	runs, err := gatewrite.UnsentIn(filepath.Join(g.data, "engine")).Runs()
	if err != nil {
		g.t.Fatal(err)
	}
	return runs
}

// tree is every path under root, with its size and time.
func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %s %d", p, info.ModTime(), info.Size()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readRequest is the record a request submits, its body left to read
// again.
func readRequest(r *http.Request) string {
	data, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(data))
	var req control.Request
	_ = json.Unmarshal(data, &req)
	return req.Body
}
