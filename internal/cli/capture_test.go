package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/session"
)

const captureGate = `#!/bin/sh
set -eu
mkdir lock
echo $$ >pid
echo "$*" >args
echo native-diagnostic >&2
echo offline >report
if [ -n "${ENGINE_GATE_CAPTURE:-}" ]; then
    echo "$ENGINE_GATE_CAPTURE" >id
    mkdir -p .test-ai-results
    cat >.test-ai-results/summary.md <<END
Run started: $STARTED
- PASS unit (8s)
- PASS b (5s)
- PASS c (4s)
Run elapsed: 12s
Run result: $RESULT
Capture ID: $ENGINE_GATE_CAPTURE
END
fi
rmdir lock
exit "$STATUS"
`

func captureScript(t *testing.T, path, script string) {
	t.Helper()
	syscall.ForkLock.RLock()
	err := os.WriteFile(path, []byte(script), 0o700)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
}

type captureWorld struct {
	root, bin, helper string
	env               []string
	// held is open in every process the world started, and in what those
	// leave running behind them.
	held *os.File
}

func newCaptureWorld(t *testing.T) captureWorld {
	t.Helper()
	helper, err := filepath.Abs("../../plugins/engine/skills/build/capture.sh")
	if err != nil {
		t.Fatal(err)
	}
	w := captureWorld{root: t.TempDir(), bin: t.TempDir(), helper: helper}
	captureScript(t, filepath.Join(w.root, "dev"), captureGate)
	writeFile(t, filepath.Join(w.root, "AGENTS.md"), "Engine capture: after gate\n")
	w.env = []string{"HOME=" + t.TempDir(), "PATH=" + w.bin + ":/usr/bin:/bin", "STATUS=17", "RESULT=FAIL",
		"STARTED=" + time.Now().UTC().Add(-12*time.Second).Format(time.RFC3339Nano)}
	w.held = ended(t)
	return w
}

// ended is a file for the processes of a test to inherit. The test's cleanup
// waits until the last of them has ended, before its directories go: the
// helper writes its gate's last word after it has returned.
func ended(t *testing.T) *os.File {
	t.Helper()
	all, held, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = held.Close()
		_ = all.SetReadDeadline(time.Now().Add(45 * time.Second))
		if _, err := io.Copy(io.Discard, all); err != nil {
			t.Errorf("a process of the test still runs: %v", err)
		}
		_ = all.Close()
	})
	return held
}

func (w captureWorld) command(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir, cmd.Env, cmd.ExtraFiles = w.root, w.env, []*os.File{w.held}
	// A test that failed may not have waited for it, and the helper's watcher
	// takes a process that no one waited for as alive.
	t.Cleanup(func() { _ = cmd.Wait() })
	return cmd
}

func (w captureWorld) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(w.root, name))
	return strings.TrimSpace(string(data))
}

func TestCaptureStandalone(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"absent", "automation", "ci", "opt-out", "old-cli"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			w := newCaptureWorld(t)
			if mode != "absent" {
				captureScript(t, filepath.Join(w.bin, "engine"), "#!/bin/sh\necho \"$* ${ENGINE_GATE_CAPTURE-unset}\" >>calls\nexit 2\n")
			}
			args := []string{"./dev", "test", "for", "src"}
			switch mode {
			case "ci":
				w.env = append(w.env, "CI=true")
				args = append([]string{w.helper}, args...)
			case "opt-out":
				writeFile(t, filepath.Join(w.root, "AGENTS.md"), "")
				args = append([]string{w.helper}, args...)
			case "old-cli":
				args = append([]string{w.helper}, args...)
			}
			out, err := w.command(t, "sh", args...).CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 17 || !strings.Contains(string(out), "native-diagnostic") ||
				w.read("args") != "test for src" || w.read("report") != "offline" {
				t.Fatalf("native gate changed: %v %s", err, out)
			}
			if mode == "old-cli" {
				if w.read("calls") != "gate record --capture "+w.read("id")+" unset" || !strings.Contains(string(out), "capture unavailable") {
					t.Fatalf("unexpected fallback: %q %s", w.read("calls"), out)
				}
			} else if w.read("calls") != "" || w.read("id") != "" {
				t.Error("standalone gate requested capture")
			}
		})
	}
}

func (w *captureWorld) install(t *testing.T, url string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(w.bin, "engine")); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(w.bin, "token")
	writeFile(t, token, strings.Repeat("x", 32))
	w.env = append(w.env, engineProcessVar+"=1", "ENGINE_SERVER_URL="+url, "ENGINE_SERVER_TOKEN_FILE="+token,
		"XDG_DATA_HOME="+filepath.Join(w.bin, "data"), "GORACE=atexit_sleep_ms=0")
	captureScript(t, filepath.Join(w.bin, "gh"), "#!/bin/sh\nexit 1\n")
	writeFile(t, filepath.Join(w.root, ".gitignore"), "*\n")
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:owner/demo.git"},
		{"add", "-f", "dev"}, {"-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-qm", "fixture"}} {
		if out, err := w.command(t, "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v %s", args, err, out)
		}
	}
}

func TestCaptureAfterGateProcess(t *testing.T) {
	t.Parallel()
	w := newCaptureWorld(t)
	requests := make(chan gate.Record, 8)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		var body control.Request
		_ = json.NewDecoder(req.Body).Decode(&body)
		rec, err := gate.Decode([]byte(body.Body))
		if err != nil || body.Op != "gate-submit" {
			t.Errorf("bad submit: %v", err)
		}
		requests <- rec
		select {
		case <-release:
		case <-req.Context().Done():
		}
		_ = json.NewEncoder(out).Encode(control.Response{Gate: &control.StoredGateRun{Run: rec.Run}})
	}))
	defer server.Close()
	unblock := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	defer unblock()
	w.install(t, server.URL)
	old := timingsRecord("backlog", timingsStart, 1, 70)
	data, err := gate.Encode(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := gatewrite.UnsentIn(filepath.Join(w.bin, "data", "engine")).Keep("backlog", w.root, data); err != nil {
		t.Fatal(err)
	}
	cmd := w.command(t, "sh", w.helper, "./dev", "test", "for", "src")
	done := make(chan string, 1)
	go func() {
		out, _ := cmd.CombinedOutput()
		done <- string(out)
	}()
	select {
	case first := <-requests:
		if first.Run.Run != "backlog" {
			t.Fatalf("first submit was %s", first.Run.Run)
		}
	case out := <-done:
		t.Fatalf("no backlog request: %s", out)
	case <-t.Context().Done():
		t.Fatal("gate stalled")
	}
	pid, err := strconv.Atoi(w.read("pid"))
	if err != nil || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatal("gate still running")
	}
	if err := os.Mkdir(filepath.Join(w.root, "lock"), 0o700); err != nil {
		t.Fatal("gate still holds lock")
	}
	if err := os.Remove(filepath.Join(w.root, "lock")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(w.root, gate.ResultsDir, gate.SummaryFile), "next gate")
	unblock()
	out := <-done
	if cmd.ProcessState.ExitCode() != 17 || !strings.Contains(out, "gate run ") || len(requests) != 1 {
		t.Fatalf("capture exit %v: %s", cmd.ProcessState, out)
	}
	if rec := <-requests; rec.Run.Result != gate.Fail || rec.Run.Seconds != 12 || len(rec.Lanes) != 3 {
		t.Fatalf("wrong frozen record %+v", rec)
	}
	w.checkRefresh(t, requests)
}

func (w captureWorld) checkRefresh(t *testing.T, requests chan gate.Record) {
	t.Helper()
	oldID := w.read("id")
	w.env = append(w.env, "STATUS=0", "RESULT=PASS", "STARTED="+time.Now().UTC().Add(-12*time.Second).Format(time.RFC3339Nano))
	cmd := w.command(t, "sh", w.helper, "engine", "revalidate", strings.Repeat("a", 40), fmt.Sprintf("https://github.com/owner/demo/pull/%d", 1))
	out, err := cmd.CombinedOutput()
	if err != nil || w.read("id") == oldID || len(requests) != 1 || (<-requests).Run.Result != gate.Pass {
		t.Fatalf("revalidation: %v %s", err, out)
	}
}

func (w captureWorld) record(t *testing.T, vars ...string) string {
	t.Helper()
	cmd := w.command(t, filepath.Join(w.bin, "engine"), "gate", "record", "--capture", "local")
	cmd.Env = append(cmd.Env, vars...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("capture: %v %s", err, out)
	}
	return string(out)
}

func (w captureWorld) execution(t *testing.T, url string, start time.Time) {
	t.Helper()
	dir := filepath.Join(w.bin, "run")
	if err := session.WriteRecord(dir, session.Record{Spawned: start.Add(-time.Hour), Worktree: w.root}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "server-token"), strings.Repeat("y", 32))
	writeFile(t, filepath.Join(dir, "server-session.json"), fmt.Sprintf(`{"URL":%q,"Attempt":"a7"}`, url))
}

func TestCaptureSessionProcess(t *testing.T) {
	t.Parallel()
	w := newCaptureWorld(t)
	requests := make(chan gate.Record, 32)
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		var body control.Request
		_ = json.NewDecoder(req.Body).Decode(&body)
		rec, err := gate.Decode([]byte(body.Body))
		if err != nil || req.Header.Get("Authorization") != "Bearer "+strings.Repeat("y", 32) {
			t.Errorf("bad record or wrong credential: %v", err)
		}
		requests <- rec
		_ = json.NewEncoder(out).Encode(control.Response{Gate: &control.StoredGateRun{Run: rec.Run}})
	}))
	defer server.Close()
	w.install(t, server.URL)
	start := time.Now().UTC().Add(-12 * time.Second)
	w.execution(t, server.URL, start)
	w.env = append(w.env, "ENGINE_ATTEMPT_ID=a7", "ENGINE_RUN_DIR="+filepath.Join(w.bin, "run"),
		"ENGINE_SERVER_TOKEN_FILE="+filepath.Join(w.bin, "run", "server-token"))
	u := gatewrite.UnsentIn(filepath.Join(w.bin, "data", "engine"))
	past := start.Add(-time.Minute)
	id := gatewrite.RunID(past, "mac", w.root)
	data, err := gate.Encode(timingsRecord(id, past, 1, 70))
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Keep(id, w.root, data); err != nil {
		t.Fatal(err)
	}
	w.rejectCaptures(t, start)
	if len(requests) != 0 {
		t.Fatalf("rejected captures sent %d requests", len(requests))
	}
	if out := w.record(t); len(requests) != 2 || (<-requests).Run.Run != id {
		t.Fatalf("valid capture did not drain backlog: %s", out)
	}
	first := <-requests
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(w.root, alias); err != nil {
		t.Fatal(err)
	}
	w.root = alias
	if out := w.record(t, "PWD="+alias); len(requests) != 1 || (<-requests).Run.Run != first.Run.Run {
		t.Fatalf("retry through alias changed run identity: %s", out)
	}
}

func (w captureWorld) rejectCaptures(t *testing.T, start time.Time) {
	t.Helper()
	reject := func(vars ...string) {
		t.Helper()
		if out := w.record(t, vars...); !strings.Contains(out, "nothing recorded") {
			t.Fatalf("unexpected capture: %s", out)
		}
	}
	reject() // No summary.
	path := filepath.Join(w.root, gate.ResultsDir, gate.SummaryFile)
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	stamp := start.Format(time.RFC3339Nano)
	full := "Run started: " + stamp + "\n- PASS unit (8s)\nRun elapsed: 12s\nRun result: PASS\nCapture ID: local\n"
	for _, bad := range []string{strings.Replace(full, stamp, start.Add(-time.Hour).Format(time.RFC3339Nano), 1),
		strings.Replace(full, "local", "another", 1), strings.Replace(full, "Run result: PASS\n", "", 1)} {
		writeFile(t, path, bad)
		reject()
	}
	writeFile(t, path, full)
	reject("ENGINE_ATTEMPT_ID=a8")
	reject("ENGINE_SERVER_TOKEN_FILE=" + filepath.Join(w.bin, "token"))
	// Publish a second gate during the first git probe, after OpenCapture.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	captureScript(t, filepath.Join(w.bin, "git"), `#!/bin/sh
if [ -n "$SWAP" ]; then echo replaced >.test-ai-results/summary.md; fi
exec "$REAL_GIT" "$@"
`)
	reject("SWAP=yes", "REAL_GIT="+git)
	if w.read(filepath.Join(gate.ResultsDir, gate.SummaryFile)) != "replaced" {
		t.Fatal("second gate did not publish")
	}
	if err := os.Remove(filepath.Join(w.bin, "git")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, full)
}
