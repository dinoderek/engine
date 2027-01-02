package affected

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// registry mirrors scripts/lanes.tsv's shape: path triggers, two lanes whose
// commands take packages, and an extra lane.
const registry = "format\trequired\t*.go\tdev check format\n" +
	"vet\trequired\t*.go,go.mod,go.sum\tgo vet ./...\n" +
	"unit\trequired\t*.go,go.mod,go.sum,testdata/\tdev check unit -min 80 ./...\n" +
	"file-length\trequired\t*\tdev check file-length\n" +
	"versions\trequired\tgo.mod,*.md,.github/\tdev check versions\n" +
	"docs-check\trequired\t*\tdev check docs\n" +
	"race\textra\t*.go\tgo test -race ./...\n"

// graph is a fixed module: b imports a; c's tests import b; d's external
// tests import a; e stands alone; ui embeds a script and a Markdown file.
var graph = Graph{Packages: []Package{
	{ImportPath: "m/a", Dir: "a"},
	{ImportPath: "m/b", Dir: "b", Imports: []string{"fmt", "m/a"}},
	{ImportPath: "m/c", Dir: "c", TestImports: []string{"testing", "m/b"}},
	{ImportPath: "m/d", Dir: "d", XTestImports: []string{"m/d", "m/a"}},
	{ImportPath: "m/e", Dir: "e"},
	{ImportPath: "m/ui", Dir: "ui", EmbedFiles: []string{"static/app.js", "help.md"}},
}}

func parsed(t *testing.T) []lanes.Lane {
	t.Helper()
	l, err := lanes.Parse(registry)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func names(s Selection) string {
	var n []string
	for _, l := range s.Lanes {
		n = append(n, l.Name)
	}
	return strings.Join(n, ",")
}

func command(s Selection, lane string) string {
	for _, l := range s.Lanes {
		if l.Name == lane {
			return strings.Join(l.Command, " ")
		}
	}
	return ""
}

func TestSelectReachesImportersAndTestImporters(t *testing.T) {
	t.Parallel()
	s := Select(parsed(t), []string{"a/a.go"}, graph, nil)
	if want := []string{"./a", "./b", "./c", "./d"}; !slices.Equal(s.Packages, want) || s.Why != "" || s.Total != 6 {
		t.Fatalf("packages %v, why %q, total %d; want %v", s.Packages, s.Why, s.Total, want)
	}
	if got := names(s); got != "format,vet,unit,file-length,docs-check" {
		t.Errorf("lanes %s", got)
	}
	if got := command(s, "unit"); got != "dev check unit -min 80 ./a ./b ./c ./d" {
		t.Errorf("unit runs %q", got)
	}
	if got := command(s, "vet"); got != "go vet ./a ./b ./c ./d" {
		t.Errorf("vet runs %q", got)
	}
	if !strings.Contains(s.Describe(), "packages, 4 of 6: ./a ./b ./c ./d") {
		t.Errorf("describe: %s", s.Describe())
	}
}

func TestSelectLeavesOutWhatTheChangeCannotReach(t *testing.T) {
	t.Parallel()
	tests := []struct {
		file string
		want []string
	}{
		{"e/e.go", []string{"./e"}},
		{"b/b_test.go", []string{"./b", "./c"}},
		{"c/c_test.go", []string{"./c"}},
		{"a/testdata/in/case.txt", []string{"./a", "./b", "./c", "./d"}},
		{"a/testdata/case.md", []string{"./a", "./b", "./c", "./d"}},
		{"ui/static/app.js", []string{"./ui"}},
		{"ui/help.md", []string{"./ui"}},
	}
	for _, tt := range tests {
		s := Select(parsed(t), []string{tt.file}, graph, nil)
		if !slices.Equal(s.Packages, tt.want) || !strings.Contains(names(s), "unit") {
			t.Errorf("%s: packages %v, lanes %s; want %v and unit", tt.file, s.Packages, names(s), tt.want)
		}
	}
}

func TestSelectEverything(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"scripts/lanes.tsv", "scripts/import-rules.tsv", "go.mod", "go.sum",
		".github/workflows/ci.yml", "devtools/internal/dev/dev.go", "dev", "x/no-package.go"} {
		s := Select(parsed(t), []string{"README.md", file}, graph, nil)
		if s.Why == "" || s.Packages != nil || names(s) != "format,vet,unit,file-length,versions,docs-check" ||
			command(s, "unit") != "dev check unit -min 80 ./..." {
			t.Errorf("%s: why %q, packages %v, lanes %s", file, s.Why, s.Packages, names(s))
		}
		if !strings.Contains(s.Describe(), "every package, because "+file) {
			t.Errorf("%s: describe %s", file, s.Describe())
		}
	}
	s := Select(parsed(t), []string{"a/a.go"}, Graph{}, errors.New("a.go: expected 'package'"))
	if !strings.Contains(s.Why, "the import graph is unreadable: a.go: expected 'package'") || len(s.Lanes) != 6 {
		t.Errorf("unreadable graph: %+v", s)
	}
}

func TestPermissionReferenceSelectsControlEvenWithUnrelatedCode(t *testing.T) {
	t.Parallel()
	g := Graph{Packages: []Package{
		{ImportPath: "m/internal/control", Dir: "internal/control"},
		{ImportPath: "m/ui", Dir: "ui"},
		{ImportPath: "m/other", Dir: "other"},
	}}
	const ref = "plugins/engine/skills/engine/references/permissions.md"
	for _, files := range [][]string{{ref}, {"docs/permissions.md"}, {ref, "ui/index.go"}} {
		s := Select(parsed(t), files, g, nil)
		if !slices.Contains(s.Packages, "./internal/control") || !strings.Contains(command(s, "unit"), "./internal/control") {
			t.Errorf("%v skipped permission checks: %+v", files, s)
		}
	}
}

func TestSelectMarkdownOnly(t *testing.T) {
	t.Parallel()
	s := Select(parsed(t), []string{"README.md", "docs/guide.md", "a/notes.md"}, graph, nil)
	if names(s) != "file-length,versions,docs-check" || s.Packages != nil || s.Why != "" {
		t.Errorf("lanes %s, packages %v, why %q", names(s), s.Packages, s.Why)
	}
	if got := s.Describe(); got != "lanes: file-length, versions, docs-check" {
		t.Errorf("describe %q", got)
	}
	if got := Select(parsed(t), nil, graph, nil).Describe(); got != "lanes: none" {
		t.Errorf("no change: %q", got)
	}
}

func TestSelectEveryPackageKeepsThePattern(t *testing.T) {
	t.Parallel()
	s := Select(parsed(t), []string{"a/a.go", "e/e.go", "ui/ui.go"}, graph, nil)
	if s.Packages != nil || command(s, "unit") != "dev check unit -min 80 ./..." {
		t.Errorf("packages %v, unit %q", s.Packages, command(s, "unit"))
	}
	if !strings.HasSuffix(s.Describe(), "; every package") {
		t.Errorf("describe %q", s.Describe())
	}
}

func TestParseGraph(t *testing.T) {
	t.Parallel()
	out := `go: downloading example.com/dep v1.0.0
{"ImportPath":"m","Dir":"/r"}
go: finding module for package example.com/other
{"ImportPath":"m/a","Dir":"/r/a","Imports":["m"],"TestImports":["m/b"],"EmbedFiles":["x.txt"]}`
	g, err := ParseGraph("/r", out)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Packages) != 2 || g.Packages[0].Dir != "." || g.Packages[1].Dir != "a" ||
		g.Packages[1].TestImports[0] != "m/b" || g.Packages[1].EmbedFiles[0] != "x.txt" {
		t.Fatalf("graph %+v", g)
	}
	if got := g.reach(map[string]bool{"m": true}); !slices.Equal(got, []string{".", "./a"}) {
		t.Errorf("reach %v", got)
	}
	for text, wantErr := range map[string]string{
		"":                                      "no packages",
		"{":                                     "go list output",
		`{"ImportPath":"x","Dir":"/elsewhere"}`: "outside /r",
	} {
		if _, err := ParseGraph("/r", text); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("ParseGraph(%q): %v, want %q", text, err, wantErr)
		}
	}
}

func TestReadGraphAndFilesReportFailures(t *testing.T) {
	t.Parallel()
	fail := func(string, string, ...string) (string, error) {
		return "a.go:1:1: expected 'package'", errors.New("exit 1")
	}
	if _, err := ReadGraph(fail, "/r"); err == nil || !strings.Contains(err.Error(), "expected 'package'") {
		t.Errorf("ReadGraph: %v", err)
	}
	if _, err := Files(fail, "/r", "base"); err == nil {
		t.Error("Files: no error")
	}
	diffOnly := func(_ string, _ string, args ...string) (string, error) {
		if args[0] == "ls-files" {
			return "", errors.New("exit 128")
		}
		return "a.go\x00", nil
	}
	if _, err := Files(diffOnly, "/r", "base"); err == nil {
		t.Error("Files with failing ls-files: no error")
	}
	both := func(_ string, _ string, args ...string) (string, error) {
		if args[0] == "ls-files" {
			return "new.txt\x00a.go\x00", nil
		}
		return "b/old.go\x00a.go\x00", nil
	}
	if got, err := Files(both, "/r", "base"); err != nil || !slices.Equal(got, []string{"a.go", "b/old.go", "new.txt"}) {
		t.Errorf("Files = %v, %v", got, err)
	}
}

// A root reached through a symbolic link still nests go list's resolved
// package directories.
func TestParseGraphThroughASymlink(t *testing.T) {
	t.Parallel()
	real := t.TempDir()
	if err := os.Mkdir(filepath.Join(real, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symbolic links: ", err)
	}
	g, err := ParseGraph(link, `{"ImportPath":"m/a","Dir":"`+filepath.ToSlash(filepath.Join(real, "a"))+`"}`)
	if err != nil || g.Packages[0].Dir != "a" {
		t.Fatalf("graph %+v, %v", g, err)
	}
}
