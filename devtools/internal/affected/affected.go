// Package affected works out what a change can reach: the lanes its paths
// trigger and the Go packages its files reach through the import graph, so
// ./dev test for --diff runs only those.
package affected

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/dinoderek/engine/devtools/internal/lanes"
	"github.com/dinoderek/engine/devtools/internal/repo"
)

// All is the package argument that stands for every package in a lane's
// command; a selection replaces it with the packages it reaches.
const All = "./..."

// everything lists the paths whose change selects every required lane on
// every package: the registries, the module's requirements, CI, and the
// tooling that runs and selects the lanes. A pattern ending in / matches
// everything under that directory.
var everything = []string{"scripts/", ".github/", "devtools/", "go.mod", "go.sum", "dev"}

// Selection is what a change runs.
type Selection struct {
	Lanes []lanes.Lane // required lanes, in registry order, their commands narrowed
	// Packages are the selected packages' directories, as "./dir"; empty when
	// a lane runs every package.
	Packages []string
	Total    int    // packages in the module, when the graph was read
	Why      string // why every required lane runs on every package; empty otherwise
	RaceWhy  string // why the race lane was added (AddRace); empty otherwise
}

// Everything selects every required lane on every package, saying why.
func Everything(registry []lanes.Lane, why string) Selection {
	required, _ := lanes.Select(registry, nil)
	return Selection{Lanes: required, Why: why}
}

// Select picks the required lanes the changed files trigger by path and the
// packages they reach. graphErr is the error from reading the graph: then,
// or when a file is one of everything's, every required lane runs on every
// package. A lane whose command holds All runs on the selected packages, and
// runs whenever a package is selected, even if no path triggers it.
func Select(registry []lanes.Lane, files []string, g Graph, graphErr error) Selection {
	for _, f := range files {
		if why := selectsEverything(f); why != "" {
			return Everything(registry, why)
		}
	}
	if graphErr != nil {
		return Everything(registry, fmt.Sprintf("the import graph is unreadable: %v", graphErr))
	}
	changed := map[string]bool{}
	for _, f := range files {
		pkg, ok := g.owner(f)
		if ok {
			changed[pkg] = true
		} else if strings.HasSuffix(f, ".go") {
			return Everything(registry, f+" belongs to no package")
		}
	}
	reached := g.reach(changed)
	s := Selection{Total: len(g.Packages)}
	if len(reached) < s.Total {
		s.Packages = reached
	}
	triggered := lanes.For(registry, files)
	for _, l := range registry {
		takesPackages := slices.Contains(l.Command, All)
		byPath := slices.ContainsFunc(triggered, func(t lanes.Lane) bool { return t.Name == l.Name })
		if l.Gate != "required" || !byPath && (!takesPackages || len(reached) == 0) {
			continue
		}
		if takesPackages && len(s.Packages) > 0 {
			l.Command = narrow(l.Command, s.Packages)
		}
		s.Lanes = append(s.Lanes, l)
	}
	return s
}

// selectsEverything says why a change to file selects everything, or "".
func selectsEverything(file string) string {
	for _, p := range everything {
		if file == p || strings.HasSuffix(p, "/") && strings.HasPrefix(file, p) {
			return file + " changed"
		}
	}
	return ""
}

// narrow replaces each All argument of command with packages.
func narrow(command, packages []string) []string {
	var out []string
	for _, a := range command {
		if a == All {
			out = append(out, packages...)
			continue
		}
		out = append(out, a)
	}
	return out
}

// Files lists the repository paths a change since base touches, in the
// working tree: committed, staged and unstaged edits, both sides of a rename,
// deleted files, and untracked files that are not ignored. The list is sorted.
func Files(run repo.Runner, root, base string) ([]string, error) {
	diff, err := run(root, "git", "diff", "--name-only", "--no-renames", "-z", base, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := run(root, "git", "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, f := range strings.Split(diff+"\x00"+untracked, "\x00") {
		if f != "" && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, nil
}

// Describe renders a selection for the operator: why everything runs, or the
// packages selected of the module's.
func (s Selection) Describe() string {
	names := make([]string, len(s.Lanes))
	for i, l := range s.Lanes {
		names[i] = l.Name
	}
	text := "lanes: " + strings.Join(names, ", ")
	if len(names) == 0 {
		text = "lanes: none"
	}
	switch {
	case s.Why != "":
		text += "; every package, because " + s.Why
	case len(s.Packages) > 0:
		text = fmt.Sprintf("%s; packages, %d of %d: %s", text, len(s.Packages), s.Total, strings.Join(s.Packages, " "))
	case slices.ContainsFunc(s.Lanes, func(l lanes.Lane) bool { return slices.Contains(l.Command, All) }):
		text += "; every package"
	}
	if s.RaceWhy != "" {
		text += "; " + Race + ", because " + s.RaceWhy
	}
	return text
}
