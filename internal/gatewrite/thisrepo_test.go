package gatewrite

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// thisRepo reads a file of this repository, by path from its root.
func thisRepo(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// This repository's engine.toml declares the unit lane's two reports, with
// engine's default rules.
func TestThisRepositoryDeclaresItsUnitReports(t *testing.T) {
	t.Parallel()
	cfg, problems := ParseConfig(thisRepo(t, ConfigFile))
	want := []Report{
		{Lane: "unit", Kind: KindTests, Format: FormatGoTestJSON, Path: ".test-ai-results/go-test.jsonl"},
		{Lane: "unit", Kind: KindCoverage, Format: FormatGoCover, Path: ".test-ai-results/coverage.out"},
	}
	if len(problems) != 0 || !reflect.DeepEqual(cfg.Reports, want) || !reflect.DeepEqual(cfg.Rules, gate.Rules{}) {
		t.Errorf("engine.toml = %+v, problems %v", cfg, problems)
	}
}

// The reports this repository's unit lane writes from a real go test run
// (its fixtures, in devtools/internal/checks/testdata/gotest) build a record
// at level coverage, with every package, test, subtest and statement.
func TestThisRepositoryUnitReportsBuild(t *testing.T) {
	t.Parallel()
	fixtures := "devtools/internal/checks/testdata/gotest/"
	root := worktree(t, map[string]string{
		"go.mod":                          "module example.com/m\n\ngo 1.27\n",
		ConfigFile:                        thisRepo(t, ConfigFile),
		".test-ai-results/summary.md":     summaryText,
		".test-ai-results/go-test.jsonl":  thisRepo(t, fixtures+"go-test.jsonl"),
		".test-ai-results/coverage.out":   thisRepo(t, fixtures+"coverage.out"),
		".test-ai-results/unrelated.json": "{}",
	})
	if in := Inspect(root); len(in.Problems) != 0 || len(in.Read) != 2 {
		t.Errorf("engine gate check finds %+v", in)
	}
	built, err := Build(root, facts())
	if err != nil {
		t.Fatal(err)
	}
	rec := built.Record
	if len(built.Problems) != 0 || len(rec.Run.Unread) != 0 {
		t.Errorf("problems %v, unread %v", built.Problems, rec.Run.Unread)
	}
	for _, l := range rec.Lanes {
		if l.Name == "unit" && l.Level != gate.LevelCoverage {
			t.Errorf("unit lane at level %q", l.Level)
		}
	}
	wantPackages := []gate.Package{
		{Lane: "unit", Name: "a", Seconds: 0.057, Result: gate.Fail},
		{Lane: "unit", Name: "b", Result: gate.Fail},
		{Lane: "unit", Name: "c", Seconds: 0.112, Result: gate.Pass},
	}
	wantTests := []gate.Test{
		{Lane: "unit", Name: "a TestPass", Seconds: 0.03, Result: gate.Pass},
		{Lane: "unit", Name: "a TestSkip", Result: gate.Skip},
		{Lane: "unit", Name: "a TestSub", Seconds: 0.02, Result: gate.Fail},
		{Lane: "unit", Name: "a TestSub/bad", Result: gate.Fail},
		{Lane: "unit", Name: "a TestSub/ok", Seconds: 0.02, Result: gate.Pass},
	}
	if !reflect.DeepEqual(rec.Packages, wantPackages) || !reflect.DeepEqual(rec.Tests, wantTests) {
		t.Errorf("packages %+v\ntests %+v", rec.Packages, rec.Tests)
	}
	// a.go's 3 statements, 2 run; c.go's 1, repeated by a second test
	// binary and never run.
	var total *gate.Coverage
	for i, c := range rec.Coverage {
		if c.Scope == gate.ScopeTotal {
			total = &rec.Coverage[i]
		}
	}
	if total == nil || total.Unit != gate.UnitStatements || total.Covered != 2 || total.Total != 4 {
		t.Errorf("total coverage %+v in %+v", total, rec.Coverage)
	}
}
