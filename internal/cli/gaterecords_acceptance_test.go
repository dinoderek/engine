package cli

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// The acceptance tests of gate records, end to end through engine gate
// record and engine gate runs against a real store (gaterecords_rig_test.go);
// a session's routes are in gaterecords_session_acceptance_test.go.

const goReports = `[[gate.report]]
lane = "unit"
kind = "tests"
format = "go-test-json"
path = ".test-ai-results/go-test.jsonl"

[[gate.report]]
lane = "unit"
kind = "coverage"
format = "go-cover"
path = ".test-ai-results/cover.out"
`

const junitReports = `[[gate.report]]
lane = "unit"
kind = "tests"
format = "junit-xml"
path = ".test-ai-results/junit/*.xml"

[[gate.report]]
lane = "unit"
kind = "coverage"
format = "lcov"
path = ".test-ai-results/lcov.info"
`

// A repo that declares a go-test-json and a go-cover report, and one that
// declares junit-xml and lcov: engine gate record stores each run with its
// lane, package, test and coverage rows, each lane at the level its reports
// reach and each coverage row in its unit; engine gate runs lists them with
// their repo, host, commit, branch, arrival and levels. Neither worktree
// gains a file.
func TestGateRecordStoresEachDeclaredFormatAtItsLevelAndUnit(t *testing.T) {
	t.Parallel()
	w := newGateWorld(t)
	goRepo := w.repo("owner/demo", map[string]string{"engine.toml": goReports})
	putFile(t, filepath.Join(goRepo, ".test-ai-results", "go-test.jsonl"), fixture(t, "go-test.jsonl"))
	putFile(t, filepath.Join(goRepo, ".test-ai-results", "cover.out"), fixture(t, "cover.out"))
	jsRepo := w.repo("owner/other", map[string]string{"engine.toml": junitReports})
	putFile(t, filepath.Join(jsRepo, ".test-ai-results", "junit", "jest.xml"), fixture(t, "junit-jest.xml"))
	putFile(t, filepath.Join(jsRepo, ".test-ai-results", "junit", "pytest.xml"), fixture(t, "junit-pytest.xml"))
	putFile(t, filepath.Join(jsRepo, ".test-ai-results", "lcov.info"), fixture(t, "lcov-branches.info"))
	started := w.clock.now()
	for _, c := range []struct {
		slug, root string
		units      []string
	}{{"owner/demo", goRepo, []string{gate.UnitStatements}}, {"owner/other", jsRepo, []string{gate.UnitLines, gate.UnitBranches}}} {
		started = started.Add(10 * time.Minute)
		w.sample(started.Add(-30*time.Second), 0.5)
		w.sample(started.Add(30*time.Second), 0.5)
		w.gate(c.root, started, gateLane{"lint", 3.1}, gateLane{"unit", 61.5})
		before := treeOf(t, c.root)
		code, out, errOut := w.record(c.root, w.url)
		if code != 0 || errOut != "" || !strings.HasPrefix(out, "gate run ") || !strings.Contains(out, ": quiet, no drift") {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", c.slug, code, out, errOut)
		}
		if after := treeOf(t, c.root); !slices.Equal(after, before) {
			t.Errorf("%s: the worktree went from %q to %q", c.slug, before, after)
		}
		wantRows(t, c.slug, w.stored(c.slug, printedRun(t, out)), c.units)
		head, _ := exec.Command("git", "-C", c.root, "rev-parse", "HEAD").Output()
		runs := w.runs(c.slug)
		if len(runs) != 1 || runs[0].Run.Repo != c.slug || runs[0].Run.Host != "mac" || runs[0].Run.Commit != strings.TrimSpace(string(head)) ||
			runs[0].Run.Branch != "main" || runs[0].Run.Dirty || runs[0].Arrival != control.ArrivalSubmitted || runs[0].Task != "" || runs[0].Run.Format != gate.Format {
			t.Errorf("%s: engine gate runs --json listed %+v", c.slug, runs)
		}
		code, text, _ := gateRuns(t, w.operatorEnv(), c.slug)
		if code != 0 || !contains(text, printedRun(t, out), " mac ", " quiet ", " submitted ", "lint lane pass 3.1s", "unit coverage pass 61.5s") {
			t.Errorf("%s: engine gate runs printed %q", c.slug, text)
		}
	}
}

// wantRows fails unless rec's lint lane is at level lane and its unit lane
// at coverage, with package and test rows, and coverage rows of every scope
// in exactly units.
func wantRows(t *testing.T, slug string, rec gate.Record, want []string) {
	t.Helper()
	levels := map[string]string{}
	for _, l := range rec.Lanes {
		levels[l.Name] = l.Level
	}
	if levels["lint"] != gate.LevelLane || levels["unit"] != gate.LevelCoverage {
		t.Errorf("%s: lane levels %v", slug, levels)
	}
	if len(rec.Packages) == 0 || len(rec.Tests) == 0 || rec.Packages[0].Lane != "unit" || rec.Tests[0].Lane != "unit" {
		t.Errorf("%s: %d package and %d test rows", slug, len(rec.Packages), len(rec.Tests))
	}
	scopes, units := map[string]bool{}, map[string]bool{}
	for _, cov := range rec.Coverage {
		scopes[cov.Scope], units[cov.Unit] = true, true
	}
	if !slices.Equal(slices.Sorted(maps.Keys(units)), slices.Sorted(slices.Values(want))) {
		t.Errorf("%s: coverage in %v, want %v", slug, units, want)
	}
	if !scopes[gate.ScopeTotal] || !scopes[gate.ScopePackage] || !scopes[gate.ScopeFile] {
		t.Errorf("%s: coverage scopes %v", slug, scopes)
	}
}

// engine gate record never fails its caller: with the server unreachable
// it exits 0, prints one warning and keeps the record in the host's engine
// data directory, outside the worktree; the next call on the host sends it
// first, and a record ingested twice is stored once. A missing report
// leaves its lane at level lane, the run naming why; a repository the
// server does not know is refused for good, with one warning, and nothing
// is kept.
func TestGateRecordNeverFailsAndKeepsWhatTheServerDidNotTakeOutsideTheWorktree(t *testing.T) {
	t.Parallel()
	w := newGateWorld(t)
	root := w.repo("owner/demo", map[string]string{"engine.toml": goReports})
	putFile(t, filepath.Join(root, ".test-ai-results", "go-test.jsonl"), fixture(t, "go-test.jsonl"))
	started := w.clock.now()
	w.gate(root, started, gateLane{"unit", 20})
	before := treeOf(t, root)
	code, out, errOut := w.record(root, unreachable)
	unsent := filepath.Join(w.data, "engine", "gate-unsent")
	kept, _ := filepath.Glob(filepath.Join(unsent, "*.jsonl"))
	if code != 0 || out != "" || strings.Count(errOut, "\n") != 1 || !strings.HasPrefix(errOut, "engine gate record: ") ||
		!strings.Contains(errOut, "kept in "+unsent) || len(kept) != 1 {
		t.Fatalf("unreachable: exit %d, stdout %q, stderr %q, kept %q", code, out, errOut, kept)
	}
	if after := treeOf(t, root); !slices.Equal(after, before) {
		t.Errorf("the worktree went from %q to %q", before, after)
	}
	first := strings.TrimSuffix(filepath.Base(kept[0]), ".jsonl")
	data, err := os.ReadFile(kept[0])
	if err != nil {
		t.Fatal(err)
	}
	w.gate(root, started.Add(10*time.Minute), gateLane{"unit", 20})
	code, out, errOut = w.record(root, w.url)
	if code != 0 || errOut != "" || !strings.HasSuffix(out, "; 1 unsent run(s) sent first\n") {
		t.Fatalf("back: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if left, _ := filepath.Glob(filepath.Join(unsent, "*")); len(left) != 0 {
		t.Errorf("unsent records left after the resend: %q", left)
	}
	if _, err := w.svc.Execute(control.Actor{Name: "operator", Role: "operator"},
		control.Request{Op: "gate-submit", Key: control.Secret(), Body: string(data)}); err != nil {
		t.Fatalf("submit again: %v", err)
	}
	runs := w.runs("owner/demo")
	if len(runs) != 2 || runs[1].Run.Run != first || runs[0].Run.Run != printedRun(t, out) {
		t.Fatalf("stored %d runs, want the kept run and the new one once each: %+v", len(runs), runs)
	}
	if levels := lanesOf(runs[0]); levels["unit"] != gate.LevelTests || len(runs[0].Run.Unread) != 1 || runs[0].Run.Unread[0].Path != ".test-ai-results/cover.out" {
		t.Errorf("a missing report: lanes %v, unread %+v", levels, runs[0].Run.Unread)
	}
	stranger := w.repo("owner/unknown", map[string]string{})
	w.gate(stranger, started.Add(20*time.Minute), gateLane{"unit", 5})
	code, out, errOut = w.record(stranger, w.url)
	if left, _ := filepath.Glob(filepath.Join(unsent, "*")); code != 0 || out != "" || strings.Count(errOut, "\n") != 1 ||
		!strings.Contains(errOut, "refused run") || len(left) != 0 {
		t.Errorf("an unknown repo: exit %d, stdout %q, stderr %q, kept %q", code, out, errOut, left)
	}
}

func lanesOf(r control.StoredGateRun) map[string]string {
	out := map[string]string{}
	for _, l := range r.Lanes {
		out[l.Name] = l.Level
	}
	return out
}

// A run is quiet with background samples before and inside it at a low
// load and no other gate run on the host; contended when another recorded
// run on the host overlaps it; unjudged with no sample in the 90 seconds
// before its start. The record carries the host's load as the gate ended.
func TestGateRunVerdictsComeFromTheHostsSamplesAndOverlappingRuns(t *testing.T) {
	t.Parallel()
	w := newGateWorld(t)
	root, other := w.repo("owner/demo", map[string]string{}), w.repo("owner/demo", map[string]string{})
	started := w.clock.now()
	w.sample(started.Add(-20*time.Second), 0.5)
	w.sample(started.Add(60*time.Second), 0.6)
	w.gate(root, started, gateLane{"unit", 100})
	_, out, errOut := w.record(root, w.url)
	quiet := printedRun(t, out)
	if !strings.Contains(out, ": quiet, no drift") || errOut != "" {
		t.Fatalf("with samples around it: %q %q", out, errOut)
	}
	w.gate(other, started.Add(50*time.Second), gateLane{"unit", 100})
	if _, out, _ = w.record(other, w.url); !strings.Contains(out, ": contended (overlaps 1 other gate run(s) on the host)") {
		t.Errorf("a run overlapping %s printed %q", quiet, out)
	}
	w.gate(root, started.Add(time.Hour), gateLane{"unit", 100})
	if _, out, _ = w.record(root, w.url); !strings.Contains(out, ": unjudged (no load sample in the 90 s before the start)") {
		t.Errorf("with no sample before it: %q", out)
	}
	verdicts := map[string]string{}
	for _, r := range w.runs("owner/demo") {
		verdicts[r.Run.Run] = r.Judgement.Verdict
		if r.Run.Load1 != 0.5 {
			t.Errorf("run %s carries the end sample %v, want the probe's 0.5", r.Run.Run, r.Run.Load1)
		}
	}
	if len(verdicts) != 3 || verdicts[quiet] != gate.Contended {
		t.Errorf("read back, the verdicts are %v; the first run turns contended once the overlap is known", verdicts)
	}
}

// After enough quiet, passing runs of the same lanes, a run far slower
// prints its drift; one 15% slower drifts only under the tighter
// drift_percent its own engine.toml sets.
func TestGateRecordPrintsDriftAgainstQuietRunsByTheRepoOwnRules(t *testing.T) {
	t.Parallel()
	w := newGateWorld(t)
	root := w.repo("owner/demo", map[string]string{})
	at := w.clock.now()
	run := func(unit float64) string {
		t.Helper()
		at = at.Add(10 * time.Minute)
		w.sample(at.Add(-30*time.Second), 0.5)
		w.sample(at.Add(45*time.Second), 0.5)
		w.gate(root, at, gateLane{"unit", unit})
		code, out, errOut := w.record(root, w.url)
		if code != 0 || errOut != "" || !strings.Contains(out, ": quiet") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		return out
	}
	for range 5 {
		if out := run(60); !strings.HasSuffix(out, "no drift\n") {
			t.Fatalf("a run with too little history drifted: %q", out)
		}
	}
	if out := run(69); !strings.HasSuffix(out, "no drift\n") {
		t.Errorf("15%% slower under the default 20%%: %q", out)
	}
	putFile(t, filepath.Join(root, "engine.toml"), "[gate.rules]\ndrift_percent = 10\n")
	if out := run(69); !strings.HasSuffix(out, "drift: run +15%, lane unit +15%\n") {
		t.Errorf("15%% slower under drift_percent = 10: %q", out)
	}
	if err := os.Remove(filepath.Join(root, "engine.toml")); err != nil {
		t.Fatal(err)
	}
	if out := run(90); !strings.HasSuffix(out, "drift: run +50%, lane unit +50%\n") {
		t.Errorf("50%% slower: %q", out)
	}
}

// The build skill tells a builder to cite the printed gate run line in the
// PR body, and to rerun or state a contended gate.
func TestTheBuildSkillCitesTheGateRunLine(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "engine", "skills", "build", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(data)), " ")
	for _, want := range []string{"If the gate printed a `gate run` line, cite its reference, verdict and drift in the gate evidence",
		"rerun a contended gate once or say it was contended"} {
		if !strings.Contains(text, want) {
			t.Errorf("the build skill lacks %q", want)
		}
	}
}
