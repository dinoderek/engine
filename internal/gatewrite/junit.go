package gatewrite

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/gate"
)

// suite is one open testsuite while a JUnit XML report is read: its name,
// the seconds its time attribute gives (or its cases' sum without one),
// and its worst result so far. reported is its name as the report has it,
// and key that name's key when the report is observed.
type suite struct {
	name     string
	seconds  float64
	timed    bool
	result   string
	reported string
	key      gate.ObservationKey
}

// junitCase is the part of a testcase element the reader uses.
type junitCase struct {
	Name    string    `xml:"name,attr"`
	Class   string    `xml:"classname,attr"`
	Time    string    `xml:"time,attr"`
	Failure *struct{} `xml:"failure"`
	Error   *struct{} `xml:"error"`
	Skipped *struct{} `xml:"skipped"`
}

// junitReader folds a JUnit XML stream into package and test rows.
type junitReader struct {
	d      *xml.Decoder
	open   []*suite
	pkgs   map[string]timed
	tests  map[string]timed
	inRoot bool
	watch  *reportObserver
}

// readJUnitXML reads JUnit XML as Jest, Vitest, pytest, Gradle and their
// kin write it: a package row per testsuite, named by the suite, and a test
// row per testcase, named "<suite> <case>". A case with a failure or error
// child fails, one with a skipped child is skipped, and any other passes.
// testsuites wrappers, nested suites and several files one after another
// are read. A suite or case seen more than once is one row, with its
// seconds added and its worst result. Suite names are kept as written.
func readJUnitXML(in io.Reader, lane string, _ func(string) string) (rows, error) {
	return readJUnit(in, lane, nil)
}

// readJUnit is readJUnitXML with watch, unless nil, shown each element as
// it is read.
func readJUnit(in io.Reader, lane string, watch *reportObserver) (rows, error) {
	jr := &junitReader{d: xml.NewDecoder(in), pkgs: map[string]timed{}, tests: map[string]timed{}, watch: watch}
	for {
		from := jr.d.InputOffset()
		tok, err := jr.d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rows{}, fmt.Errorf("not JUnit XML: %w", err)
		}
		if err := jr.token(tok, from); err != nil {
			return rows{}, jr.at(err)
		}
	}
	if len(jr.open) > 0 {
		return rows{}, errors.New("not JUnit XML: a testsuite is not closed")
	}
	watch.done()
	var out rows
	for _, name := range sortedKeys(jr.pkgs) {
		out.packages = append(out.packages, gate.Package{Lane: lane, Name: name, Seconds: jr.pkgs[name].seconds, Result: jr.pkgs[name].result})
	}
	for _, name := range sortedKeys(jr.tests) {
		out.tests = append(out.tests, gate.Test{Lane: lane, Name: name, Seconds: jr.tests[name].seconds, Result: jr.tests[name].result})
	}
	if out.empty() {
		return rows{}, errEmpty
	}
	return out, nil
}

// at names the line the decoder has reached, which a syntax error names
// already.
func (jr *junitReader) at(err error) error {
	var syntax *xml.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Errorf("not JUnit XML: %w", err)
	}
	line, _ := jr.d.InputPos()
	return fmt.Errorf("line %d: %w", line, err)
}

// token reads tok, which starts at the input offset from.
func (jr *junitReader) token(tok xml.Token, from int64) error {
	switch t := tok.(type) {
	case xml.StartElement:
		return jr.start(t, from)
	case xml.EndElement:
		// Only the ends of the suites start opened get here.
		jr.watch.close(jr.d.InputOffset())
		if t.Name.Local == "testsuite" {
			jr.end()
		}
		if len(jr.open) == 0 && t.Name.Local == "testsuites" {
			jr.inRoot = false
		}
	}
	return nil
}

func (jr *junitReader) start(t xml.StartElement, from int64) error {
	switch name := t.Name.Local; {
	case name == "testsuite":
		jr.watch.open(from, jr.d.InputOffset())
		return jr.begin(t)
	case name == "testcase":
		return jr.testcase(t)
	case name == "testsuites" && len(jr.open) == 0:
		jr.watch.open(from, jr.d.InputOffset())
		jr.inRoot = true
	case len(jr.open) > 0 && (name == "failure" || name == "error"):
		// A suite-level failure, such as a file that would not load.
		jr.open[len(jr.open)-1].result = gate.Fail
		jr.watch.suiteFailure()
		return jr.d.Skip()
	case len(jr.open) == 0 && !jr.inRoot:
		return fmt.Errorf("not JUnit XML: <%s> is not testsuites or testsuite", name)
	default:
		return jr.d.Skip()
	}
	return nil
}

// begin opens a testsuite.
func (jr *junitReader) begin(t xml.StartElement) error {
	reported := attr(t, "name")
	s := &suite{name: strings.TrimSpace(reported), result: gate.Skip, reported: reported}
	if s.name == "" {
		return errors.New("a testsuite has no name")
	}
	secs, ok, err := seconds(attr(t, "time"))
	if err != nil {
		return fmt.Errorf("testsuite %q: %w", s.name, err)
	}
	s.seconds, s.timed = secs, ok
	jr.watch.suite(s)
	jr.open = append(jr.open, s)
	return nil
}

// end closes the innermost testsuite: its package row, and its seconds and
// result folded into the suite around it.
func (jr *junitReader) end() {
	if len(jr.open) == 0 {
		return
	}
	s := jr.open[len(jr.open)-1]
	jr.open = jr.open[:len(jr.open)-1]
	fold(jr.pkgs, s.name, s.seconds, s.result)
	if len(jr.open) > 0 {
		jr.open[len(jr.open)-1].add(s.seconds, s.result)
	}
}

// add counts a case or nested suite in s: its seconds when s has no time
// attribute of its own, and its result.
func (s *suite) add(secs float64, result string) {
	if !s.timed {
		s.seconds += secs
	}
	if worse(result, s.result) {
		s.result = result
	}
}

func (jr *junitReader) testcase(t xml.StartElement) error {
	if len(jr.open) == 0 {
		return errors.New("a testcase is outside every testsuite")
	}
	var c junitCase
	if err := jr.d.DecodeElement(&c, &t); err != nil {
		return err
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return errors.New("a testcase has no name")
	}
	secs, ok, err := seconds(c.Time)
	if err != nil {
		return fmt.Errorf("testcase %q: %w", name, err)
	}
	result := gate.Pass
	switch {
	case c.Failure != nil || c.Error != nil:
		result = gate.Fail
	case c.Skipped != nil:
		result = gate.Skip
	}
	s := jr.open[len(jr.open)-1]
	s.add(secs, result)
	jr.watch.testcase(s, c, gate.CaseObservation{Seconds: secs, Timed: ok, Result: result})
	fold(jr.tests, s.name+" "+name, secs, result)
	return nil
}

// fold adds seconds and a result to the row named name.
func fold(into map[string]timed, name string, secs float64, result string) {
	t, seen := into[name]
	if !seen || worse(result, t.result) {
		t.result = result
	}
	t.seconds += secs
	into[name] = t
}

func attr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// seconds parses a time attribute: decimal seconds, with thousands
// separators allowed before a decimal point. A comma with no point, a
// decimal comma or a thousands separator alike, is refused. ok is false
// when it is absent.
func seconds(v string) (secs float64, ok bool, err error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false, nil
	}
	plain := v
	if strings.Contains(v, ".") {
		plain = strings.ReplaceAll(v, ",", "")
	}
	secs, err = strconv.ParseFloat(plain, 64)
	if err != nil || secs < 0 || math.IsNaN(secs) || math.IsInf(secs, 0) {
		return 0, false, fmt.Errorf("time %q is not a number of seconds", v)
	}
	return secs, true, nil
}
