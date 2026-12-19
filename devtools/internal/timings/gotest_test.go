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
		{Kind: KindTest, Name: "m/b TestSkipped", Result: "skip"},
		{Kind: KindPackage, Name: "m/a", Seconds: 0.3, Result: "pass"},
		{Kind: KindPackage, Name: "m/b", Seconds: 1.6, Result: "fail"},
		{Kind: KindPackage, Name: "m/c", Result: "skip"},
		{Kind: KindPackage, Name: "m/d", Seconds: 0.1, Result: "pass"},
		{Kind: KindPackage, Name: "m/e", Result: "fail"},
	}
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
