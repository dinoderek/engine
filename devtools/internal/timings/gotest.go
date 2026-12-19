package timings

import (
	"encoding/json"
	"fmt"
	"strings"
)

// event is one line of `go test -json`.
type event struct {
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

// ParseGoTest reads the combined output of `go test -json` and returns a row
// per package and per test (without run id or time), and the output a person
// reads: each package's result line, and the full output of every failed test
// and package. A test that never reports a result (it timed out, panicked or
// exited) has its output printed with its package's failure, or at the end.
// Lines that are not JSON, such as build errors, pass through.
func ParseGoTest(out string) ([]Row, string) {
	p := goTestParser{buffered: map[string]*strings.Builder{}}
	for _, line := range strings.SplitAfter(out, "\n") {
		p.line(line)
	}
	p.flush("")
	return p.rows, p.text.String()
}

type goTestParser struct {
	rows     []Row
	text     strings.Builder
	buffered map[string]*strings.Builder // output per package or package+test, until its result
	order    []string                    // buffered keys, in order of first output
}

func (p *goTestParser) line(line string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	var e event
	if !strings.HasPrefix(trimmed, "{") || json.Unmarshal([]byte(trimmed), &e) != nil || e.Action == "" {
		p.text.WriteString(trimmed + "\n")
		return
	}
	key := e.Package + " " + e.Test
	switch e.Action {
	case "output":
		p.buffer(key).WriteString(e.Output)
	case "build-output":
		p.text.WriteString(e.Output)
	case "pass", "fail", "skip":
		p.result(e, key)
	}
}

func (p *goTestParser) buffer(key string) *strings.Builder {
	b := p.buffered[key]
	if b == nil {
		b = &strings.Builder{}
		p.buffered[key] = b
		p.order = append(p.order, key)
	}
	return b
}

// flush prints, in order, the output still buffered for keys starting with
// prefix: tests that ended without a result.
func (p *goTestParser) flush(prefix string) {
	for _, k := range p.order {
		if b, ok := p.buffered[k]; ok && strings.HasPrefix(k, prefix) {
			p.text.WriteString(b.String())
			delete(p.buffered, k)
		}
	}
}

// result records a finished test or package and prints what a person needs
// from it.
func (p *goTestParser) result(e event, key string) {
	output := p.buffer(key).String()
	delete(p.buffered, key)
	row := Row{Kind: KindTest, Name: key, Seconds: e.Elapsed, Result: e.Action}
	if e.Test == "" {
		row.Kind, row.Name = KindPackage, e.Package
		if e.Action == "fail" {
			p.flush(e.Package + " ")
		}
		p.text.WriteString(packageText(e, output))
	} else if e.Action == "fail" {
		p.text.WriteString(output)
	}
	// A test under the JSON's 10 ms resolution that did not fail is noise:
	// most tests are, and keeping them would multiply the history's size.
	if e.Package != "" && (row.Kind == KindPackage || e.Elapsed > 0 || e.Action == "fail") {
		p.rows = append(p.rows, row)
	}
}

// packageText is all of a failed package's own output, or a passed or
// skipped package's result line.
func packageText(e event, output string) string {
	if e.Action == "fail" {
		if output == "" {
			return fmt.Sprintf("FAIL\t%s\n", e.Package)
		}
		return output
	}
	for _, l := range strings.Split(output, "\n") {
		if strings.HasPrefix(l, "ok ") || strings.HasPrefix(l, "?") {
			return l + "\n"
		}
	}
	return fmt.Sprintf("%s\t%s\t%.3fs\n", e.Action, e.Package, e.Elapsed)
}
