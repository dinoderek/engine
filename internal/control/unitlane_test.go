package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unitLaneProblems says why a unit lane command, as scripts/lanes.tsv holds
// it, would stop timing the store: the race detector turns the timing gate in
// bench_test.go off, and a package list without this package skips it.
// Package patterns are the arguments starting with "./" or the module path;
// none means "./...".
func unitLaneProblems(command []string) []string {
	const module = "github.com/dinoderek/engine"
	var problems, packages []string
	for _, a := range command {
		switch {
		case a == "-race" || strings.HasPrefix(a, "-race="):
			problems = append(problems, "runs under -race, which turns the store's timing gate off")
		case strings.HasPrefix(a, "./"):
			packages = append(packages, a)
		case a == module || strings.HasPrefix(a, module+"/"):
			packages = append(packages, "."+strings.TrimPrefix(a, module))
		}
	}
	if len(packages) == 0 {
		packages = []string{"./..."}
	}
	for _, p := range packages {
		if patternCovers(p, "./internal/control") {
			return problems
		}
	}
	return append(problems, "leaves out ./internal/control, where the store's timing gate runs")
}

// patternCovers reports whether a go package pattern matches pkg: a pattern
// ending in /... matches that directory and everything under it.
func patternCovers(pattern, pkg string) bool {
	if dir, ok := strings.CutSuffix(pattern, "/..."); ok {
		return dir == "." || pkg == dir || strings.HasPrefix(pkg, dir+"/")
	}
	return strings.TrimSuffix(pattern, "/") == pkg
}

func TestUnitLaneProblems(t *testing.T) {
	t.Parallel()
	tests := []struct {
		command string
		want    []string // substrings of the problems, one per problem
	}{
		{"dev check unit -min 80 -coverprofile .test-ai-results/c.out ./...", nil},
		{"dev check unit -min 80", nil},
		{"dev check unit ./internal/...", nil},
		{"dev check unit ./cmd/... ./internal/control/", nil},
		{"dev check unit -race ./...", []string{"runs under -race"}},
		{"go test -race=true ./...", []string{"runs under -race"}},
		{"dev check unit ./internal/cli ./internal/controlrun/...", []string{"leaves out ./internal/control"}},
		{"dev check unit ./internal/controlx", []string{"leaves out ./internal/control"}},
		{"dev check unit github.com/dinoderek/engine/...", nil},
		{"dev check unit github.com/dinoderek/engine/internal/control", nil},
		{"dev check unit github.com/dinoderek/engine/internal/cli", []string{"leaves out ./internal/control"}},
		{"dev check unit -race ./cmd/...", []string{"runs under -race", "leaves out ./internal/control"}},
	}
	for _, tt := range tests {
		got := unitLaneProblems(strings.Fields(tt.command))
		ok := len(got) == len(tt.want)
		for i := 0; ok && i < len(got); i++ {
			ok = strings.Contains(got[i], tt.want[i])
		}
		if !ok {
			t.Errorf("unitLaneProblems(%q) = %q, want %q", tt.command, got, tt.want)
		}
	}
}

// TestUnitLaneTimesTheStore guards the unit lane in scripts/lanes.tsv: it is
// the one gate run that enforces the store's performance targets.
func TestUnitLaneTimesTheStore(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "lanes.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	var command []string
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Split(line, "\t"); len(f) == 4 && f[0] == "unit" {
			command = strings.Fields(f[3])
		}
	}
	if command == nil {
		t.Fatal("scripts/lanes.tsv has no unit lane")
	}
	for _, p := range unitLaneProblems(command) {
		t.Errorf("the unit lane %s", p)
	}
}
