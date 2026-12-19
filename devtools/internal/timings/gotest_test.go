package timings

import (
	"strings"
	"testing"
)

const goTestOutput = `{"Action":"start","Package":"m/a"}
{"Action":"run","Package":"m/a","Test":"TestOK"}
{"Action":"output","Package":"m/a","Test":"TestOK","Output":"=== RUN   TestOK\n"}
{"Action":"pass","Package":"m/a","Test":"TestOK","Elapsed":0.25}
{"Action":"run","Package":"m/b","Test":"TestBad/sub"}
{"Action":"output","Package":"m/b","Test":"TestBad/sub","Output":"    b_test.go:9: boom\n"}
{"Action":"fail","Package":"m/b","Test":"TestBad/sub","Elapsed":1.5}
{"Action":"skip","Package":"m/b","Test":"TestSkipped","Elapsed":0}
{"Action":"output","Package":"m/a","Output":"PASS\n"}
{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t0.30s\n"}
{"Action":"pass","Package":"m/a","Elapsed":0.3}
{"Action":"output","Package":"m/b","Output":"FAIL\n"}
{"Action":"output","Package":"m/b","Output":"FAIL\tm/b\t1.60s\n"}
{"Action":"fail","Package":"m/b","Elapsed":1.6}
{"Action":"output","Package":"m/c","Output":"?   \tm/c\t[no test files]\n"}
{"Action":"skip","Package":"m/c","Elapsed":0}
{"Action":"pass","Package":"m/d","Elapsed":0.1}
{"Action":"fail","Package":"m/e","Elapsed":0}
{"ImportPath":"m/f","Action":"build-output","Output":"f.go:1: syntax error\n"}
# m/g
not json at all
`

func TestParseGoTest(t *testing.T) {
	rows, text := ParseGoTest(goTestOutput)
	want := []Row{
		{Kind: KindTest, Name: "m/a TestOK", Seconds: 0.25, Result: "pass"},
		{Kind: KindTest, Name: "m/b TestBad/sub", Seconds: 1.5, Result: "fail"},
		{Kind: KindPackage, Name: "m/a", Seconds: 0.3, Result: "pass"},
		{Kind: KindPackage, Name: "m/b", Seconds: 1.6, Result: "fail"},
		{Kind: KindPackage, Name: "m/c", Result: "skip"},
		{Kind: KindPackage, Name: "m/d", Seconds: 0.1, Result: "pass"},
		{Kind: KindPackage, Name: "m/e", Result: "fail"},
	}
	// TestSkipped took no measurable time and did not fail: it has no row.
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i := range want {
		if rows[i].Kind != want[i].Kind || rows[i].Name != want[i].Name || rows[i].Seconds != want[i].Seconds || rows[i].Result != want[i].Result {
			t.Errorf("row %d = %+v, want %+v", i, rows[i], want[i])
		}
	}
	wantText := "    b_test.go:9: boom\n" +
		"ok  \tm/a\t0.30s\n" +
		"FAIL\nFAIL\tm/b\t1.60s\n" +
		"?   \tm/c\t[no test files]\n" +
		"pass\tm/d\t0.100s\n" +
		"FAIL\tm/e\n" +
		"f.go:1: syntax error\n" +
		"# m/g\nnot json at all\n"
	if text != wantText {
		t.Errorf("text =\n%s\nwant\n%s", text, wantText)
	}
	if strings.Contains(text, "=== RUN") {
		t.Error("a passing test's output was printed")
	}
}

// A test that times out, panics or exits gets output but no result of its
// own: its output must still reach the person reading the lane.
func TestParseGoTestKeepsOutputOfTestsWithoutAResult(t *testing.T) {
	out := `{"Action":"run","Package":"m/h","Test":"TestHang"}
{"Action":"output","Package":"m/h","Test":"TestHang","Output":"=== RUN   TestHang\n"}
{"Action":"output","Package":"m/h","Test":"TestHang","Output":"panic: test timed out after 1s\n"}
{"Action":"output","Package":"m/i","Test":"TestExit","Output":"    i_test.go:3: bye\n"}
{"Action":"output","Package":"m/h","Output":"FAIL\tm/h\t1.16s\n"}
{"Action":"fail","Package":"m/h","Elapsed":1.16}
`
	_, text := ParseGoTest(out)
	want := "=== RUN   TestHang\npanic: test timed out after 1s\nFAIL\tm/h\t1.16s\n" +
		"    i_test.go:3: bye\n" // never resolved: printed at the end
	if text != want {
		t.Errorf("text =\n%s\nwant\n%s", text, want)
	}
}
