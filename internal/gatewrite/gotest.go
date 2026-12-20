package gatewrite

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/gate"
)

// rows are the rows one report gives its lane.
type rows struct {
	packages []gate.Package
	tests    []gate.Test
	coverage []gate.Coverage
}

func (r rows) empty() bool { return len(r.packages)+len(r.tests)+len(r.coverage) == 0 }

// errEmpty is a report that is valid but gives no row.
var errEmpty = errors.New("empty report")

// testEvent is the part of a go test -json event the reader uses.
type testEvent struct {
	Action  string   `json:"Action"`
	Package string   `json:"Package"`
	Test    string   `json:"Test"`
	Elapsed *float64 `json:"Elapsed"`
}

// timed is a package's or test's merged result and seconds.
type timed struct {
	seconds float64
	result  string
}

// readGoTestJSON reads go test -json events: a package row per package and
// a test row per test or subtest, named "<package> <Test/sub>". A passing
// test with no elapsed time gets no row. A package or test reported more
// than once has its seconds added and its worst result. trim shortens
// import paths.
func readGoTestJSON(in io.Reader, lane string, trim func(string) string) (rows, error) {
	pkgs, tests := map[string]timed{}, map[string]timed{}
	br := bufio.NewReader(in)
	for n := 1; ; n++ {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var ev testEvent
			if jerr := json.Unmarshal(line, &ev); jerr != nil {
				return rows{}, fmt.Errorf("line %d: not a go test -json event", n)
			}
			addEvent(pkgs, tests, ev, trim)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rows{}, err
		}
	}
	var out rows
	for _, name := range sortedKeys(pkgs) {
		out.packages = append(out.packages, gate.Package{Lane: lane, Name: name, Seconds: pkgs[name].seconds, Result: pkgs[name].result})
	}
	for _, name := range sortedKeys(tests) {
		out.tests = append(out.tests, gate.Test{Lane: lane, Name: name, Seconds: tests[name].seconds, Result: tests[name].result})
	}
	if out.empty() {
		return rows{}, errEmpty
	}
	return out, nil
}

// addEvent folds one event's outcome into the package or test it names.
func addEvent(pkgs, tests map[string]timed, ev testEvent, trim func(string) string) {
	result, ok := map[string]string{"pass": gate.Pass, "fail": gate.Fail, "skip": gate.Skip}[ev.Action]
	if !ok || ev.Package == "" {
		return
	}
	var secs float64
	if ev.Elapsed != nil {
		secs = *ev.Elapsed
	}
	name, into := trim(ev.Package), pkgs
	if ev.Test != "" {
		if result == gate.Pass && secs == 0 {
			return
		}
		name, into = name+" "+ev.Test, tests
	}
	t, seen := into[name]
	if !seen || worse(result, t.result) {
		t.result = result
	}
	t.seconds += secs
	into[name] = t
}

// worse reports whether result a outranks b: fail, then pass, then skip.
func worse(a, b string) bool {
	rank := map[string]int{gate.Skip: 0, gate.Pass: 1, gate.Fail: 2}
	return rank[a] > rank[b]
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// trimmer shortens an import path or file path under module to the part
// below it; the module itself is ".". With no module it changes nothing.
func trimmer(module string) func(string) string {
	return func(s string) string {
		if module == "" {
			return s
		}
		if s == module {
			return "."
		}
		if rest, ok := strings.CutPrefix(s, module+"/"); ok {
			return rest
		}
		return s
	}
}
