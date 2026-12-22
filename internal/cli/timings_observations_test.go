package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// observing is an execution in w that submits runs of lanes api, web and
// lint, with their observations.
type observing struct {
	*timingsWorld
	task, attempt string
	client        control.Client
}

func newObserving(t *testing.T) observing {
	t.Helper()
	w := newTimingsWorld(t)
	do := func(r control.Request) control.Response {
		t.Helper()
		r.Key = control.Secret()
		out, err := w.svc.Execute(control.Actor{Name: "operator", Role: "operator"}, r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	plan := do(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: "r1", Title: "A feature", Body: "Agreed requirements"}}).Item
	task := do(control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: "r1", Plan: plan.ID, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	do(control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	claimed := do(control.Request{Op: "claim", ID: task.ID, Body: "mac", State: "claude"})
	return observing{w, task.ID, claimed.Attempt.ID, control.Client{URL: w.server.URL, Token: claimed.Credential}}
}

// observed is one test case as its report would give it.
type observed struct {
	lane, suite, class, name string
	seconds                  any // nil when the report has none
	result                   string
}

// cases are n reported cases of the two lanes: labels that need escaping,
// every ninth one repeated, some untimed, skipped, failed or of no time.
func cases(n int) []observed {
	out := make([]observed, 0, n)
	for i := range n {
		o := observed{lane: "api", suite: fmt.Sprintf(`pkg.Secret<%d> & "Q"`, i/5), class: "pkg.Secret", name: fmt.Sprintf("works[\u00e9\t%d]", i), seconds: float64(i*7919%99991) / 1e5, result: gate.Pass}
		if i >= n*3/4 {
			o.lane, o.class = "web", ""
		}
		switch i % 9 {
		case 2:
			o.seconds = nil
		case 3:
			o.result, o.seconds = gate.Skip, 0.0
		case 5:
			o.result = gate.Fail
		case 8:
			o.suite, o.class, o.name = out[i-1].suite, out[i-1].class, out[i-1].name
		}
		out = append(out, o)
	}
	return out
}

// submit stores run, failed, with cs as its observations, and returns the
// payload's size.
func (o observing) submit(t *testing.T, run string, cs []observed) int {
	t.Helper()
	started := timingsStart.Add(23 * time.Hour)
	rec := gate.Record{Run: gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: run, Repo: "owner/demo", Host: "mac", OS: "linux", CPUs: 4, Commit: "c0ffee",
		Lanes: "api,lint,web", Started: started, Seconds: 10, Result: gate.Fail, Writer: "0.32.0"}}
	for _, lane := range []string{"api", "lint", "web"} {
		rec.Lanes = append(rec.Lanes, gate.Lane{Kind: gate.KindLane, Name: lane, Seconds: 9, Result: gate.Fail, Level: gate.LevelLane})
	}
	data, err := gate.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.client.Call(t.Context(), control.Request{Op: "gate-submit", Body: string(data)}); err != nil {
		t.Fatal(err)
	}
	pw := gate.NewObservationWriter(run, "test-impacted", []gate.ObservationLane{{Name: "api", Reports: 2}, {Name: "web", Reports: 1}})
	for _, c := range cs {
		secs, timed := c.seconds.(float64)
		if err = pw.Add(gate.CaseObservation{Lane: c.lane, Group: gate.SuiteKey(c.suite), Case: gate.CaseKey(c.suite, c.class, c.name), Seconds: secs, Timed: timed, Result: c.result}); err != nil {
			t.Fatal(err)
		}
	}
	payload, _, err := pw.Close([]gate.ObservationLimit{{Lane: "lint", Limit: gate.LimitSummaryOnly}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.client.SubmitObservations(t.Context(), control.ObservationUpload{Repo: "owner/demo", Run: run, Attempt: o.attempt, Host: "mac", Started: started, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	return len(payload)
}

// readExport reads an export as a tool without engine would, from the
// documented rows alone. It refuses one whose rows do not add up to its
// header and to an end row that nothing follows.
func readExport(text string) (header map[string]any, tests []map[string]any, err error) {
	dec := json.NewDecoder(strings.NewReader(text))
	totals, ended := map[string]map[string]float64{}, false
	for dec.More() {
		var row map[string]any
		if err = dec.Decode(&row); err != nil {
			return nil, nil, err
		}
		if ended || (header == nil) != (row["kind"] == "header") {
			return nil, nil, errors.New("a row out of place")
		}
		switch row["kind"] {
		case "header":
			header = row
		case "test":
			tests = append(tests, row)
			lane := row["lane"].(string)
			if totals[lane] == nil {
				totals[lane] = map[string]float64{}
			}
			totals[lane]["cases"]++
			totals[lane][row["result"].(string)]++
		case "end":
			ended = row["complete"] == true && row["cases"] == float64(len(tests))
		}
	}
	if !ended || !strings.HasSuffix(text, "\n") {
		return nil, nil, errors.New("no end row that counts the rows")
	}
	for _, l := range header["lanes"].([]any) {
		lane := l.(map[string]any)
		for _, count := range []string{"cases", "pass", "fail", "skip"} {
			if lane[count] != totals[lane["name"].(string)][count] {
				return nil, nil, fmt.Errorf("%s of %v do not add up", count, lane["name"])
			}
		}
	}
	return header, tests, nil
}

// A run of 63,000 cases, whose payload is over the ordinary reply limit and
// whose rows are far over a report's page, exports through the real command
// into a private file: every case in report order under the keys of its
// labels, and nothing else in the file. The other views read as before.
func TestTimingsExportsOneRunsObservations(t *testing.T) {
	t.Parallel()
	o := newObserving(t)
	const run = "20261220T080000Z-big"
	cs := cases(63_000)
	size := o.submit(t, run, cs)
	views := func() string {
		var all strings.Builder
		for _, view := range [][]string{{"runs"}, {"slow"}, {"trend", "lane:unit"}, {"stragglers"}, {"coverage"}, {"adoption"}} {
			for _, flags := range [][]string{nil, {"--json"}} {
				code, out, errOut := o.run(t, append(append([]string{"r1"}, view...), flags...)...)
				fmt.Fprintf(&all, "%v %v %d\n%s%s", view, flags, code, out, errOut)
			}
		}
		return all.String()
	}
	before := views()
	path := filepath.Join(t.TempDir(), "run.jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var note bytes.Buffer
	cmd := exec.CommandContext(t.Context(), self, "timings", "owner/demo", "observations", run, "--json")
	cmd.Env = append(processEnv(), engineProcessVar+"=1", "HOME="+t.TempDir(), "ENGINE_SERVER_URL="+o.server.URL, "ENGINE_SERVER_TOKEN_FILE="+o.getenv("ENGINE_SERVER_TOKEN_FILE"))
	cmd.Stdout, cmd.Stderr = file, &note
	if err = errors.Join(cmd.Run(), file.Close()); err != nil {
		t.Fatalf("%v\n%s", err, note.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if size*4/3 <= 2<<20 || len(data) <= 8<<20 || !strings.HasPrefix(note.String(), "engine timings: 63000 cases of 2 lanes in run "+run) || strings.Count(note.String(), "\n") != 1 {
		t.Errorf("a payload of %d bytes gave %d, and said %q", size, len(data), note.String())
	}
	header, tests, err := readExport(string(data))
	if err != nil || len(tests) != len(cs) {
		t.Fatalf("%d rows: %v", len(tests), err)
	}
	for name, want := range map[string]any{"version": 1.0, "repo": "r1", "run": run, "task": o.task, "attempt": o.attempt, "host": "mac", "commit": "c0ffee",
		"dirty": false, "started": "2026-12-20T08:00:00Z", "command": "test-impacted", "result": "fail"} {
		if header[name] != want {
			t.Errorf("header %s is %v, want %v", name, header[name], want)
		}
	}
	if got := fmt.Sprint(header["limits"]); got != "[map[lane:lint limit:summary-only]]" {
		t.Errorf("limits %s", got)
	}
	checkRows(t, cs, tests)
	if strings.Contains(string(data), "Secret") {
		t.Error("the export holds a reported label")
	}
	if code, again, _ := o.run(t, "r1", "observations", run, "--json"); code != 0 || again != string(data) {
		t.Errorf("by ID, exit %d and %d bytes, not the same %d", code, len(again), len(data))
	}
	if after := views(); after != before {
		t.Errorf("the export changed a report:\n%s\nwas\n%s", after, before)
	}
}

// checkRows fails unless rows are cs, in order, under their labels' keys, a
// repeated label counted from 1 within its lane.
func checkRows(t *testing.T, cs []observed, rows []map[string]any) {
	t.Helper()
	groups, wantGroups, seen := map[any]bool{}, map[string]bool{}, map[string]int{}
	for i, c := range cs {
		key := gate.CaseKey(c.suite, c.class, c.name).String()
		seen[c.lane+key]++
		want := map[string]any{"kind": "test", "lane": c.lane, "group": gate.SuiteKey(c.suite).String(), "case": key, "ordinal": float64(seen[c.lane+key]), "seconds": c.seconds, "result": c.result}
		if got := fmt.Sprint(rows[i]); got != fmt.Sprint(want) {
			t.Fatalf("row %d is %s, want %v", i, got, want)
		}
		groups[rows[i]["group"]], wantGroups[c.suite] = true, true
	}
	if len(groups) != len(wantGroups) || len(seen) == len(cs) {
		t.Errorf("%d groups, want %d; %d keys of %d cases", len(groups), len(wantGroups), len(seen), len(cs))
	}
}

// A reader that follows the documented rows refuses an export cut anywhere,
// and one with a row lost.
func TestAnExportCutShortIsRefused(t *testing.T) {
	t.Parallel()
	o := newObserving(t)
	o.submit(t, "small", cases(12))
	code, out, errOut := o.run(t, "r1", "observations", "small", "--json")
	if _, _, err := readExport(out); code != 0 || err != nil {
		t.Fatalf("exit %d, %v: %s", code, err, errOut)
	}
	for n := range len(out) {
		if _, _, err := readExport(out[:n]); err == nil {
			t.Fatalf("%d of %d bytes were taken for the whole", n, len(out))
		}
	}
	lines := strings.SplitAfter(out, "\n")
	if _, _, err := readExport(strings.Join(append(lines[:5:5], lines[6:]...), "")); err == nil {
		t.Error("an export with a row lost was taken for the whole")
	}
}

// Whatever cannot be exported exits 1 with its reason and nothing on stdout:
// a run that kept nothing, one of another repository, damage, and an
// execution's own credential.
func TestTimingsRefusesToExport(t *testing.T) {
	t.Parallel()
	o := newObserving(t)
	o.submit(t, "small", cases(12))
	refused := func(name, says string, args ...string) {
		t.Helper()
		code, out, errOut := o.run(t, append(args, "--json")...)
		if code != 1 || out != "" || !strings.HasPrefix(errOut, "engine timings: ") || !strings.Contains(errOut, says) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", name, code, out, errOut)
		}
	}
	refused("nothing kept", "observations-unavailable: no execution submitted this run", "r1", "observations", "run-1")
	refused("another repository", "no such gate run of r2 is stored", "owner/other", "observations", "small")
	refused("an unknown run", "no such gate run of r1 is stored", "r1", "observations", "none")
	refused("an unknown repository", "no repository r9 is registered", "r9", "observations", "small")
	getenv, worker := o.getenv, filepath.Join(t.TempDir(), "worker")
	if err := os.WriteFile(worker, []byte(o.client.Token), 0o600); err != nil {
		t.Fatal(err)
	}
	o.getenv = func(k string) string {
		if k == "ENGINE_SERVER_TOKEN_FILE" {
			return worker
		}
		return getenv(k)
	}
	refused("an execution", "this operation requires the operator", "r1", "observations", "small")
	o.getenv = getenv
	files, err := filepath.Glob(filepath.Join(o.store.ObservationDir(), "*.gz"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if err = os.Truncate(files[0], 40); err != nil {
		t.Fatal(err)
	}
	refused("damage", "observations-invalid: ", "r1", "observations", "small")
	if err = os.RemoveAll(o.store.ObservationDir()); err != nil {
		t.Fatal(err)
	}
	refused("missing storage", "observations-unavailable: the server holds no observations", "r1", "observations", "small")
}
