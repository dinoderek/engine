package gatewrite

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

func cov(unit, scope, name string, covered, total int) gate.Coverage {
	return gate.Coverage{Lane: "unit", Scope: scope, Name: name, Unit: unit, Covered: covered, Total: total}
}

func TestReadLCOV(t *testing.T) {
	t.Parallel()
	l, b := gate.UnitLines, gate.UnitBranches
	for _, tt := range []struct {
		fixture string
		want    []gate.Coverage
	}{
		{"lcov-lines.info", []gate.Coverage{
			cov(l, gate.ScopeTotal, "", 2, 3),
			cov(l, gate.ScopePackage, ".", 1, 1), cov(l, gate.ScopePackage, "lib", 1, 2),
			cov(l, gate.ScopeFile, "lib/a.py", 1, 2), cov(l, gate.ScopeFile, "main.py", 1, 1),
		}},
		{"lcov-branches.info", []gate.Coverage{
			cov(l, gate.ScopeTotal, "", 4, 5),
			cov(l, gate.ScopePackage, "src", 2, 3), cov(l, gate.ScopePackage, "src/util", 2, 2),
			cov(l, gate.ScopeFile, "src/cart.js", 2, 3), cov(l, gate.ScopeFile, "src/util/fmt.js", 2, 2),
			cov(b, gate.ScopeTotal, "", 1, 2),
			cov(b, gate.ScopePackage, "src", 1, 2), cov(b, gate.ScopePackage, "src/util", 0, 0),
			cov(b, gate.ScopeFile, "src/cart.js", 1, 2), cov(b, gate.ScopeFile, "src/util/fmt.js", 0, 0),
		}},
	} {
		got, err := readLCOV(fixture(t, tt.fixture), "unit", trimmer(""))
		if err != nil {
			t.Errorf("%s: %v", tt.fixture, err)
			continue
		}
		if want := (rows{coverage: tt.want}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: rows\n%+v\nwant\n%+v", tt.fixture, got, want)
		}
	}
}

// Several tracefiles naming the same source file count each of its lines
// and branches once, hit when any of them ran it.
func TestReadLCOVMergesFiles(t *testing.T) {
	t.Parallel()
	got, err := readReport("testdata", Report{Lane: "unit", Kind: KindCoverage, Format: FormatLCOV, Path: "lcov-merge/*.info"}, trimmer(""))
	if err != nil {
		t.Fatal(err)
	}
	l, b := gate.UnitLines, gate.UnitBranches
	want := rows{coverage: []gate.Coverage{
		cov(l, gate.ScopeTotal, "", 2, 4), cov(l, gate.ScopePackage, "src", 2, 4),
		cov(l, gate.ScopeFile, "src/cart.js", 2, 3), cov(l, gate.ScopeFile, "src/only-a.js", 0, 1),
		cov(b, gate.ScopeTotal, "", 2, 2), cov(b, gate.ScopePackage, "src", 2, 2), cov(b, gate.ScopeFile, "src/cart.js", 2, 2),
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows\n%+v\nwant\n%+v", got, want)
	}
}

// A record without totals is counted from the lines and branches it lists.
func TestReadLCOVCountsListedCoverageWithoutTotals(t *testing.T) {
	t.Parallel()
	report := "SF:./a.js\nDA:1,0\nDA:2,5,abc\n" +
		"BRDA:2,0,0,-\nBRDA:2,0,1,-9\nBRDA:2,0,2,0\nBRDA:2,0,3,2\nend_of_record\n"
	got, err := readLCOV(strings.NewReader(report), "unit", trimmer(""))
	if err != nil {
		t.Fatal(err)
	}
	want := rows{coverage: []gate.Coverage{
		cov(gate.UnitLines, gate.ScopeTotal, "", 1, 2), cov(gate.UnitLines, gate.ScopePackage, ".", 1, 2), cov(gate.UnitLines, gate.ScopeFile, "a.js", 1, 2),
		cov(gate.UnitBranches, gate.ScopeTotal, "", 1, 4), cov(gate.UnitBranches, gate.ScopePackage, ".", 1, 4), cov(gate.UnitBranches, gate.ScopeFile, "a.js", 1, 4),
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows\n%+v\nwant\n%+v", got, want)
	}
}

func TestReadLCOVRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ in, want string }{
		"not lcov":         {"FAIL x\n", "line 1: not an lcov line"},
		"stray end":        {"end_of_record\n", "line 1: end_of_record outside a record"},
		"key outside":      {"DA:1,1\n", "line 1: DA outside a record"},
		"SF twice":         {"SF:a.js\nSF:b.js\n", "line 2: SF before the record of a.js ends"},
		"no SF path":       {"SF: \n", "line 1: SF names no file"},
		"unended":          {"SF:a.js\nDA:1,1\n", "the record of a.js has no end_of_record"},
		"bad DA":           {"SF:a.js\nDA:1\nend_of_record\n", "line 2: DA is not <line>,<count>"},
		"negative DA":      {"SF:a.js\nDA:1,-1\nend_of_record\n", "line 2: DA is not <line>,<count>"},
		"bad BRDA":         {"SF:a.js\nBRDA:1,0,0\nend_of_record\n", "line 2: BRDA is not <line>,<block>,<branch>,<taken>"},
		"bad BRDA count":   {"SF:a.js\nBRDA:1,0,0,-9x\nend_of_record\n", "line 2: BRDA is not <line>,<block>,<branch>,<taken>"},
		"bad count":        {"SF:a.js\nLF:many\nend_of_record\n", "line 2: LF is not a count"},
		"more hit":         {"SF:a.js\nLF:1\nLH:2\nend_of_record\n", "line 4: the record of a.js hits more lines than it found: LH 2, LF 1"},
		"more branch hits": {"SF:a.js\nBRF:1\nBRH:2\nend_of_record\n", "line 4: the record of a.js hits more branches than it found: BRH 2, BRF 1"},
		"no records":       {"TN:unit\n", "empty report"},
		"no counts":        {"SF:a.js\nFNF:0\nend_of_record\n", "empty report"},
	} {
		_, err := readLCOV(strings.NewReader(tt.in), "unit", trimmer(""))
		if err == nil || err.Error() != tt.want {
			t.Errorf("%s: err %v, want %q", name, err, tt.want)
		}
	}
	if _, err := readLCOV(fixture(t, "lcov-malformed.info"), "unit", trimmer("")); err == nil || err.Error() != "line 4: DA is not <line>,<count>" {
		t.Errorf("the malformed fixture: %v", err)
	}
	if _, err := readLCOV(strings.NewReader(""), "unit", trimmer("")); !errors.Is(err, errEmpty) {
		t.Errorf("an empty file: %v", err)
	}
}
