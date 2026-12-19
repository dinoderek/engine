package checks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/timings"
)

func TestUnit(t *testing.T) {
	var gotArgs string
	output := `{"Action":"pass","Package":"m/a","Test":"TestOK","Elapsed":0.2}` + "\n" +
		`{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t0.30s\n"}` + "\n" +
		`{"Action":"pass","Package":"m/a","Elapsed":0.3}` + "\n"
	var fail error
	e, out := tree(t, nil, func(name string, args []string) (string, error) {
		gotArgs = name + " " + strings.Join(args, " ")
		return output, fail
	})
	expect(t, Run(e, "unit", []string{"-timeout", "5m", "-timings", "t.jsonl"}), 0, out, "ok  \tm/a\t0.30s", "unit: 2 package and test results, none failed")
	if gotArgs != "go test -race -count=1 -json -timeout 5m ./..." {
		t.Errorf("ran %q", gotArgs)
	}
	data, err := os.ReadFile(filepath.Join(e.Root, "t.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := timings.Decode(data, "t.jsonl")
	if err != nil || len(rows) != 2 || rows[0].Name != "m/a TestOK" {
		t.Errorf("timings = %+v, %v", rows, err)
	}

	out.Reset()
	output = `{"Action":"fail","Package":"m/a","Elapsed":0.3}` + "\n"
	fail = errors.New("exit status 1")
	expect(t, Unit(e, []string{"-timings", "missing/dir/t.jsonl"}), 1, out, "FAIL\tm/a", "could not write timings", "unit: exit status 1")
	if strings.Contains(gotArgs, "-timeout") {
		t.Errorf("no -timeout given, ran %q", gotArgs)
	}

	out.Reset()
	expect(t, Unit(e, nil), 2, out, "usage: dev check unit")
	expect(t, Unit(e, []string{"-bogus"}), 2, out)
}
