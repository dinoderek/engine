package cli

import (
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/session"
)

// replayGate publishes reports that are already there, as a cooperating
// repository's gate does at its end.
const replayGate = `#!/bin/sh
set -eu
mkdir -p .test-ai-results build/engine-capture
rm -f build/engine-capture/observations.json
if [ -f marker ]; then
    sed "s/@ID@/$ENGINE_GATE_CAPTURE/" marker >build/engine-capture/observations.json
fi
{
    echo "Run started: $STARTED"
    cat lanes
    echo "Run elapsed: 12s"
    echo "Run result: $RESULT"
    echo "Capture ID: $ENGINE_GATE_CAPTURE"
} >.test-ai-results/summary.md
exit "$STATUS"
`

// replayed is a worktree whose gate runs in an execution's session, through
// the real capture helper and engine command, against a control server.
type replayed struct {
	captureWorld
	store         *control.Store
	repo          string
	task, attempt string
	operator      []string // the operator's environment

	mu  sync.Mutex
	ops []string // the operations the server was sent
}

func newReplayed(t *testing.T) *replayed {
	t.Helper()
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	w := &replayed{captureWorld: newCaptureWorld(t), store: store}
	svc := control.Service{Store: store, FreeSpace: func(string) (uint64, error) { return 100 << 30, nil }}
	token := control.Secret()
	handler := control.Handler(svc, token, t.Logf)
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		// The operation opens every request, so its body need not be held.
		head := make([]byte, 64)
		n, _ := io.ReadFull(req.Body, head)
		_, op, _ := strings.Cut(string(head[:n]), `"op":"`)
		op, _, _ = strings.Cut(op, `"`)
		w.mu.Lock()
		w.ops = append(w.ops, op)
		w.mu.Unlock()
		req.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(strings.NewReader(string(head[:n])), req.Body), req.Body}
		handler.ServeHTTP(out, req)
	}))
	t.Cleanup(server.Close)
	do := func(r control.Request) control.Response {
		t.Helper()
		r.Key = control.Secret()
		out, err := svc.Execute(control.Actor{Name: "operator", Role: "operator"}, r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	w.repo = do(control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "git@example.test:owner/demo.git"}}).Item.ID
	plan := do(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: w.repo, Title: "A feature", Body: "Agreed requirements"}}).Item
	w.task = do(control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: w.repo, Plan: plan.ID, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item.ID
	do(control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	claimed := do(control.Request{Op: "claim", ID: w.task, Body: "mac", State: "claude"})
	w.attempt = claimed.Attempt.ID

	captureScript(t, filepath.Join(w.root, "dev"), replayGate)
	w.install(t, server.URL)
	run := filepath.Join(w.bin, "run")
	if err := session.WriteRecord(run, session.Record{Spawned: time.Now().Add(-time.Hour), Worktree: w.root}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(run, "server-token"), claimed.Credential)
	writeFile(t, filepath.Join(run, "server-session.json"), fmt.Sprintf(`{"URL":%q,"Attempt":%q}`, server.URL, w.attempt))
	writeFile(t, filepath.Join(w.bin, "operator"), token)
	w.operator = append(slices.Clone(w.env), "ENGINE_SERVER_TOKEN_FILE="+filepath.Join(w.bin, "operator"))
	w.env = append(w.env, "ENGINE_ATTEMPT_ID="+w.attempt, "ENGINE_RUN_DIR="+run, "ENGINE_SERVER_TOKEN_FILE="+filepath.Join(run, "server-token"))
	return w
}

// replay runs the gate over files, written during its run, with marker
// unless it is empty, and returns the run's ID and what was printed.
func (w *replayed) replay(t *testing.T, files map[string]string, lanes, marker string) (run, printed string) {
	t.Helper()
	started := time.Now().UTC().Add(-12 * time.Second)
	files["lanes"], files["marker"] = lanes, marker
	for name, text := range files {
		path := filepath.Join(w.root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, text)
	}
	if marker == "" {
		if err := os.Remove(filepath.Join(w.root, "marker")); err != nil {
			t.Fatal(err)
		}
	}
	w.mu.Lock()
	w.ops = nil
	w.mu.Unlock()
	cmd := w.command(t, "sh", w.helper, "./dev", "test")
	cmd.Env = append(slices.Clone(w.env), "STARTED="+started.Format(time.RFC3339Nano))
	begun := time.Now()
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 17 {
		t.Fatalf("the gate's exit 17 became %d: %s", code, out)
	}
	_, after, ok := strings.Cut(string(out), "gate run ")
	run, _, named := strings.Cut(after, ": ")
	if !ok || !named {
		t.Fatalf("no run recorded: %s", out)
	}
	t.Logf("gate and capture: %.2fs wall, %.2fs CPU, %d MiB peak", time.Since(begun).Seconds(),
		(cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Seconds(), peakRSS(cmd)>>20)
	return run, string(out)
}

// peakRSS is the largest resident set of cmd and what it waited for, in
// bytes, which Linux counts in KiB.
func peakRSS(cmd *exec.Cmd) int64 {
	use, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "linux" {
		return int64(use.Maxrss) << 10
	}
	return int64(use.Maxrss)
}

func (w *replayed) sent() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.ops, " ")
}

// export runs the operator's export of run as its own process.
func (w *replayed) export(t *testing.T, run string) (code int, out, errOut string) {
	t.Helper()
	cmd := w.command(t, filepath.Join(w.bin, "engine"), "timings", "owner/demo", "observations", run, "--json")
	cmd.Env = w.operator
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), o.String(), e.String()
}

func (w *replayed) record(t *testing.T, run string) (rec gate.Record) {
	t.Helper()
	if err := w.store.Read(t.Context(), func(tx *control.Tx) error {
		rec = tx.GateRecordOf(w.repo, run)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return rec
}

// databaseSize is the size of the server's database, its indexes included
// and its free pages left out.
func (w *replayed) databaseSize(t *testing.T) int64 {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := w.store.Backup(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// replayLane is one JUnit lane: its report files, its share of the cases in
// percent, and whether each file is one class, as Gradle writes them, or
// many suites under one root, as Vitest does.
type replayLane struct {
	name         string
	files, share int
	classes      bool
}

var replayLanes = []replayLane{{"backend-integration", 400, 8, true}, {"backend-slice", 700, 14, true}, {"backend-unit", 2300, 46, true},
	{"e2e", 12, 2, false}, {"tools", 1, 4, false}, {"web-component", 1, 9, false}, {"web-unit", 1, 17, false}}

// replayWriter makes up cases, the same for the same seed. made counts them.
type replayWriter struct {
	*rand.Rand
	made int
}

var replayWords = strings.Fields("accepts account archive attempt batch cancels claim comment deadline device drains export filter group history imports invoice keeps label ledger member merge notifies order owner page payment permission quota rejects reminder reports retries route sample schedule session skips stores summary sync task template thread upload user waits webhook")

func (w *replayWriter) phrase(n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = replayWords[w.IntN(len(replayWords))]
	}
	return strings.Join(out, " ")
}

// replayReports are n cases over lanes as JUnit XML, the same for the same
// n: labels of real length, some of them parameterised or needing escapes,
// about one in fifty repeated, one in fifty each failed, skipped and untimed,
// and most of them too fast to matter.
func replayReports(lanes []replayLane, n int) (files map[string]string, marker string) {
	w := &replayWriter{Rand: rand.New(rand.NewPCG(1, uint64(n)))}
	files = map[string]string{}
	var config, marked strings.Builder
	left := n
	for at, l := range lanes {
		count := n * l.share / 100
		if at == len(lanes)-1 {
			count = left
		}
		left -= count
		reports := min(l.files, max(1, count/3))
		fmt.Fprintf(&config, "[[gate.report]]\nlane = %q\nkind = \"tests\"\nformat = \"junit-xml\"\npath = \"reports/%s/TEST-*.xml\"\n", l.name, l.name)
		fmt.Fprintf(&marked, `,{"name":%q,"reports":%d}`, l.name, reports)
		for f := range reports {
			size := count/reports + min(1, max(0, count%reports-f))
			files[fmt.Sprintf("reports/%s/TEST-%05d.xml", l.name, f)] = w.report(l, f, size)
		}
	}
	files["engine.toml"] = config.String()
	return files, `{"version":1,"capture_id":"@ID@","command":"test-replay","lanes":[` + marked.String()[1:] + "]}"
}

// report is one of l's files, of size cases.
func (w *replayWriter) report(l replayLane, file, size int) string {
	var text strings.Builder
	if !l.classes {
		text.WriteString("<testsuites>")
	}
	name := ""
	for i := range size {
		if i == 0 || !l.classes && i%28 == 0 {
			if i > 0 {
				text.WriteString("</testsuite>\n")
			}
			fmt.Fprintf(&text, "<testsuite name=\"com.example.%s.File%dTest%d\">\n", strings.ReplaceAll(w.phrase(2), " ", "."), file, i)
			name = ""
		}
		switch roll := w.IntN(100); {
		case name != "" && roll < 2: // a repeated label
		case roll < 15:
			name = fmt.Sprintf("%s [%d] &quot;é&lt;%d&gt;&quot; &amp; more", w.phrase(4), i, w.IntN(1000))
		default:
			name = w.phrase(4 + w.IntN(9))
		}
		timing, body := fmt.Sprintf(` time="%.3f"`, w.ExpFloat64()/150), ""
		switch w.made++; w.made % 50 {
		case 10:
			timing = ""
		case 20:
			body = `<failure message="SENTINEL">SENTINEL</failure>`
		case 30:
			body = "<skipped/>"
		}
		fmt.Fprintf(&text, "<testcase classname=\"com.example.Class%d\" name=\"%s\"%s>%s</testcase>\n", file, name, timing, body)
	}
	text.WriteString("</testsuite>\n")
	if !l.classes {
		text.WriteString("</testsuites>\n")
	}
	return text.String()
}
