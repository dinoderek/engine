package affected

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dinoderek/engine/devtools/internal/repo"
)

// Package is one package of the module, as go list describes it, with Dir
// relative to the repository root.
type Package struct {
	ImportPath      string
	Dir             string
	Imports         []string
	TestImports     []string
	XTestImports    []string
	EmbedFiles      []string
	TestEmbedFiles  []string
	XTestEmbedFiles []string
}

// Graph is the module's packages and their imports.
type Graph struct {
	Packages []Package
}

// listFields are the go list fields a Graph reads.
const listFields = "ImportPath,Dir,Imports,TestImports,XTestImports,EmbedFiles,TestEmbedFiles,XTestEmbedFiles"

// ReadGraph lists the module's packages under root with go list. Any failure,
// such as a file that does not parse, is an error: the caller then selects
// everything.
func ReadGraph(run repo.Runner, root string) (Graph, error) {
	out, err := run(root, "go", "list", "-json="+listFields, All)
	if err != nil {
		return Graph{}, fmt.Errorf("%w\n%s", err, strings.TrimSpace(out))
	}
	return ParseGraph(root, out)
}

// ParseGraph reads go list's stream of JSON objects, making each Dir relative
// to root. The go command's own notes, such as "go: downloading" on a cold
// module cache, arrive between the objects on stderr: they are skipped.
func ParseGraph(root, text string) (Graph, error) {
	var g Graph
	var stream strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		if !strings.HasPrefix(line, "go: ") {
			stream.WriteString(line)
		}
	}
	dec := json.NewDecoder(strings.NewReader(stream.String()))
	for {
		var p Package
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Graph{}, fmt.Errorf("go list output: %w", err)
		}
		if p.Dir, err = relative(root, p.Dir); err != nil {
			return Graph{}, err
		}
		g.Packages = append(g.Packages, p)
	}
	if len(g.Packages) == 0 {
		return Graph{}, errors.New("go list found no packages")
	}
	return g, nil
}

// relative turns go list's absolute Dir into a slash path relative to root,
// resolving symbolic links when the plain paths do not nest.
func relative(root, dir string) (string, error) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		r, rerr := filepath.EvalSymlinks(root)
		d, derr := filepath.EvalSymlinks(dir)
		if rerr == nil && derr == nil {
			rel, err = filepath.Rel(r, d)
		}
	}
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("package directory %s is outside %s", dir, root)
	}
	return filepath.ToSlash(rel), nil
}

// owner names the package a changed file belongs to: the nearest package at or
// above its directory, which owns its Go files, its testdata and what it
// embeds. A Markdown file outside testdata belongs to it only when it embeds
// the file.
func (g Graph) owner(file string) (string, bool) {
	// The plugin ships the permission index. Its consistency test lives
	// alongside the authorization rules, outside the plugin directory.
	if file == "docs/permissions.md" || file == "plugins/engine/skills/engine/references/permissions.md" {
		file = "internal/control/access.go"
	}
	byDir := map[string]Package{}
	for _, p := range g.Packages {
		byDir[p.Dir] = p
	}
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if p, ok := byDir[dir]; ok {
			if strings.HasSuffix(file, ".md") && !strings.Contains("/"+file, "/testdata/") && !p.embeds(file) {
				return "", false
			}
			return p.ImportPath, true
		}
		if dir == "." || dir == "/" {
			return "", false
		}
	}
}

// embeds reports whether the package or its tests embed file.
func (p Package) embeds(file string) bool {
	for _, list := range [][]string{p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles} {
		for _, e := range list {
			if path.Join(p.Dir, e) == file {
				return true
			}
		}
	}
	return false
}

// reach returns, as sorted "./dir" paths, the changed packages and every
// package whose build imports one of them, directly or not, plus every
// package whose tests import one of those.
func (g Graph) reach(changed map[string]bool) []string {
	importers := map[string][]string{}
	for _, p := range g.Packages {
		for _, imp := range p.Imports {
			importers[imp] = append(importers[imp], p.ImportPath)
		}
	}
	built := map[string]bool{}
	queue := make([]string, 0, len(changed))
	for pkg := range changed {
		built[pkg] = true
		queue = append(queue, pkg)
	}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		for _, imp := range importers[pkg] {
			if !built[imp] {
				built[imp] = true
				queue = append(queue, imp)
			}
		}
	}
	var dirs []string
	for _, p := range g.Packages {
		testsReach := slices.ContainsFunc(append(slices.Clone(p.TestImports), p.XTestImports...),
			func(imp string) bool { return built[imp] })
		if built[p.ImportPath] || testsReach {
			dirs = append(dirs, packageArg(p.Dir))
		}
	}
	slices.Sort(dirs)
	return dirs
}

// packageArg is the go command's argument for a package directory.
func packageArg(dir string) string {
	if dir == "." {
		return "."
	}
	return "./" + dir
}
