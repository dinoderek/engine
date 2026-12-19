package gatewrite

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

func fixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// wantTests are the rows testdata/go-test.jsonl gives lane unit, under
// module example.com/m.
func wantTests() rows {
	return rows{
		packages: []gate.Package{
			{Lane: "unit", Name: ".", Result: gate.Skip},
			{Lane: "unit", Name: "a", Seconds: 1.3, Result: gate.Pass},
			{Lane: "unit", Name: "b", Seconds: 0.2, Result: gate.Fail},
		},
		tests: []gate.Test{
			{Lane: "unit", Name: "a TestOne", Seconds: 1.2, Result: gate.Pass},
			{Lane: "unit", Name: "a TestOne/sub", Seconds: 0.5, Result: gate.Pass},
			{Lane: "unit", Name: "a TestSkipped", Result: gate.Skip},
			{Lane: "unit", Name: "b TestBroken", Result: gate.Fail},
		},
	}
}

// wantCoverage are the rows testdata/cover.out gives lane unit, under
// module example.com/m: each block once, covered when any copy ran.
func wantCoverage() rows {
	c := func(scope, name string, covered, total int) gate.Coverage {
		return gate.Coverage{Lane: "unit", Scope: scope, Name: name, Unit: gate.UnitStatements, Covered: covered, Total: total}
	}
	return rows{coverage: []gate.Coverage{
		c(gate.ScopeTotal, "", 6, 11),
		c(gate.ScopePackage, ".", 1, 1), c(gate.ScopePackage, "a", 5, 6), c(gate.ScopePackage, "b", 0, 4),
		c(gate.ScopeFile, "a/a.go", 2, 3), c(gate.ScopeFile, "a/b.go", 3, 3), c(gate.ScopeFile, "b/b.go", 0, 4), c(gate.ScopeFile, "main.go", 1, 1),
	}}
}

func TestReadGoTestJSON(t *testing.T) {
	t.Parallel()
	got, err := readGoTestJSON(fixture(t, "go-test.jsonl"), "unit", trimmer("example.com/m"))
	if err != nil {
		t.Fatal(err)
	}
	if want := wantTests(); !reflect.DeepEqual(got, want) {
		t.Errorf("rows\n%+v\nwant\n%+v", got, want)
	}
}

func TestReadGoTestJSONMergesRepeats(t *testing.T) {
	t.Parallel()
	in := `{"Action":"pass","Package":"p","Elapsed":1}` + "\n" + `{"Action":"fail","Package":"p","Elapsed":2}` + "\n" +
		`{"Action":"skip","Package":"p","Elapsed":0}` + "\n" +
		`{"Action":"fail","Package":"p","Test":"T","Elapsed":1}` + "\n" + `{"Action":"pass","Package":"p","Test":"T","Elapsed":1}`
	got, err := readGoTestJSON(strings.NewReader(in), "unit", trimmer(""))
	if err != nil {
		t.Fatal(err)
	}
	want := rows{packages: []gate.Package{{Lane: "unit", Name: "p", Seconds: 3, Result: gate.Fail}},
		tests: []gate.Test{{Lane: "unit", Name: "p T", Seconds: 2, Result: gate.Fail}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows %+v", got)
	}
}

func TestReadGoTestJSONRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ in, want string }{
		"not JSON":     {`{"Action":"pass","Package":"p","Elapsed":1}` + "\nFAIL p\n", "line 2: not a go test -json event"},
		"empty":        {"", "empty report"},
		"only outputs": {`{"Action":"output","Package":"p","Output":"x"}`, "empty report"},
	} {
		_, err := readGoTestJSON(strings.NewReader(tt.in), "unit", trimmer(""))
		if err == nil || err.Error() != tt.want {
			t.Errorf("%s: err %v, want %q", name, err, tt.want)
		}
	}
}

func TestReadGoCoverMergesBlocks(t *testing.T) {
	t.Parallel()
	got, err := readGoCover(fixture(t, "cover.out"), "unit", trimmer("example.com/m"))
	if err != nil {
		t.Fatal(err)
	}
	if want := wantCoverage(); !reflect.DeepEqual(got, want) {
		t.Errorf("rows\n%+v\nwant\n%+v", got, want)
	}
}

func TestReadGoCoverRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ in, want string }{
		"no mode":        {"m/a.go:1.1,2.1 1 1\n", "line 1: a cover profile starts with its mode line"},
		"short block":    {"mode: set\nm/a.go:1.1,2.1 1\n", "line 2: not a cover profile block"},
		"no position":    {"mode: set\na.go 1 1\n", "line 2: not a cover profile block"},
		"bad count":      {"mode: set\nm/a.go:1.1,2.1 1 x\n", "line 2: not a cover profile block"},
		"negative stmts": {"mode: set\nm/a.go:1.1,2.1 -1 1\n", "line 2: not a cover profile block"},
		"only mode":      {"mode: set\n", "empty report"},
	} {
		_, err := readGoCover(strings.NewReader(tt.in), "unit", trimmer(""))
		if err == nil || err.Error() != tt.want {
			t.Errorf("%s: err %v, want %q", name, err, tt.want)
		}
	}
	if _, err := readGoCover(strings.NewReader("mode: set\n"), "unit", trimmer("")); !errors.Is(err, errEmpty) {
		t.Errorf("an empty profile: %v", err)
	}
}

func TestTrimmer(t *testing.T) {
	t.Parallel()
	trim := trimmer("example.com/m")
	for in, want := range map[string]string{"example.com/m": ".", "example.com/m/a/b.go": "a/b.go", "example.com/mx/a": "example.com/mx/a", "other/x": "other/x"} {
		if got := trim(in); got != want {
			t.Errorf("trim(%q) = %q, want %q", in, got, want)
		}
	}
	if got := trimmer("")("example.com/m/a"); got != "example.com/m/a" {
		t.Errorf("no module trimmed to %q", got)
	}
}
