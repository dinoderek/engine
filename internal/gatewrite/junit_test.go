package gatewrite

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

func pkg(name string, secs float64, result string) gate.Package {
	return gate.Package{Lane: "unit", Name: name, Seconds: secs, Result: result}
}

func tst(name string, secs float64, result string) gate.Test {
	return gate.Test{Lane: "unit", Name: name, Seconds: secs, Result: result}
}

func TestReadJUnitXML(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		fixture string
		want    rows
	}{
		{"junit-jest.xml", rows{
			packages: []gate.Package{pkg("Cart", 0.812, gate.Fail), pkg("formatPrice", 0.105, gate.Pass)},
			tests: []gate.Test{tst("Cart Cart adds an item", 0.004, gate.Pass), tst("Cart Cart applies a coupon", 0, gate.Skip),
				tst("Cart Cart totals the prices", 0.31, gate.Fail),
				tst("formatPrice formatPrice pads cents", 0.002, gate.Pass), tst("formatPrice formatPrice rounds half up", 0.001, gate.Pass)},
		}},
		{"junit-vitest.xml", rows{
			packages: []gate.Package{pkg("src/api.test.ts", 0.41, gate.Fail)},
			tests: []gate.Test{tst("src/api.test.ts api > caches", 0.0021, gate.Pass), tst("src/api.test.ts api > fetches a user", 0.12, gate.Pass),
				tst("src/api.test.ts api > retries", 0.2, gate.Fail)},
		}},
		{"junit-pytest.xml", rows{
			packages: []gate.Package{pkg("pytest", 1.502, gate.Fail)},
			tests: []gate.Test{tst("pytest test_bad[a-b]", 0.02, gate.Fail), tst("pytest test_empty", 0.001, gate.Pass),
				tst("pytest test_local", 1.4, gate.Pass), tst("pytest test_remote", 0, gate.Skip)},
		}},
		{"junit-nested.xml", rows{
			// A suite's time attribute wins; without one, its cases' and
			// nested suites' seconds are added. A suite fails with any
			// case, nested suite or suite-level error that fails, and one
			// with nothing run is skipped.
			packages: []gate.Package{pkg("broken", 0, gate.Fail), pkg("empty", 0, gate.Skip), pkg("inner", 1200.5, gate.Pass),
				pkg("outer", 2.5, gate.Fail), pkg("untimed", 0.75, gate.Fail)},
			tests: []gate.Test{tst("inner deep", 1200.5, gate.Pass), tst("outer shallow", 0.1, gate.Pass),
				tst("untimed a", 0.25, gate.Pass), tst("untimed b", 0.5, gate.Fail)},
		}},
	} {
		got, err := readJUnitXML(fixture(t, tt.fixture), "unit", trimmer(""))
		if err != nil {
			t.Errorf("%s: %v", tt.fixture, err)
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: rows\n%+v\nwant\n%+v", tt.fixture, got, tt.want)
		}
	}
}

// Gradle writes a file per test class, read through a wildcard as one
// report.
func TestReadJUnitXMLAFilePerClass(t *testing.T) {
	t.Parallel()
	got, err := readReport("testdata", Report{Lane: "unit", Kind: KindTests, Format: FormatJUnitXML, Path: "gradle/TEST-*.xml"}, trimmer(""))
	if err != nil {
		t.Fatal(err)
	}
	want := rows{
		packages: []gate.Package{pkg("com.example.BarTest", 1.03, gate.Fail), pkg("com.example.FooTest", 0.215, gate.Pass)},
		tests: []gate.Test{tst("com.example.BarTest closesBar()", 0.03, gate.Fail), tst("com.example.BarTest later()", 0, gate.Skip),
			tst("com.example.BarTest opensBar()", 1, gate.Pass),
			tst("com.example.FooTest parsesInput()", 0.2, gate.Pass), tst("com.example.FooTest rejectsBlank()", 0.015, gate.Pass)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows\n%+v\nwant\n%+v", got, want)
	}
}

func TestReadJUnitXMLMergesASuiteSeenTwice(t *testing.T) {
	t.Parallel()
	in := `<testsuite name="s" time="1"><testcase name="c" time="1"/></testsuite>` + "\n" +
		`<testsuite name="s" time="2"><testcase name="c" time="2"><failure/></testcase><testcase name="d"/></testsuite>`
	got, err := readJUnitXML(strings.NewReader(in), "unit", trimmer(""))
	if err != nil {
		t.Fatal(err)
	}
	want := rows{packages: []gate.Package{pkg("s", 3, gate.Fail)}, tests: []gate.Test{tst("s c", 3, gate.Fail), tst("s d", 0, gate.Pass)}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows %+v", got)
	}
}

func TestReadJUnitXMLKeepsSuiteNamesAsWritten(t *testing.T) {
	t.Parallel()
	in := `<testsuite name="/repo/src/a.test.js"><testcase name="works"/></testsuite>`
	got, err := readJUnitXML(strings.NewReader(in), "unit", trimmer("/repo"))
	if err != nil {
		t.Fatal(err)
	}
	if got.packages[0].Name != "/repo/src/a.test.js" || got.tests[0].Name != "/repo/src/a.test.js works" {
		t.Errorf("rows %+v", got)
	}
}

func TestReadJUnitXMLRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ in, want string }{
		"not XML":          {"FAIL x\n", "empty report"},
		"not closed":       {`<testsuite name="s"><testcase name="c">`, "not JUnit XML: XML syntax error on line 1: unexpected EOF"},
		"another root":     {`<?xml version="1.0"?>` + "\n<report><testsuite name=\"s\"/></report>", "line 2: not JUnit XML: <report> is not testsuites or testsuite"},
		"unnamed suite":    {`<testsuites><testsuite><testcase name="c"/></testsuite></testsuites>`, "line 1: a testsuite has no name"},
		"unnamed case":     {`<testsuite name="s"><testcase time="1"/></testsuite>`, "line 1: a testcase has no name"},
		"bad suite time":   {`<testsuite name="s" time="soon"/>`, `line 1: testsuite "s": time "soon" is not a number of seconds`},
		"negative time":    {`<testsuite name="s"><testcase name="c" time="-1"/></testsuite>`, `line 1: testcase "c": time "-1" is not a number of seconds`},
		"infinite time":    {`<testsuite name="s"><testcase name="c" time="Inf"/></testsuite>`, `line 1: testcase "c": time "Inf" is not a number of seconds`},
		"decimal comma":    {`<testsuite name="s"><testcase name="c" time="0,5"/></testsuite>`, `line 1: testcase "c": time "0,5" is not a number of seconds`},
		"case outside":     {`<testsuites><testcase name="c"/></testsuites>`, "line 1: a testcase is outside every testsuite"},
		"no suites":        {`<testsuites name="jest tests" tests="0"></testsuites>`, "empty report"},
		"only a root case": {`<testcase name="c"/>`, "line 1: a testcase is outside every testsuite"},
	} {
		_, err := readJUnitXML(strings.NewReader(tt.in), "unit", trimmer(""))
		if err == nil || err.Error() != tt.want {
			t.Errorf("%s: err %v, want %q", name, err, tt.want)
		}
	}
	if _, err := readJUnitXML(fixture(t, "junit-malformed.xml"), "unit", trimmer("")); err == nil || !strings.Contains(err.Error(), "not JUnit XML: XML syntax error on line 4") {
		t.Errorf("the malformed fixture: %v", err)
	}
	if _, err := readJUnitXML(strings.NewReader(""), "unit", trimmer("")); !errors.Is(err, errEmpty) {
		t.Errorf("an empty file: %v", err)
	}
}
