package checks

import (
	"encoding/json"
	"fmt"
	"strings"
)

// testEvent is one line of `go test -json`.
type testEvent struct {
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

// goTestRun is what one `go test -json` run gives the unit lane: the output a
// person reads, the report engine reads, and how many packages reported a
// result.
type goTestRun struct {
	// text is each package's result line and the full output of every failed
	// test and package. A test that never reports a result (it timed out,
	// panicked or exited) has its output printed with its package's failure,
	// or at the end. Lines that are not JSON, such as build errors, pass
	// through.
	text string
	// report holds the run's pass, fail and skip events of packages and tests,
	// subtests included, each line as go test wrote it: valid go test -json
	// that engine's go-test-json reader takes. Nothing else reaches it, so
	// a build error stays in text.
	report   string
	packages int
}

// parseGoTest reads the combined output of `go test -json`.
func parseGoTest(out string) goTestRun {
	p := goTestParser{buffered: map[string]*strings.Builder{}}
	for _, line := range strings.SplitAfter(out, "\n") {
		p.line(line)
	}
	p.flush("")
	return goTestRun{text: p.text.String(), report: p.report.String(), packages: p.packages}
}

type goTestParser struct {
	text, report strings.Builder
	packages     int
	buffered     map[string]*strings.Builder // output per package or package+test, until its result
	order        []string                    // buffered keys, in order of first output
}

func (p *goTestParser) line(line string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	var e testEvent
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
		if e.Package != "" {
			p.report.WriteString(trimmed + "\n")
		}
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

// result prints what a person needs from a finished test or package, and
// counts the package.
func (p *goTestParser) result(e testEvent, key string) {
	output := p.buffer(key).String()
	delete(p.buffered, key)
	switch {
	case e.Test == "":
		if e.Package != "" {
			p.packages++
		}
		if e.Action == "fail" {
			p.flush(e.Package + " ")
		}
		p.text.WriteString(packageText(e, output))
	case e.Action == "fail":
		p.text.WriteString(output)
	}
}

// packageText is all of a failed package's own output, or a passed or
// skipped package's result line.
func packageText(e testEvent, output string) string {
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
