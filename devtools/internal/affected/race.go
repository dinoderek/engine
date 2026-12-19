package affected

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// Race is the extra lane the race trigger adds to a selection.
const Race = "race"

// Concurrent says why Go source touches concurrent code, reading its syntax
// tree, so a comment or string never fires: it holds a go statement, imports
// sync or sync/atomic, or declares an HTTP handler, a function whose
// parameters include an http.ResponseWriter and an *http.Request. It returns
// "" for source that does none of these, and an error for source that does
// not parse.
func Concurrent(src []byte) (string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	httpName := ""
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		switch p {
		case "sync", "sync/atomic":
			return "imports " + p, nil
		case "net/http":
			httpName = "http"
			if imp.Name != nil {
				httpName = imp.Name.Name
			}
		}
	}
	why := ""
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			why = "holds a go statement"
		case *ast.FuncDecl:
			if httpName != "" && handler(n.Type, httpName) {
				why = "declares an HTTP handler"
			}
		case *ast.FuncLit:
			if httpName != "" && handler(n.Type, httpName) {
				why = "declares an HTTP handler"
			}
		}
		return why == ""
	})
	return why, nil
}

// handler reports whether a function's parameters include an
// http.ResponseWriter and an *http.Request, net/http imported as name
// ("." when dot-imported).
func handler(fn *ast.FuncType, name string) bool {
	writer, request := false, false
	for _, field := range fn.Params.List {
		typ := field.Type
		star, pointer := typ.(*ast.StarExpr)
		if pointer {
			typ = star.X
		}
		switch qualified(typ, name) {
		case "ResponseWriter":
			writer = writer || !pointer
		case "Request":
			request = request || pointer
		}
	}
	return writer && request
}

// qualified returns the identifier a type expression names from the package
// imported as name: sel in name.sel, or a bare identifier when name is ".".
func qualified(e ast.Expr, name string) string {
	switch e := e.(type) {
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok && x.Name == name {
			return e.Sel.Name
		}
	case *ast.Ident:
		if name == "." {
			return e.Name
		}
	}
	return ""
}

// RaceTrigger says why the changed files fire the race trigger, or "": the
// first changed non-test Go file outside testdata that, as it stands in the
// working tree under root, touches concurrent code (Concurrent). A deleted
// file never fires it; a file that cannot be read or parsed does.
func RaceTrigger(root string, files []string) string {
	for _, f := range files {
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") || strings.Contains("/"+f, "/testdata/") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return f + " cannot be read"
		}
		why, err := Concurrent(src)
		if err != nil {
			return f + " does not parse"
		}
		if why != "" {
			return f + " " + why
		}
	}
	return ""
}

// AddRace adds the registry's race lane to s, on the same packages as the
// lanes that take them, saying why. A registry without the lane leaves s
// unchanged.
func (s Selection) AddRace(registry []lanes.Lane, why string) Selection {
	i := slices.IndexFunc(registry, func(l lanes.Lane) bool { return l.Name == Race })
	if i < 0 {
		return s
	}
	l := registry[i]
	if len(s.Packages) > 0 {
		l.Command = narrow(l.Command, s.Packages)
	}
	s.Lanes = append(slices.Clone(s.Lanes), l)
	s.RaceWhy = why
	return s
}
