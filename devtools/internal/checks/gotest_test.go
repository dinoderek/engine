package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/gotest/output.txt is a real `go test -json -coverpkg=./...` run
// of a module whose package a passes a test, fails a subtest and skips a
// test, whose package b's tests do not build, and whose package c has no
// tests; coverage.out is its cover profile. go-test.jsonl is the report the
// unit lane writes from it, which engine's reader is tested against.
func TestParseGoTestOfARealRun(t *testing.T) {
	t.Parallel()
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("testdata", "gotest", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	run := parseGoTest(read("output.txt"))
	if want := read("go-test.jsonl"); run.report != want {
		t.Errorf("report =\n%s\nwant\n%s", run.report, want)
	}
	if run.packages != 3 {
		t.Errorf("packages = %d, want 3", run.packages)
	}
	// Every line is a result event of a named package; the build error is
	// in the text only.
	results := map[string]int{}
	for _, line := range strings.Split(strings.TrimSuffix(run.report, "\n"), "\n") {
		var e testEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Package == "" {
			t.Fatalf("report line %q: %v", line, err)
		}
		results[e.Action]++
	}
	if results["pass"] != 3 || results["fail"] != 4 || results["skip"] != 1 {
		t.Errorf("results = %v", results)
	}
	if strings.Contains(run.report, "expected operand") {
		t.Error("the build error reached the report")
	}
	for _, line := range []string{
		"b/b_test.go:5:31: expected operand, found '}'\n",
		"FAIL\texample.com/m/b [setup failed]\n",
		"    a_test.go:17: detail\n    a_test.go:17: boom\n--- FAIL: TestSub/bad (0.00s)\n",
		"FAIL\texample.com/m/a\t0.057s\n",
		"pass\texample.com/m/c\t0.112s\n",
	} {
		if !strings.Contains(run.text, line) {
			t.Errorf("text lacks %q:\n%s", line, run.text)
		}
	}
	if strings.Contains(run.text, "--- PASS: TestPass") || strings.Contains(run.text, "not here") {
		t.Errorf("a passing or skipped test's output was printed:\n%s", run.text)
	}
}

const goTestOutput = `{"Action":"start","Package":"m/a"}
{"Action":"run","Package":"m/a","Test":"TestOK"}
{"Action":"output","Package":"m/a","Test":"TestOK","Output":"=== RUN   TestOK\n"}
{"Action":"pass","Package":"m/a","Test":"TestOK","Elapsed":0.25}
{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t0.30s\n"}
{"Action":"pass","Package":"m/a","Elapsed":0.3}
{"Action":"output","Package":"m/c","Output":"?   \tm/c\t[no test files]\n"}
{"Action":"skip","Package":"m/c","Elapsed":0}
{"Action":"fail","Package":"m/e","Elapsed":0}
{"Action":"pass","Elapsed":0}
# m/g
g.go:1: plain build error
{"Action":"pass","Package":"m/h",
`

// Plain lines, such as a build error go writes outside JSON, and a torn
// event reach the text and never the report.
func TestParseGoTestKeepsPlainLinesOutOfTheReport(t *testing.T) {
	t.Parallel()
	run := parseGoTest(goTestOutput)
	wantReport := `{"Action":"pass","Package":"m/a","Test":"TestOK","Elapsed":0.25}` + "\n" +
		`{"Action":"pass","Package":"m/a","Elapsed":0.3}` + "\n" +
		`{"Action":"skip","Package":"m/c","Elapsed":0}` + "\n" +
		`{"Action":"fail","Package":"m/e","Elapsed":0}` + "\n"
	if run.report != wantReport {
		t.Errorf("report =\n%s\nwant\n%s", run.report, wantReport)
	}
	wantText := "ok  \tm/a\t0.30s\n" +
		"?   \tm/c\t[no test files]\n" +
		"FAIL\tm/e\n" +
		"pass\t\t0.000s\n" +
		"# m/g\ng.go:1: plain build error\n" +
		`{"Action":"pass","Package":"m/h",` + "\n"
	if run.text != wantText {
		t.Errorf("text =\n%s\nwant\n%s", run.text, wantText)
	}
	if run.packages != 3 {
		t.Errorf("packages = %d, want 3", run.packages)
	}
}

// A test that times out, panics or exits gets output but no result of its
// own: its output must still reach the person reading the lane.
func TestParseGoTestKeepsOutputOfTestsWithoutAResult(t *testing.T) {
	t.Parallel()
	out := `{"Action":"run","Package":"m/h","Test":"TestHang"}
{"Action":"output","Package":"m/h","Test":"TestHang","Output":"=== RUN   TestHang\n"}
{"Action":"output","Package":"m/h","Test":"TestHang","Output":"panic: test timed out after 1s\n"}
{"Action":"output","Package":"m/i","Test":"TestExit","Output":"    i_test.go:3: bye\n"}
{"Action":"output","Package":"m/h","Output":"FAIL\tm/h\t1.16s\n"}
{"Action":"fail","Package":"m/h","Elapsed":1.16}
`
	run := parseGoTest(out)
	want := "=== RUN   TestHang\npanic: test timed out after 1s\nFAIL\tm/h\t1.16s\n" +
		"    i_test.go:3: bye\n" // never resolved: printed at the end
	if run.text != want {
		t.Errorf("text =\n%s\nwant\n%s", run.text, want)
	}
	if run.report != `{"Action":"fail","Package":"m/h","Elapsed":1.16}`+"\n" {
		t.Errorf("report = %q", run.report)
	}
}
