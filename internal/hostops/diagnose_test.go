package hostops

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
)

// secrets are credentials and window variables in the caller's environment
// that must not reach a diagnosis.
var secrets = map[string]string{
	"ENGINE_SERVER_TOKEN_FILE": "/run/token", "ENGINE_SERVER_URL": "http://s", "ENGINE_ATTEMPT_ID": "a1",
	"ANTHROPIC_API_KEY": "sk-ant", "OPENAI_API_KEY": "sk-oa", "GH_TOKEN": "ghp", "TMUX": "/tmp/tmux,1,0", "TMUX_PANE": "%1",
}

// diagnoseRig is a host, mac, whose claude binary is a script, run through
// a fake adapter; the scratch directories go under tmp.
type diagnoseRig struct {
	h    home
	tmp  string
	fake *harnesstest.Fake
	d    Deps
}

func newDiagnoseRig(t *testing.T) *diagnoseRig {
	t.Helper()
	// The scratch directory's own path, as the child's pwd prints it: on
	// macOS the temporary directory is reached through a symlink.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &diagnoseRig{h: newHome(t, "mac"), tmp: tmp, fake: &harnesstest.Fake{Called: Claude}}
	r.fake.Diagnosis.Vars = map[string]string{"FAKE_HOME": "/fake"}
	vars := map[string]string{"PATH": os.Getenv("PATH"), "TMPDIR": r.tmp, "USER": "u", "LANG": "C.UTF-8"}
	for k, v := range secrets {
		vars[k] = v
	}
	at := fixedNow()
	r.d = Deps{Home: r.h.dir, Getenv: func(k string) string { return vars[k] }, Harnesses: harness.NewAdapters(r.fake),
		Now: func() time.Time { at = at.Add(1500 * time.Millisecond); return at }}
	return r
}

// script makes the harness binary the shell script body.
func (r *diagnoseRig) script(t *testing.T, body string) {
	t.Helper()
	write(t, r.h.bin, "#!/bin/sh\n"+body+"\n", 0o755)
}

func diagnoseRequest() DiagnoseRequest {
	return DiagnoseRequest{Harness: Claude, Prompt: "choose an action", Schema: json.RawMessage(`{"type":"object"}`),
		Evidence: json.RawMessage(`{"window":"gone"}`), TimeoutSeconds: 30}
}

// A diagnosis runs the binary with the adapter's command, in an empty
// scratch directory it removes, on an environment with no credential, the
// evidence on its standard input, at the diagnostician role's model (light,
// here) unless the request names one; the answer is the adapter's reading.
func TestDiagnoseRunsTheHarnessInAnEmptyScratchDirectory(t *testing.T) {
	t.Parallel()
	r := newDiagnoseRig(t)
	record := filepath.Join(t.TempDir(), "record")
	r.script(t, `{ echo "cwd=$(pwd)"; echo "files=$(ls -A | tr '\n' ' ')"; echo "args=$*"; env; echo "stdin=$(cat)"; } > `+record+`
echo '{"action":"wait"}'`)
	got, err := Diagnose(r.d, diagnoseRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := Diagnosis{Harness: Claude, Model: "haiku-x", Effort: "medium", Answer: `{"action":"wait"}`, DurationMS: 1500}
	if got != want {
		t.Errorf("diagnosis %+v, want %+v", got, want)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	seen := string(data)
	// The child's working directory has its symlinks resolved, as macOS's
	// /var, a link to /private/var, is in the temporary directory.
	cwd := strings.TrimPrefix(strings.SplitN(seen, "\n", 2)[0], "cwd=")
	tmp, err := filepath.EvalSymlinks(r.tmp)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(filepath.Dir(cwd)) != tmp || filepath.Base(cwd) != "work" || !strings.Contains(seen, "\nfiles=\n") {
		t.Errorf("ran in %s, want an empty work directory under a scratch directory in %s:\n%s", cwd, tmp, seen)
	}
	schema := filepath.Join(r.tmp, filepath.Base(filepath.Dir(cwd)), "schema.json")
	if !strings.Contains(seen, "args=--model haiku-x --effort medium --schema-file "+schema+" -- choose an action\n") {
		t.Errorf("arguments:\n%s", seen)
	}
	for _, line := range []string{"HOME=" + r.h.dir, "FAKE_HOME=/fake", "USER=u", "TMPDIR=" + r.tmp, `stdin={"window":"gone"}`} {
		if !strings.Contains(seen, "\n"+line+"\n") {
			t.Errorf("no %q in:\n%s", line, seen)
		}
	}
	for name := range secrets {
		if strings.Contains(seen, name+"=") {
			t.Errorf("%s reached the diagnosis", name)
		}
	}
	if left, _ := os.ReadDir(r.tmp); len(left) != 0 {
		t.Errorf("scratch left behind: %v", left)
	}
	if calls := r.fake.Calls(); len(calls) != 2 || calls[0] != "diagnosis-signed-out "+r.h.bin || !strings.HasPrefix(calls[1], "diagnose haiku-x medium ") {
		t.Errorf("calls %v", calls)
	}
	req := diagnoseRequest()
	req.Model, req.Effort = "opus-y", "high"
	if got, err := Diagnose(r.d, req); err != nil || got.Model != "opus-y" || got.Effort != "high" {
		t.Errorf("the request's model: %+v, %v", got, err)
	}
}

// A run that gives no answer is a reply that says why, never a crash: a
// non-zero exit, no output, too much output, a binary that cannot start, or
// output the adapter cannot read. The adapter's usage comes back with an
// answer.
func TestDiagnoseReportsAFailedRun(t *testing.T) {
	t.Parallel()
	r := newDiagnoseRig(t)
	for _, c := range []struct {
		name, body string
		canned     error
		exit       int
		failed     string
	}{
		{"exit", "echo partial; exit 3", nil, 3, "the harness exited 3"},
		{"empty", "exit 0", nil, 0, "the harness printed nothing"},
		{"oversized", "head -c " + strconv.Itoa(MaxDiagnosisOutput+10) + " /dev/zero | tr '\\0' a", nil, 0, "printed more than"},
		{"unreadable", "echo garbage", errors.New("fake: unreadable"), 0, "fake: unreadable"},
	} {
		r.script(t, c.body)
		r.fake.Diagnosis.CannedErr = c.canned
		got, err := Diagnose(r.d, diagnoseRequest())
		if err != nil || got.Answer != "" || got.Exit != c.exit || !strings.Contains(got.Failed, c.failed) || got.TimedOut {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
	r.fake.Diagnosis.CannedErr = nil
	write(t, r.h.bin, "\x7fELF not really", 0o755)
	if got, err := Diagnose(r.d, diagnoseRequest()); err != nil || got.Exit != -1 || !strings.HasPrefix(got.Failed, "the harness did not run: ") {
		t.Errorf("unstartable: %+v, %v", got, err)
	}
	r.script(t, "echo ignored")
	cost := 0.5
	r.fake.Diagnosis.Canned = &harness.Answer{Text: "{}", Usage: &harness.Usage{InputTokens: 10, OutputTokens: 2, CostUSD: &cost}}
	if got, err := Diagnose(r.d, diagnoseRequest()); err != nil || got.Answer != "{}" || got.Usage == nil || *got.Usage.CostUSD != 0.5 {
		t.Errorf("usage: %+v, %v", got, err)
	}
	if left, _ := os.ReadDir(r.tmp); len(left) != 0 {
		t.Errorf("scratch left behind: %v", left)
	}
}

// The timeout kills the process and the children it started.
func TestDiagnosisTimeoutKillsTheProcessTree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child")
	bin := filepath.Join(dir, "harness")
	write(t, bin, "#!/bin/sh\nsleep 120 &\necho $! > "+pidFile+"\necho started\nwait\n", 0o755)
	got := runDiagnosis(process{bin: bin, dir: dir, env: []string{"PATH=" + os.Getenv("PATH")}, timeout: 300 * time.Millisecond})
	if !got.timedOut || got.exit != -1 || !strings.Contains(got.failed(1), "timed out after 1 seconds") {
		t.Errorf("run %+v", got)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("child %d outlived the timeout", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A request the op cannot run as given is refused before anything runs.
func TestDiagnoseRefusesABadRequest(t *testing.T) {
	t.Parallel()
	r := newDiagnoseRig(t)
	for name, edit := range map[string]func(*DiagnoseRequest){
		"no harness":        func(q *DiagnoseRequest) { q.Harness = "" },
		"no prompt":         func(q *DiagnoseRequest) { q.Prompt = "" },
		"long prompt":       func(q *DiagnoseRequest) { q.Prompt = strings.Repeat("p", MaxDiagnosisPrompt+1) },
		"schema not object": func(q *DiagnoseRequest) { q.Schema = json.RawMessage(`[1]`) },
		"null schema":       func(q *DiagnoseRequest) { q.Schema = json.RawMessage(`null`) },
		"no evidence":       func(q *DiagnoseRequest) { q.Evidence = nil },
		"bad evidence":      func(q *DiagnoseRequest) { q.Evidence = json.RawMessage(`{`) },
		"no timeout":        func(q *DiagnoseRequest) { q.TimeoutSeconds = 0 },
		"long timeout":      func(q *DiagnoseRequest) { q.TimeoutSeconds = MaxDiagnosisSeconds + 1 },
		"model alone":       func(q *DiagnoseRequest) { q.Model = "opus" },
		"model option":      func(q *DiagnoseRequest) { q.Model, q.Effort = "--bare", "low" },
		"effort spaces":     func(q *DiagnoseRequest) { q.Model, q.Effort = "opus", "low high" },
	} {
		q := diagnoseRequest()
		edit(&q)
		var refused *RefusedError
		if _, err := Diagnose(r.d, q); !errors.As(err, &refused) || refused.Config() {
			t.Errorf("%s: %v, want a transient refusal", name, err)
		}
	}
	if calls := r.fake.Calls(); len(calls) != 0 {
		t.Errorf("a refused request ran %v", calls)
	}
}

// The host's own setup refuses with cause config, saying why: a harness
// engine does not know or the host does not run, an adapter that runs no
// diagnosis, a binary that cannot launch, or a harness that says it is
// signed out. Each case has a host of its own.
func TestDiagnoseRefusesWhatTheHostCannotRun(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*diagnoseRig) (Deps, DiagnoseRequest){
		"unknown harness": func(r *diagnoseRig) (Deps, DiagnoseRequest) {
			q := diagnoseRequest()
			q.Harness = "nope"
			return r.d, q
		},
		"runs no diagnosis": func(r *diagnoseRig) (Deps, DiagnoseRequest) {
			d := r.d
			d.Harnesses = harness.NewAdapters(plainAdapter{r.fake})
			return d, diagnoseRequest()
		},
		"does not run codex": func(r *diagnoseRig) (Deps, DiagnoseRequest) {
			write(t, filepath.Join(r.h.dir, ".config", "engine", "host"), "cl\n", 0o600)
			d := r.d
			d.Harnesses = harness.NewAdapters(&harnesstest.Fake{Called: Codex})
			q := diagnoseRequest()
			q.Harness = Codex
			return d, q
		},
		"is not executable": func(r *diagnoseRig) (Deps, DiagnoseRequest) {
			if err := os.Chmod(r.h.bin, 0o644); err != nil {
				t.Fatal(err)
			}
			return r.d, diagnoseRequest()
		},
		"is signed out": func(r *diagnoseRig) (Deps, DiagnoseRequest) {
			r.fake.Diagnosis.SignedOut = true
			return r.d, diagnoseRequest()
		},
	}
	for why, setup := range cases {
		r := newDiagnoseRig(t)
		r.script(t, "echo '{}'")
		d, q := setup(r)
		var refused *RefusedError
		if got, err := Diagnose(d, q); !errors.As(err, &refused) || !refused.Config() || !strings.Contains(err.Error(), strings.TrimPrefix(why, "unknown ")) {
			t.Errorf("%s: %+v, %v; want a config refusal saying so", why, got, err)
		}
		if slices.ContainsFunc(r.fake.Calls(), func(c string) bool { return strings.HasPrefix(c, "diagnose ") }) {
			t.Errorf("%s: a refused diagnosis ran: %v", why, r.fake.Calls())
		}
		if left, _ := os.ReadDir(r.tmp); len(left) != 0 {
			t.Errorf("%s: scratch left behind: %v", why, left)
		}
	}
}

// plainAdapter is an adapter that runs no diagnosis.
type plainAdapter struct{ harness.Adapter }

// A child that keeps the output open past the harness's clean exit costs
// the answer nothing; it is killed with the rest of the group.
func TestDiagnosisKeepsACleanExitWhoseChildHoldsTheOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child")
	bin := filepath.Join(dir, "harness")
	write(t, bin, "#!/bin/sh\nsleep 120 &\necho $! > "+pidFile+"\necho '{\"a\":1}'\nexit 0\n", 0o755)
	got := runDiagnosis(process{bin: bin, dir: dir, env: []string{"PATH=" + os.Getenv("PATH")}, timeout: time.Minute})
	if got.timedOut || got.exit != 0 || got.failed(60) != "" || strings.TrimSpace(string(got.stdout)) != `{"a":1}` {
		t.Errorf("run %+v", got)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("child %d outlived the harness", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
