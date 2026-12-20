package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// unreachable is a server address nothing listens on: the privileged
// port 1, which no test can bind.
const unreachable = "http://127.0.0.1:1"

// set moves the clock to at.
func (c *stackClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

// gateWorld is the world of the gate-record acceptance tests: a control
// server on a real store over httptest, holding owner/demo and
// owner/other; the host mac, whose engine home holds its host file and
// whose data directory keeps unsent records; and one clock that the server,
// engine gate record and the host's load probe read. Each target repo is a
// real git repository in its own directory.
type gateWorld struct {
	t         *testing.T
	clock     *stackClock
	svc       control.Service
	store     *control.Store
	url       string
	tokenFile string
	home      string
	data      string
	repos     map[string]string // repository ID by slug
}

func newGateWorld(t *testing.T) *gateWorld {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	w := &gateWorld{t: t, store: store, clock: &stackClock{at: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)},
		home: t.TempDir(), data: t.TempDir(), repos: map[string]string{}}
	w.svc = control.Service{Store: store, Now: w.clock.now}
	token := control.Secret()
	server := httptest.NewServer(control.Handler(w.svc, token, t.Logf))
	t.Cleanup(server.Close)
	w.url, w.tokenFile = server.URL, filepath.Join(t.TempDir(), "token")
	putFile(t, w.tokenFile, token)
	putFile(t, filepath.Join(hosts.ConfigDir(w.home), "host"), "mac\n")
	for _, slug := range []string{"owner/demo", "owner/other"} {
		resp, err := w.svc.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "create", Key: control.Secret(),
			Item: control.Item{Kind: "repo", Title: slug, Slug: slug, Remote: "https://github.com/" + slug + ".git"}})
		if err != nil {
			t.Fatal(err)
		}
		w.repos[slug] = resp.Item.ID
	}
	return w
}

// repo is a git repository whose origin names slug, with files committed
// on main and .test-ai-results ignored, as a target repo's gate leaves it.
func (w *gateWorld) repo(slug string, files map[string]string) string {
	w.t.Helper()
	root := w.t.TempDir()
	files[".gitignore"] = ".test-ai-results/\n"
	for name, text := range files {
		putFile(w.t, filepath.Join(root, name), text)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"remote", "add", "origin", "https://github.com/" + slug + ".git"},
		{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			w.t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

// local is the host's own CLIs as engine gate record runs them: real git,
// and a load probe that reads a 1-minute load average of 0.5.
func (w *gateWorld) local(name string, args ...string) (string, error) {
	switch line := strings.Join(args, " "); {
	case name == "git":
		return session.Exec(name, args...)
	case name == "cat" && line == "/proc/loadavg":
		return "0.50 0.40 0.30 1/200 300\n", nil
	case name == "sysctl" && line == "-n vm.loadavg":
		return "{ 0.50 0.40 0.30 }\n", nil
	}
	w.t.Errorf("engine gate record ran %s %v", name, args)
	return "", errors.New("not on this host")
}

// gateLane is one lane of a gate run's summary.md.
type gateLane struct {
	name    string
	seconds float64
}

// gate leaves the summary of a gate run in root, as the repo's test verb
// does, that started at started and ran lanes in parallel, and moves the
// clock to its end.
func (w *gateWorld) gate(root string, started time.Time, lanes ...gateLane) {
	w.t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "# Quality gate results\n\nRun started: %s\n\n", started.Format(time.RFC3339))
	longest := 0.0
	for _, l := range lanes {
		fmt.Fprintf(&b, "- PASS %s (%.1fs) — .test-ai-results/%s.txt\n", l.name, l.seconds, l.name)
		longest = max(longest, l.seconds)
	}
	b.WriteString("\nOverall: PASS\n")
	putFile(w.t, filepath.Join(root, ".test-ai-results", "summary.md"), b.String())
	w.clock.set(started.Add(time.Duration(longest*float64(time.Second)) + time.Second))
}

// record runs engine gate record in root, as the operator outside an
// engine session, against url, and returns its exit code, output and
// warnings.
func (w *gateWorld) record(root, url string) (int, string, string) {
	w.t.Helper()
	var out, errOut bytes.Buffer
	vars := map[string]string{"ENGINE_SERVER_URL": url, "ENGINE_SERVER_TOKEN_FILE": w.tokenFile, "XDG_DATA_HOME": w.data}
	code := Run([]string{"gate", "record"}, Env{In: strings.NewReader(""), Out: &out, Err: &errOut, Getenv: func(k string) string { return vars[k] },
		Home: w.home, Dir: root, Now: w.clock.now, Local: w.local})
	return code, out.String(), errOut.String()
}

// sample stores a background load sample of mac at at, as a coordinator
// pass does from the host's status reply.
func (w *gateWorld) sample(at time.Time, load float64) {
	w.t.Helper()
	if err := w.svc.SawLoad([]control.LoadSample{{Host: "mac", At: at, Load1: load, CPUs: 8}}); err != nil {
		w.t.Fatal(err)
	}
}

// runs are slug's stored runs, newest first, as engine gate runs --json
// prints them to the operator.
func (w *gateWorld) runs(slug string) []control.StoredGateRun {
	w.t.Helper()
	code, out, errOut := gateRuns(w.t, w.operatorEnv(), "--json", slug)
	var runs []control.StoredGateRun
	if code != 0 || json.Unmarshal([]byte(out), &runs) != nil {
		w.t.Fatalf("engine gate runs %s: exit %d, %s%s", slug, code, out, errOut)
	}
	return runs
}

func (w *gateWorld) operatorEnv() func(string) string {
	return func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": w.url, "ENGINE_SERVER_TOKEN_FILE": w.tokenFile}[k]
	}
}

// stored is the whole record the server keeps of slug's run.
func (w *gateWorld) stored(slug, run string) gate.Record {
	w.t.Helper()
	var rec gate.Record
	if err := w.store.Read(context.Background(), func(tx *control.Tx) error {
		rec = tx.GateRecordOf(w.repos[slug], run)
		return tx.Err()
	}); err != nil {
		w.t.Fatal(err)
	}
	return rec
}

// printedRun is the run a printed gate record line names.
func printedRun(t *testing.T, line string) string {
	t.Helper()
	run, ok := strings.CutPrefix(strings.SplitN(line, ":", 2)[0], "gate run ")
	if !ok {
		t.Fatalf("no gate run line: %q", line)
	}
	return run
}

// treeOf is the paths under root, .git left out.
func treeOf(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.Name() == ".git":
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// fixture is a report fixture of the readers' tests.
func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "gatewrite", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// putFile writes content to path, making its directories.
func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, content)
}
