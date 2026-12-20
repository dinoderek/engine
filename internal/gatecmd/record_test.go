package gatecmd

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/session"
)

func adopted() map[string]string {
	return map[string]string{
		"go.mod":                      "module example.com/m\n",
		".test-ai-results/summary.md": recordSummary,
		".test-ai-results/go-test.jsonl": `{"Action":"pass","Package":"example.com/m/a","Test":"TestA","Elapsed":0.5}` + "\n" +
			`{"Action":"pass","Package":"example.com/m/a","Elapsed":0.6}` + "\n",
		"engine.toml": recordConfig,
	}
}

// The record command builds the run's record, with the load as the gate
// ended, sends it, and prints the run's reference, load and drift on
// one line.
func TestRecordPrintsTheReferenceLoadAndDrift(t *testing.T) {
	t.Parallel()
	drift := []gate.Drift{{Kind: gate.KindLane, Name: "unit", Seconds: 90, Baseline: 60}, {Kind: gate.KindPackage, Lane: "unit", Name: "a", Seconds: 3, Baseline: 6}}
	load := &gate.Load{Peak: 2.1, End: &gate.Sample{}, Baseline: &gate.Sample{Load1: 1, CPUs: 2}}
	for _, c := range []struct {
		name     string
		load     *gate.Load
		overlaps int
		judge    *gate.Judgement
		want     string
	}{
		{"steady", load, 0, &gate.Judgement{Baseline: 5}, ": no drift; load 2.10 per CPU at peak, 0.50 at the start\n"},
		{"overlap", nil, 1, &gate.Judgement{Baseline: 3}, ": no drift (3 baseline runs); beside 1 other gate run(s)\n"},
		{"drift", load, 0, &gate.Judgement{Baseline: 5, Drift: drift}, ": drift: lane unit +50%, package unit/a -50%; load 2.10 per CPU at peak, 0.50 at the start\n"},
		{"no samples", &gate.Load{}, 0, &gate.Judgement{Baseline: 5}, ": no drift\n"},
		{"no judgement", nil, 0, nil, ": drift unavailable\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := newRecordRig(t, adopted())
			g.reply = replyWith(control.StoredGateRun{Judgement: c.judge, Load: c.load, Overlaps: c.overlaps})
			code, out, errOut := g.record()
			sent := g.submitted()
			if code != 0 || errOut != "" || len(sent) != 1 {
				t.Fatalf("exit %d, stderr %q, %d records sent", code, errOut, len(sent))
			}
			run := sent[0].Run
			if want := "gate run " + run.Run + c.want; out != want {
				t.Errorf("stdout %q, want %q", out, want)
			}
			if !strings.HasPrefix(run.Run, "20261219T201500Z-") || run.Repo != "owner/demo" || run.Host != "mac" || run.Commit != "c27abec" ||
				run.Branch != "feat/x" || !run.Dirty || run.Load1 != 64 || run.CPUs != runtime.NumCPU() || len(run.Top) == 0 || run.Top[0].Command != "go test" || run.Writer != "test" {
				t.Errorf("the run row %+v", run)
			}
			if lanes := sent[0].Lanes; len(lanes) != 2 || lanes[1].Level != gate.LevelTests || len(sent[0].Tests) != 1 {
				t.Errorf("lanes %+v, tests %+v", lanes, sent[0].Tests)
			}
			if len(g.unsent()) != 0 {
				t.Errorf("a record the server took was kept: %v", g.unsent())
			}
		})
	}
}

// A record the server did not take (a 5xx, a timeout, a refused
// connection) is kept, once; the next record command sends it first, and
// deletes it once the server takes it.
func TestRecordKeepsWhatTheServerDidNotTakeAndSendsItNextTime(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		first func(*recordRig) (int, string, string)
	}{
		{"5xx", func(g *recordRig) (int, string, string) {
			g.reply = replyStatus(http.StatusServiceUnavailable)
			return g.record()
		}},
		{"timeout", func(g *recordRig) (int, string, string) {
			g.reply = func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
			return g.recordWithTimeouts()
		}},
		{"refused", func(g *recordRig) (int, string, string) {
			g.vars["ENGINE_SERVER_URL"] = closedURL(g.t)
			return g.record()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := newRecordRig(t, adopted())
			good := g.vars["ENGINE_SERVER_URL"]
			code, out, errOut := c.first(g)
			kept := g.unsent()
			if code != 0 || out != "" || len(kept) != 1 || !strings.Contains(errOut, "engine gate record: the server did not take run "+kept[0]+", kept in ") {
				t.Fatalf("exit %d, stdout %q, stderr %q, kept %v", code, out, errOut, kept)
			}
			g.vars["ENGINE_SERVER_URL"] = good
			g.set(replyWith(control.StoredGateRun{Judgement: &gate.Judgement{Baseline: 5}}))
			writeFile(t, filepath.Join(g.root, ".test-ai-results", "summary.md"), strings.Replace(recordSummary, "20:15:00Z", "20:45:00Z", 1))
			code, out, errOut = g.record()
			sent := g.submitted()
			if n := len(sent); code != 0 || errOut != "" || n < 2 || sent[n-2].Run.Run != kept[0] || !strings.HasPrefix(sent[n-1].Run.Run, "20261219T204500Z-") {
				t.Fatalf("then: exit %d, stderr %q, %d sent", code, errOut, n)
			}
			if !strings.HasSuffix(out, ": no drift; 1 unsent run(s) sent first\n") || len(g.unsent()) != 0 {
				t.Errorf("then: stdout %q, kept %v", out, g.unsent())
			}
		})
	}
}

// closedURL is the URL of a server that is no longer listening.
func closedURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	_ = l.Close()
	return url
}

// A record the server refuses for good (4xx) is dropped with one warning,
// as is an unsent one it refuses; an unreachable server keeps every record
// and sends none after it.
func TestRecordDropsWhatTheServerRefuses(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusRequestEntityTooLarge} {
		g := newRecordRig(t, adopted())
		g.reply = replyStatus(status)
		code, out, errOut := g.record()
		if code != 0 || out != "" || !strings.Contains(errOut, "for good, so it is dropped: "+http.StatusText(status)) || len(g.unsent()) != 0 {
			t.Errorf("%d: exit %d, stdout %q, stderr %q, kept %v", status, code, out, errOut, g.unsent())
		}
	}
	g := newRecordRig(t, adopted())
	g.reply = replyStatus(http.StatusServiceUnavailable)
	g.record()
	g.set(replyStatus(http.StatusBadRequest))
	writeFile(t, filepath.Join(g.root, ".test-ai-results", "summary.md"), strings.Replace(recordSummary, "20:15:00Z", "20:45:00Z", 1))
	code, _, errOut := g.record()
	if code != 0 || strings.Count(errOut, "so it is dropped") != 2 || len(g.unsent()) != 0 {
		t.Errorf("an unsent record refused: exit %d, stderr %q, kept %v", code, errOut, g.unsent())
	}
	g.vars["ENGINE_SERVER_URL"] = closedURL(t)
	writeFile(t, filepath.Join(g.root, ".test-ai-results", "summary.md"), recordSummary)
	g.record()
	writeFile(t, filepath.Join(g.root, ".test-ai-results", "summary.md"), strings.Replace(recordSummary, "20:15:00Z", "20:50:00Z", 1))
	before := len(g.submitted())
	if code, _, errOut = g.record(); code != 0 || len(g.unsent()) != 2 || !strings.Contains(errOut, "did not take the runs before it") || len(g.submitted()) != before {
		t.Errorf("unreachable: exit %d, stderr %q, kept %v", code, errOut, g.unsent())
	}
}

// With no engine.toml the record has lane rows only; with no summary.md
// there is nothing to record, and one warning says so.
func TestRecordWithoutConfigOrSummary(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, map[string]string{".test-ai-results/summary.md": recordSummary})
	code, out, errOut := g.record()
	sent := g.submitted()
	if code != 0 || errOut != "" || !strings.HasPrefix(out, "gate run ") || len(sent) != 1 {
		t.Fatalf("no engine.toml: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if rec := sent[0]; len(rec.Lanes) != 2 || rec.Lanes[0].Level != gate.LevelLane || rec.Lanes[1].Level != gate.LevelLane || len(rec.Tests) != 0 {
		t.Errorf("no engine.toml: lanes %+v", rec.Lanes)
	}
	g = newRecordRig(t, map[string]string{"engine.toml": recordConfig})
	code, out, errOut = g.record()
	if code != 0 || out != "" || !strings.HasPrefix(errOut, "engine gate record: nothing to record: no gate run to read") || len(g.submitted()) != 0 {
		t.Errorf("no summary.md: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	g = newRecordRig(t, map[string]string{".test-ai-results/summary.md": recordSummary, "engine.toml": "[gate.rules]\nbogus = 1\n"})
	if code, out, errOut = g.record(); code != 0 || out == "" || !strings.Contains(errOut, "engine.toml has 1 problem(s), which engine gate check names") {
		t.Errorf("a bad engine.toml: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// A host with no host file is named by its hostname, else "unknown".
func TestRecordNamesAHostWithNoHostFile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		hostname func() (string, error)
		want     string
	}{{func() (string, error) { return "machine.local", nil }, "machine.local"}, {nil, "unknown"}} {
		g := newRecordRig(t, adopted())
		g.env.Home = t.TempDir()
		g.env.Hostname = c.hostname
		if code, _, errOut := g.record(); code != 0 || errOut != "" || g.submitted()[0].Run.Host != c.want {
			t.Errorf("exit %d, stderr %q, host %q, want %q", code, errOut, g.submitted()[0].Run.Host, c.want)
		}
	}
}

// Inside an engine session whose environment names no server, the record
// goes with the credential its run directory keeps.
func TestRecordUsesTheSessionsCredential(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	url := g.vars["ENGINE_SERVER_URL"]
	delete(g.vars, "ENGINE_SERVER_URL")
	g.env.Connect = func() (control.Client, error) { return control.Client{URL: closedURL(t), Token: "operator-token"}, nil }
	dir, err := session.RunDir(g.home, "demo-7-20261219T200000Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := session.WriteRecord(dir, session.Record{RunID: "demo-7-20261219T200000Z", Worktree: g.root}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "server-session.json"), `{"URL":"`+url+`","Attempt":"a7"}`)
	writeFile(t, filepath.Join(dir, "server-token"), strings.Repeat("s", 64)+"\n")
	code, out, errOut := g.record()
	if code != 0 || errOut != "" || out == "" || !slices.Equal(g.authors, []string{"Bearer " + strings.Repeat("s", 64)}) {
		t.Errorf("exit %d, stdout %q, stderr %q, sent as %v", code, out, errOut, g.authors)
	}
}

// Outside a repository nothing is recorded; a usage error is exit 2.
func TestRecordOutsideARepository(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	g.env.Dir = t.TempDir()
	if code, out, errOut := g.record(); code != 0 || out != "" || !strings.Contains(errOut, "is not inside a repository; nothing recorded") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code := Main([]string{"record", "x"}, Env{Out: &strings.Builder{}, Err: &strings.Builder{}}); code != 2 {
		t.Errorf("record x: exit %d, want 2", code)
	}
}

func TestRepoSlug(t *testing.T) {
	t.Parallel()
	for remote, want := range map[string]string{
		"https://github.com/o/r.git": "o/r", "git@github.com:o/r.git": "o/r", "ssh://git@github.com/o/r.git\n": "o/r",
		"https://github.com/o/r/": "o/r", "/srv/git/o/r": "o/r", "r": "", "https://github.com/o/..": "", "https://h/o/r q": "",
	} {
		if got, ok := repoSlug(remote); got != want || ok != (want != "") {
			t.Errorf("repoSlug(%q) = %q, %v; want %q", remote, got, ok, want)
		}
	}
}

// With no data directory, a record the server did not take cannot be
// kept, and one warning says so.
func TestRecordWithNoDataDirectory(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	delete(g.vars, "XDG_DATA_HOME")
	g.env.Home = ""
	g.reply = replyStatus(http.StatusBadGateway)
	code, out, errOut := g.record()
	if code != 0 || out != "" || !strings.Contains(errOut, "no engine data directory to keep unsent records in") ||
		!strings.Contains(errOut, "and it cannot be kept: Bad Gateway") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// A load probe that fails leaves the run row with no end sample: no CPU
// count, load or processes, which the judge reads as no end sample.
func TestRecordWithAFailedLoadProbeCarriesNoEndSample(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	g.env.Run = func(name string, args ...string) (string, error) {
		if name == "cat" || name == "sysctl" {
			return "", os.ErrPermission
		}
		return fakeRun(name, args...)
	}
	code, _, errOut := g.record()
	sent := g.submitted()
	if code != 0 || errOut != "" || len(sent) != 1 {
		t.Fatalf("exit %d, stderr %q, %d records sent", code, errOut, len(sent))
	}
	if run := sent[0].Run; run.CPUs != 0 || run.Load1 != 0 || len(run.Top) != 0 {
		t.Errorf("the run row claims an end sample: cpus %d, load1 %v, top %v", run.CPUs, run.Load1, run.Top)
	}
}
func TestCheckReportsRetiredRules(t *testing.T) {
	t.Parallel()
	files := adopted()
	files["engine.toml"] += "[gate.rules]\nload_per_cpu_ceiling = 1.5\npeak_multiple = 2\n"
	g := newRecordRig(t, files)
	var out, stderr strings.Builder
	g.env.Out, g.env.Err = &out, &stderr
	if code := Main([]string{"check"}, g.env); code != 0 || stderr.Len() != 0 || !strings.Contains(out.String(), "gate.rules.load_per_cpu_ceiling does nothing\ngate.rules.peak_multiple does nothing\n") {
		t.Errorf("exit %d: %s %s", code, out.String(), stderr.String())
	}
}
