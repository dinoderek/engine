package cli

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// replayCasesVar sets how many cases TestAReplayedGateExportsEveryCase
// replays, to measure a gate of real size:
//
//	ENGINE_REPLAY_CASES=63000 go test ./internal/cli -run TestAReplayed -v
//
// It is small by default, because the client's deadlines are real and the
// race detector slows the store many times over.
const (
	replayCasesVar = "ENGINE_REPLAY_CASES"
	replayCases    = 210
)

// reportSuite reads a JUnit document as a tool without engine would.
type reportSuite struct {
	Name   string        `xml:"name,attr"`
	Suites []reportSuite `xml:"testsuite"`
	Cases  []struct {
		Class   string    `xml:"classname,attr"`
		Name    string    `xml:"name,attr"`
		Time    *float64  `xml:"time,attr"`
		Failure *struct{} `xml:"failure"`
		Skipped *struct{} `xml:"skipped"`
	} `xml:"testcase"`
}

// labelled are the cases of the lane's reports in root, from the XML alone.
func labelled(t *testing.T, root, lane string) (out []observed) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(root, "reports", lane, "TEST-*.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var read func(s reportSuite)
	read = func(s reportSuite) {
		for _, c := range s.Cases {
			o := observed{lane: lane, suite: s.Name, class: c.Class, name: c.Name, result: "pass"}
			if c.Time != nil {
				o.seconds = *c.Time
			}
			if c.Failure != nil {
				o.result = "fail"
			} else if c.Skipped != nil {
				o.result = "skip"
			}
			out = append(out, o)
		}
		for _, inner := range s.Suites {
			read(inner)
		}
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var top reportSuite
		if err = xml.Unmarshal(data, &top); err != nil {
			t.Fatal(err)
		}
		read(top)
	}
	return out
}

// labelKey is the documented key of labels, worked out without engine.
func labelKey(domain string, parts ...string) string {
	h := sha256.New()
	h.Write(append([]byte(domain), 0))
	for _, p := range parts {
		_ = binary.Write(h, binary.BigEndian, uint32(len(p)))
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// attribute joins an export's rows to the labelled cases of the reports they
// came from. Every case must have its own row, with its values, and no row
// may be left over.
func attribute(want []observed, rows []map[string]any) error {
	at := func(lane, key any, ordinal int) string { return fmt.Sprint(lane, " ", key, " ", ordinal) }
	left := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		n, _ := row["ordinal"].(float64)
		left[at(row["lane"], row["case"], int(n))] = row
	}
	if len(left) != len(rows) {
		return errors.New("two rows for one occurrence")
	}
	seen := map[string]int{}
	for _, o := range want {
		key := labelKey("case-v1", o.suite, o.class, o.name)
		seen[o.lane+key]++
		id := at(o.lane, key, seen[o.lane+key])
		row, ok := left[id]
		if !ok || row["group"] != labelKey("suite-v1", o.suite) || row["seconds"] != o.seconds || row["result"] != o.result {
			return fmt.Errorf("%s %q is exported as %v", o.lane, o.name, row)
		}
		delete(left, id)
	}
	if len(left) > 0 {
		return fmt.Errorf("%d rows are of no reported case", len(left))
	}
	return nil
}

// checkExport exports run and accounts for every case of lanes' reports, and
// for nothing else.
func (w *replayed) checkExport(t *testing.T, run string, lanes []replayLane, n int) (header map[string]any, out string) {
	t.Helper()
	code, out, note := w.export(t, run)
	header, rows, err := readExport(out)
	if code != 0 || err != nil {
		t.Fatalf("exit %d, %v: %s", code, err, note)
	}
	t.Logf("export: %d bytes; %s", len(out), strings.TrimSpace(note))
	var want []observed
	for _, l := range lanes {
		want = append(want, labelled(t, w.root, l.name)...)
	}
	if len(want) != n || len(header["lanes"].([]any)) != len(lanes) {
		t.Fatalf("%d cases reported, want %d; lanes %v", len(want), n, header["lanes"])
	}
	if err = attribute(want, rows); err != nil {
		t.Error(err)
	}
	kinds := map[string]int{}
	for _, row := range rows {
		kinds[fmt.Sprint(row["result"])]++
		if row["seconds"] == nil {
			kinds["untimed"]++
		}
		if row["ordinal"] != 1.0 {
			kinds["repeated"]++
		}
	}
	if len(kinds) != 5 {
		t.Errorf("the reports lack a kind of case: %v", kinds)
	}
	if header["run"] != run || header["task"] != w.task || header["attempt"] != w.attempt || header["repo"] != w.repo || header["result"] != "fail" {
		t.Errorf("header %v", header)
	}
	if strings.Contains(out, "SENTINEL") || strings.Contains(out, "example") {
		t.Error("the export holds reported text")
	}
	return header, out
}

// A gate of seven JUnit lanes, captured by the real helper and command, is
// exported case by case, repeated and tiny ones included, though its record
// folds them. A smaller gate after it in the same worktree exports its own
// scope alone, and one that writes no marker sends nothing more than before.
func TestAReplayedGateExportsEveryCase(t *testing.T) {
	t.Parallel()
	n := replayCases
	if set, err := strconv.Atoi(os.Getenv(replayCasesVar)); err == nil {
		n = set
	}
	w := newReplayed(t)
	files, marker := replayReports(replayLanes, n)
	lanes := "- PASS lint (3s)\n"
	for _, l := range replayLanes {
		lanes += "- FAIL " + l.name + " (8s)\n"
	}
	before := w.databaseSize(t)
	full, printed := w.replay(t, files, lanes, marker)
	t.Logf("the run takes %d KiB of the database", (w.databaseSize(t)-before)>>10)
	if got := w.sent(); got != "gate-submit gate-observations-submit" || strings.Contains(printed, "observations") {
		t.Errorf("sent %s, printed %s", got, printed)
	}
	header, first := w.checkExport(t, full, replayLanes, n)
	if got := fmt.Sprint(header["limits"]); got != "[map[lane:lint limit:summary-only]]" {
		t.Errorf("limits %s", got)
	}
	rec := w.record(t, full)
	if len(rec.Tests) == 0 || len(rec.Tests) >= n {
		t.Errorf("the record has %d tests of %d cases, so nothing was folded", len(rec.Tests), n)
	}
	t.Logf("%d cases in %d files; the record keeps %d tests", n, len(files)-3, len(rec.Tests))

	impacted := []replayLane{{"impacted-api", 40, 90, true}, {"impacted-web", 1, 10, false}}
	files, marker = replayReports(impacted, 120)
	part, _ := w.replay(t, files, "- FAIL impacted-api (2s)\n- PASS impacted-web (1s)\n", marker)
	w.checkExport(t, part, impacted, 120)

	bare, _ := w.replay(t, files, "- FAIL impacted-api (2s)\n- PASS impacted-web (1s)\n", "")
	if got := w.sent(); got != "gate-submit" {
		t.Errorf("without a marker sent %s", got)
	}
	if code, out, note := w.export(t, bare); code != 1 || out != "" || !strings.Contains(note, "observations-unavailable: ") {
		t.Errorf("without a marker: exit %d, %q, %q", code, out, note)
	}
	if code, again, _ := w.export(t, full); code != 0 || again != first {
		t.Error("the first run's export changed")
	}
}

// A project that knows nothing of observations keeps its record, levels and
// coverage, its gate's exit code and one request a run.
func TestLegacyProjectsAreCapturedAsBefore(t *testing.T) {
	t.Parallel()
	report := func(lane, kind, format, path string) string {
		return fmt.Sprintf("[[gate.report]]\nlane = %q\nkind = %q\nformat = %q\npath = %q\n", lane, kind, format, path)
	}
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"go": {map[string]string{"go.mod": "module example.test/m\n",
			"go.json":     `{"Action":"pass","Package":"example.test/m/a","Test":"TestA","Elapsed":1.5}` + "\n" + `{"Action":"fail","Package":"example.test/m/a","Elapsed":4}` + "\n",
			"cover.out":   "mode: set\nexample.test/m/a/a.go:1.1,5.2 4 1\nexample.test/m/a/a.go:6.1,9.2 2 0\n",
			"engine.toml": report("unit", "tests", "go-test-json", "go.json") + report("unit", "coverage", "go-cover", "cover.out")},
			"coverage; a TestA 1.5 pass; total 4/6 statements"},
		"lcov": {map[string]string{"web.xml": `<testsuite name="s"><testcase name="c" time="1"/><testcase name="c" time="2"/></testsuite>`,
			"lcov.info":   "SF:src/a.ts\nLF:10\nLH:7\nend_of_record\n",
			"engine.toml": report("unit", "tests", "junit-xml", "web.xml") + report("unit", "coverage", "lcov", "lcov.info")},
			"coverage; s c 3 pass; total 7/10 lines"},
		"no configuration": {map[string]string{}, "lane"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newReplayed(t)
			run, printed := w.replay(t, c.files, "- FAIL unit (8s)\n", "")
			if got := w.sent(); got != "gate-submit" || strings.Contains(printed, "engine gate record") {
				t.Errorf("sent %s, printed %s", got, printed)
			}
			rec := w.record(t, run)
			got := rec.Lanes[0].Level
			for _, row := range rec.Tests {
				got += fmt.Sprintf("; %s %v %s", row.Name, row.Seconds, row.Result)
			}
			for _, row := range rec.Coverage {
				if row.Scope == gate.ScopeTotal {
					got += fmt.Sprintf("; total %d/%d %s", row.Covered, row.Total, row.Unit)
				}
			}
			if got != c.want || rec.Lanes[0].Result != gate.Fail {
				t.Errorf("recorded %s, want %s", got, c.want)
			}
			if _, err := os.Stat(w.store.ObservationDir()); !os.IsNotExist(err) {
				t.Errorf("an observation cache was made: %v", err)
			}
		})
	}
}

// The checks an outside reader makes catch rows that were lost, repeated,
// garbled or given to another lane, case or result.
func TestAReaderCatchesABadExport(t *testing.T) {
	t.Parallel()
	o := newObserving(t)
	cs := cases(24)
	o.submit(t, "small", cs)
	_, out, _ := o.run(t, "r1", "observations", "small", "--json")
	lines := strings.SplitAfter(out, "\n")
	check := func(text string) error {
		_, rows, err := readExport(text)
		if err != nil {
			return err
		}
		return attribute(cs, rows)
	}
	if err := check(out); err != nil {
		t.Fatal(err)
	}
	var second map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &second); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(l []string) []string{
		"lost":           func(l []string) []string { return slices.Delete(l, 3, 4) },
		"repeated":       func(l []string) []string { return slices.Insert(l, 3, l[2]) },
		"swapped in":     func(l []string) []string { l[1] = l[2]; return l },
		"garbled":        func(l []string) []string { l[1] = l[1][:20] + "\n"; return l },
		"another lane":   func(l []string) []string { l[1] = strings.Replace(l[1], `"api"`, `"web"`, 1); return l },
		"another case":   func(l []string) []string { l[1] = strings.Replace(l[1], `"case":"`, `"case":"0`, 1); return l },
		"another group":  func(l []string) []string { l[1] = strings.Replace(l[1], `"group":"`, `"group":"0`, 1); return l },
		"another result": func(l []string) []string { l[1] = strings.Replace(l[1], `"pass"`, `"fail"`, 1); return l },
		"another time":   func(l []string) []string { l[2] = strings.Replace(l[2], `"seconds":`, `"seconds":1`, 1); return l },
		"no end":         func(l []string) []string { return l[:len(l)-2] },
	} {
		if bad := strings.Join(edit(slices.Clone(lines)), ""); bad == out || check(bad) == nil {
			t.Errorf("%s: the reader took it (row %v)", name, second)
		}
	}
}
