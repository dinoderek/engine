package affected

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

func TestConcurrent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
	}{
		{"a go statement", "package p\n\nfunc f() { go f() }\n", "holds a go statement"},
		{"a go statement in a literal", "package p\n\nvar f = func() { go func() {}() }\n", "holds a go statement"},
		{"a lock", "package p\n\nimport \"sync\"\n\nvar mu sync.Mutex\n", "imports sync"},
		{"an atomic", "package p\n\nimport \"sync/atomic\"\n\nvar n atomic.Int64\n", "imports sync/atomic"},
		{"a handler function", "package p\n\nimport \"net/http\"\n\nfunc h(w http.ResponseWriter, r *http.Request) {}\n",
			"declares an HTTP handler"},
		{"a ServeHTTP method", "package p\n\nimport \"net/http\"\n\ntype s struct{}\n\n" +
			"func (s) ServeHTTP(w http.ResponseWriter, r *http.Request) {}\n", "declares an HTTP handler"},
		{"a handler literal", "package p\n\nimport \"net/http\"\n\n" +
			"var h = http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {})\n", "declares an HTTP handler"},
		{"a handler, net/http renamed", "package p\n\nimport web \"net/http\"\n\nfunc h(r *web.Request, w web.ResponseWriter) {}\n",
			"declares an HTTP handler"},
		{"a handler, net/http dot-imported", "package p\n\nimport . \"net/http\"\n\nfunc h(w ResponseWriter, r *Request) {}\n",
			"declares an HTTP handler"},
		{"a plain file", "package p\n\nimport \"fmt\"\n\nfunc f() { fmt.Println(\"x\") }\n", ""},
		{"go and sync in comments and strings", "package p\n\n// go f() under a sync.Mutex\n" +
			"func f() string { return \"go f(); import sync; sync/atomic\" }\n", ""},
		{"an HTTP client", "package p\n\nimport \"net/http\"\n\nfunc get(c *http.Client) (*http.Response, error) { return c.Get(\"x\") }\n", ""},
		{"a request without a writer", "package p\n\nimport \"net/http\"\n\nfunc f(r *http.Request) {}\n", ""},
		{"a handler type, not a function", "package p\n\nimport \"net/http\"\n\ntype h func(http.ResponseWriter, *http.Request)\n", ""},
		{"a writer pointer and a request value", "package p\n\nimport \"net/http\"\n\nfunc f(w *http.ResponseWriter, r http.Request) {}\n", ""},
		{"a local type named ResponseWriter", "package p\n\nimport \"net/http\"\n\ntype ResponseWriter int\n\n" +
			"func f(w ResponseWriter, r *http.Request) {}\n", ""},
		{"handler types of another package", "package p\n\nimport \"example.com/http\"\n\nfunc f(w http.ResponseWriter, r *http.Request) {}\n", ""},
	} {
		got, err := Concurrent([]byte(c.src))
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := Concurrent([]byte("package p\n\nfunc {")); err == nil {
		t.Error("source that does not parse: no error")
	}
}

func TestRaceTrigger(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	concurrent := "package p\n\nfunc f() { go f() }\n"
	write("a/a.go", "package a\n")
	write("a/a_test.go", concurrent)
	write("a/testdata/fixture.go", concurrent)
	write("a/notes.txt", "go f()\n")
	write("b/b.go", concurrent)
	write("c/c.go", "package c\n\nfunc {")
	for _, c := range []struct {
		name  string
		files []string
		want  string
	}{
		{"a plain file", []string{"a/a.go"}, ""},
		{"a test file", []string{"a/a_test.go"}, ""},
		{"a testdata file", []string{"a/testdata/fixture.go"}, ""},
		{"a file that is not Go", []string{"a/notes.txt"}, ""},
		{"a deleted file", []string{"gone/gone.go"}, ""},
		{"a concurrent file", []string{"a/a.go", "a/a_test.go", "b/b.go"}, "b/b.go holds a go statement"},
		{"a file that does not parse", []string{"c/c.go"}, "c/c.go does not parse"},
	} {
		if got := RaceTrigger(root, c.files); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	write("d.go/x", "")
	if got := RaceTrigger(root, []string{"d.go"}); got != "d.go cannot be read" {
		t.Errorf("a directory named like a Go file: got %q", got)
	}
}

// The race lane runs on the packages the selection narrowed its lanes to, or
// on every package when they run on every package.
func TestAddRace(t *testing.T) {
	t.Parallel()
	s := Select(parsed(t), []string{"a/a.go"}, graph, nil).AddRace(parsed(t), "a/a.go holds a go statement")
	if got := command(s, Race); got != "go test -race ./a ./b ./c ./d" {
		t.Errorf("race runs %q", got)
	}
	if got := names(s); got != "format,vet,unit,file-length,docs-check,race" {
		t.Errorf("lanes %s", got)
	}
	if want := "; race, because a/a.go holds a go statement"; !strings.HasSuffix(s.Describe(), want) {
		t.Errorf("describe lacks %q: %s", want, s.Describe())
	}
	all := Everything(parsed(t), "go.mod changed").AddRace(parsed(t), "x.go imports sync")
	if got := command(all, Race); got != "go test -race ./..." {
		t.Errorf("race on everything runs %q", got)
	}
	without := slices.DeleteFunc(parsed(t), func(l lanes.Lane) bool { return l.Name == Race })
	if got := Select(without, []string{"a/a.go"}, graph, nil).AddRace(without, "why"); command(got, Race) != "" || got.RaceWhy != "" {
		t.Errorf("a registry without race: %+v", got)
	}
}
