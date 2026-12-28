package affected

import (
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// The race lane runs on the packages the selection narrowed its lanes to, or
// on every package when they run on every package.
func TestAddRace(t *testing.T) {
	t.Parallel()
	s := Select(parsed(t), []string{"a/a.go"}, graph, nil).AddRace(parsed(t))
	if got := command(s, Race); got != "go test -race ./a ./b ./c ./d" {
		t.Errorf("race runs %q", got)
	}
	if got := names(s); got != "format,vet,unit,file-length,docs-check,race" {
		t.Errorf("lanes %s", got)
	}
	if want := "docs-check, race; packages, 4 of 6: ./a ./b ./c ./d"; !strings.HasSuffix(s.Describe(), want) {
		t.Errorf("describe lacks %q: %s", want, s.Describe())
	}
	all := Everything(parsed(t), "go.mod changed").AddRace(parsed(t))
	if got := command(all, Race); got != "go test -race ./..." {
		t.Errorf("race on everything runs %q", got)
	}
	for _, files := range [][]string{nil, {"README.md"}} {
		if got := Select(parsed(t), files, graph, nil).AddRace(parsed(t)); command(got, Race) != "" {
			t.Errorf("race selected without unit for %v", files)
		}
	}
	without := slices.DeleteFunc(parsed(t), func(l lanes.Lane) bool { return l.Name == Race })
	if got := Select(without, []string{"a/a.go"}, graph, nil).AddRace(without); command(got, Race) != "" {
		t.Errorf("a registry without race: %+v", got)
	}
}
