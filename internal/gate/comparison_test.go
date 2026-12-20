package gate

import (
	"math"
	"testing"
)

func TestObservedChange(t *testing.T) {
	t.Parallel()
	sample := func(n, d int, unit string, names ...string) Observation {
		r := Record{Lanes: []Lane{{Name: "u", Result: Pass}}, Coverage: []Coverage{{Lane: "u", Scope: ScopeTotal, Unit: unit, Covered: n, Total: d}}}
		for _, name := range names {
			r.Packages = append(r.Packages, Package{Lane: "u", Name: name})
		}
		return Observations(Run{Result: Pass}, &r)[0]
	}
	task := sample(1, 3, UnitLines, "a", "b")
	for _, tc := range []struct {
		base Observation
		gap  string
		want float64
	}{
		{sample(2, 3, UnitLines, "b", "a", "b"), "", -100.0 / 3},
		{sample(1, 6, UnitLines, "a", "b"), "", 100.0 / 6},
		{sample(0, 0, UnitLines, "a", "b"), ZeroTotal, 0},
		{sample(1, 3, UnitStatements, "a", "b"), MixedUnits, 0},
		{sample(1, 3, UnitLines), UnknownScope, 0},
		{sample(1, 3, UnitLines, "a", "c"), DifferentScope, 0},
	} {
		d, gap := task.Change(tc.base)
		if gap != tc.gap || (d == nil) != (gap != "") || d != nil && math.Abs(*d-tc.want) > 1e-10 {
			t.Errorf("change against %+v = %v %s", tc.base, d, gap)
		}
	}
}
