package gatewrite

import (
	"fmt"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// bigRecord is a valid record of one coverage lane with n tests, test i
// taking i seconds, and n file coverage rows.
func bigRecord(n int) gate.Record {
	rec := gate.Record{
		Run:   gate.Run{Run: "r", Repo: "o/r", Host: "mac", Writer: "w", Lanes: "unit", Started: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC), Result: gate.Pass},
		Lanes: []gate.Lane{{Name: "unit", Result: gate.Pass, Level: gate.LevelCoverage}},
		Coverage: []gate.Coverage{{Lane: "unit", Scope: gate.ScopeTotal, Unit: gate.UnitStatements, Covered: 1, Total: 2},
			{Lane: "unit", Scope: gate.ScopePackage, Name: "p", Unit: gate.UnitStatements, Covered: 1, Total: 2}},
	}
	for i := range n {
		rec.Tests = append(rec.Tests, gate.Test{Lane: "unit", Name: fmt.Sprintf("p Test%04d", i), Seconds: float64(i), Result: gate.Pass})
		rec.Coverage = append(rec.Coverage, gate.Coverage{Lane: "unit", Scope: gate.ScopeFile, Name: fmt.Sprintf("p/f%04d.go", i), Unit: gate.UnitStatements, Covered: 1, Total: 2})
	}
	return rec
}

func size(t *testing.T, rec gate.Record) int {
	t.Helper()
	data, err := gate.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Decode(data); err != nil {
		t.Fatalf("the shrunk record is invalid: %v", err)
	}
	return len(data)
}

// Shrink leaves out the fastest tests first, then file coverage, then
// package coverage, until the record fits; one that fits is unchanged.
func TestShrinkFitsTheLimitFastestTestsFirst(t *testing.T) {
	t.Parallel()
	rec := bigRecord(100)
	full := size(t, rec)
	if got, cut := Shrink(rec, full); cut != 0 || len(got.Tests) != 100 {
		t.Errorf("a record that fits: %d cut", cut)
	}
	got, cut := Shrink(rec, full-1000)
	if n := size(t, got); n > full-1000 || cut == 0 || len(got.Tests) != 100-cut || len(got.Coverage) != len(rec.Coverage) {
		t.Fatalf("shrunk to %d bytes, %d cut, %d tests, %d coverage rows", n, cut, len(got.Tests), len(got.Coverage))
	}
	if got.Tests[0].Name != fmt.Sprintf("p Test%04d", cut) || got.Tests[len(got.Tests)-1].Name != "p Test0099" {
		t.Errorf("kept tests %s..%s, want the slowest in their order", got.Tests[0].Name, got.Tests[len(got.Tests)-1].Name)
	}
	if len(rec.Tests) != 100 || rec.Lanes[0].Level != gate.LevelCoverage {
		t.Error("Shrink changed its argument")
	}
	got, _ = Shrink(rec, size(t, bigRecord(0))-50)
	if len(got.Tests) != 0 || len(got.Coverage) != 1 || got.Coverage[0].Scope != gate.ScopeTotal || got.Lanes[0].Level != gate.LevelCoverage {
		t.Errorf("past every test and file and package row: %d tests, coverage %+v", len(got.Tests), got.Coverage)
	}
	noCov := bigRecord(50)
	noCov.Coverage, noCov.Lanes[0].Level = nil, gate.LevelTests
	got, _ = Shrink(noCov, 10)
	if size(t, got); got.Lanes[0].Level != gate.LevelLane {
		t.Errorf("a lane left with no tests is at level %s, want lane", got.Lanes[0].Level)
	}
}
