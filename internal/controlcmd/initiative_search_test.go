package controlcmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestSearchArgumentsBecomeOneRequest(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]control.SearchRequest{
		"n1 cache":                             {Query: "cache"},
		"n1 cache -size* title:x":              {Query: "cache -size* title:x"},
		"n1 --kind task cache --limit 20 size": {Query: "cache size", Kind: "task", Limit: 20},
		"n1 --after 10.a.b cache":              {Query: "cache", After: "10.a.b"},
		"n1 -- --kind cache":                   {Query: "--kind cache"},
		"n1 --include-superseded cache size":   {Query: "cache size", Superseded: true},
	} {
		got, asJSON, err := parseSearch(strings.Fields(line))
		if err != nil || asJSON || !reflect.DeepEqual(got, control.Request{Op: control.OpSearch, ID: "n1", Search: &want}) {
			t.Errorf("%s: %+v, %v", line, got, err)
		}
	}
	if _, asJSON, err := parseSearch([]string{"--json", "n1", "cache"}); err != nil || !asJSON {
		t.Errorf("--json: %v, %v", asJSON, err)
	}
	for _, line := range []string{"", "n1", "n1 --json", "n1 cache --limit 0", "n1 cache --limit x", "n1 cache --all yes", "n1 cache --after"} {
		if got, _, err := parseSearch(strings.Fields(line)); err == nil {
			t.Errorf("%q parsed as %+v", line, got)
		}
	}
}

// Each hit's command is one safe shell line that reads that very source.
func TestAHitNamesTheCommandThatReadsIt(t *testing.T) {
	t.Parallel()
	for want, h := range map[string]control.SearchHit{
		"engine initiative brief n1 --version 4":                              {Kind: "brief", ID: "n1", Version: 4, Excerpt: "The goal"},
		"engine initiative load n1":                                           {Kind: "brief", ID: "n1", Version: 4},
		"engine initiative file get n1 --version 2 -- notes/a.md":             {Kind: "document", ID: "notes/a.md", Version: 2},
		"engine initiative file get n1 --version 1 -- '$(rm x); it'\\''s.md'": {Kind: "document", ID: "$(rm x); it's.md", Version: 1},
		"engine initiative file get n1 --version 1 -- --out":                  {Kind: "document", ID: "--out", Version: 1},
		"engine initiative file get n1 --version 1 -- '=ls'":                  {Kind: "document", ID: "=ls", Version: 1},
		"engine initiative file get n1 --version 1 -- a=b.md":                 {Kind: "document", ID: "a=b.md", Version: 1},
		"engine initiative finding n1 --show 7":                               {Kind: "finding", ID: "7"},
		"engine plan show p3":                                                 {Kind: "plan", ID: "p3", Version: 9},
		"engine task show t8":                                                 {Kind: "task", ID: "t8", Version: 9},
	} {
		if got := readCommand("n1", h); got != want {
			t.Errorf("%+v: %s, want %s", h, got, want)
		}
	}
	c, err := parseRecord(recordsOf{}, []string{"file", "get", "n1", "--version", "1", "--", "--out"})
	if err != nil || c.req.File.Name != "--out" || c.req.Version != 1 {
		t.Errorf("a name like a flag: %+v, %v", c.req, err)
	}
}

// searchServer answers each search with the next of replies, and counts them.
func searchServer(t *testing.T, replies ...string) (run func(args ...string) (int, string, string), calls *int) {
	t.Helper()
	calls = new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*calls++
		_, _ = io.WriteString(w, replies[min(*calls, len(replies))-1])
	}))
	t.Cleanup(server.Close)
	return func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		e := Env{Out: &out, Err: &errOut, Client: &control.Client{URL: server.URL, Token: "x"}}
		code := Main(append([]string{"initiative", "search"}, args...), e)
		return code, out.String(), errOut.String()
	}, calls
}

// A page that has one after it is printed and the next is left to the caller,
// and both forms say the same.
func TestSearchPrintsOnePage(t *testing.T) {
	t.Parallel()
	run, calls := searchServer(t, `{"search":{"initiative":{"id":"n1","name":"demo-goal-n1","title":"Goal"},"complete":false,"next":"10.a.b","hits":[
{"kind":"document","id":"a.md","version":2,"status":"current","excerpt":"…the cache"},
{"kind":"finding","id":"7","status":"closed","excerpt":"A cache"},
{"kind":"task","id":"t8","title":"Add a\u001b cache","version":5,"status":"done"}]}}`)
	code, text, _ := run("n1", "cache")
	const want = `demo-goal-n1  Goal

document a.md — current, version 2
   …the cache
   engine initiative file get n1 --version 2 -- a.md

finding 7 — closed
   A cache
   engine initiative finding n1 --show 7

task t8  Add a cache — done, version 5
   engine task show t8

More: the same search with --after 10.a.b

Incomplete: the index is catching up or cannot read a file, so evidence may be missing. Search again in a minute.
`
	if code != 0 || text != want || *calls != 1 {
		t.Errorf("exit %d after %d calls:\n%s\nwant\n%s", code, *calls, text, want)
	}
	code, js, _ := run("n1", "cache", "--json")
	var page searchPage
	if err := json.Unmarshal([]byte(js), &page); err != nil || code != 0 || *calls != 2 || page.Next != "10.a.b" || page.Complete || page.Initiative.ID != "n1" || len(page.Hits) != 3 || strings.Count(js, `"hits"`) != 1 {
		t.Errorf("as JSON, exit %d, %v: %s", code, err, js)
	}
	for _, h := range page.Hits {
		if h.Read == "" || !strings.Contains(text, "   "+h.Read+"\n") {
			t.Errorf("the text lacks %q", h.Read)
		}
	}
}

func TestASupersededHitNamesWhatToReadInstead(t *testing.T) {
	t.Parallel()
	run, _ := searchServer(t, `{"search":{"initiative":{"id":"n1","title":"Goal"},"complete":true,"hits":[
{"kind":"document","id":"a.md","version":2,"status":"superseded","excerpt":"the cache","superseded":{"mark":4,"name":"b.md","version":1,"latest":3}}]}}`)
	_, text, _ := run("n1", "cache", "--include-superseded")
	holds(t, "text", text, "\ndocument a.md — superseded, version 2\n   superseded by b.md version 1 (now version 3)\n   the cache\n   engine initiative file get n1 --version 2 -- a.md\n")
	_, js, _ := run("n1", "cache", "--include-superseded", "--json")
	holds(t, "JSON", js, `"superseded": {`, `"latest": 3`)
}

func TestAHitsNameIsShownInItsOrder(t *testing.T) {
	t.Parallel()
	h := control.SearchHit{Kind: "document", ID: "a\u202efdp.md", Version: 1, Status: "current"}
	out := searchText(searchPage{Hits: []searchHit{{SearchHit: h, Read: readCommand("n1", h)}}})
	holds(t, "text", out, "document afdp.md — current", "-- '"+h.ID+"'\n")
}

func TestSearchTellsNoMatchFromAnIncompleteIndexAndAFailure(t *testing.T) {
	t.Parallel()
	for reply, want := range map[string]struct {
		code      int
		out, said []string
	}{
		`{"search":{"initiative":{"id":"n1","title":"Goal"},"complete":true,"hits":[]}}`:                         {0, []string{"n1  Goal\n\nNothing holds every word.\n"}, nil},
		`{"search":{"initiative":{"id":"n1","title":"Goal"},"complete":false,"hits":[]}}`:                        {0, []string{"Nothing found so far.", "Incomplete:"}, nil},
		`{"search":{"initiative":{"id":"n1","title":"Goal"},"complete":true,"omits_superseded":true,"hits":[]}}`: {0, []string{"Nothing holds every word.\nSuperseded documents were left out: --include-superseded"}, nil},
		`{}`: {1, nil, []string{"the server sent no result"}},
	} {
		run, _ := searchServer(t, reply)
		code, out, said := run("n1", "cache")
		missing := func(text string) func(string) bool {
			return func(s string) bool { return !strings.Contains(text, s) }
		}
		if code != want.code || slices.ContainsFunc(want.out, missing(out)) || slices.ContainsFunc(want.said, missing(said)) {
			t.Errorf("%s: exit %d, %q, %q", reply, code, out, said)
		}
	}
	run, calls := searchServer(t, "{}")
	if code, out, _ := run("--help"); code != 0 || !strings.Contains(out, searchUsage) || !strings.Contains(out, "For example: engine initiative search") || !strings.Contains(initiativeUsage, searchUsage) {
		t.Errorf("--help: exit %d, %q", code, out)
	}
	if code, _, said := run("n1"); code != 2 || !strings.Contains(said, searchUsage) || *calls != 0 {
		t.Errorf("without words: exit %d, %q", code, said)
	}
}

func TestAFindingIsShownByItsNumber(t *testing.T) {
	t.Parallel()
	_, id, run := loadEnv(t)
	run(0, "", "finding", id, "It", "is", "slow")
	out, _ := run(0, "", "finding", id, "--show", "1")
	holds(t, "open", out, "Finding 1 of demo-goal-"+id+" — open (", "\n\nIt is slow\n")
	run(0, "", "finding", id, "--close", "1")
	out, _ = run(0, "", "finding", id, "--show", "1")
	holds(t, "closed", out, "— closed ", "It is slow")
	out, _ = run(0, "", "finding", id, "--show", "1", "--json")
	holds(t, "as JSON", out, `"closed": "`, `"text": "It is slow"`)
	_, said := run(1, "", "finding", id, "--show", "2")
	holds(t, "another", said, id+" has no finding 2")
	if _, err := findingText(control.InitiativeView{}); err == nil {
		t.Error("no finding was shown")
	}
}
