package controlcmd

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestInitiativeCommandsBecomeRequests(t *testing.T) {
	brief := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(brief, []byte("The goal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	item := func(i control.Item) control.Item { i.Kind = control.KindInitiative; return i }
	for line, want := range map[string]initiativeCommand{
		"create --repo demo --word goal --title Goal --request-key k": {Request: control.Request{Op: "create", Item: item(control.Item{Repo: "demo", Word: "goal", Title: "Goal"})}},
		"create --repo demo --word goal --title Goal --brief-file " + brief + " --request-key k": {Request: control.Request{Op: "create",
			Item: item(control.Item{Repo: "demo", Word: "goal", Title: "Goal", Body: "The goal\n"})}},
		"show n1":              {Request: control.Request{Op: control.OpInitiative, ID: "n1"}, text: true},
		"show n1 --json":       {Request: control.Request{Op: control.OpInitiative, ID: "n1"}},
		"load n1":              {Request: control.Request{Op: control.OpLoad, ID: "n1"}, text: true},
		"outcomes n1 --json":   {Request: control.Request{Op: control.OpOutcomes, ID: "n1"}},
		"list --repo demo":     {Request: control.Request{Op: "list", State: control.KindInitiative, ID: "demo"}, text: true},
		"brief n1 --version 3": {Request: control.Request{Op: control.OpBrief, ID: "n1", Version: 3}, text: true},
		"edit n1 --title New --version 2 --request-key k":      {Request: control.Request{Op: "edit", ID: "n1", Version: 2, Set: []string{"title"}, Item: item(control.Item{Title: "New"})}},
		"brief n1 --version 3 --request-key k --file " + brief: {Request: control.Request{Op: "edit", ID: "n1", Version: 3, Set: []string{"body"}, Item: item(control.Item{Body: "The goal\n"})}},
		"finding n1 It is slow --request-key k":                {Request: control.Request{Op: control.OpFinding, ID: "n1", Body: "It is slow"}},
		"finding n1 - --request-key k":                         {Request: control.Request{Op: control.OpFinding, ID: "n1", Body: "Piped"}},
		"finding n1 --close 4 --request-key k":                 {Request: control.Request{Op: control.OpFindingClose, ID: "n1", After: 4}},
		"finding n1 --show 4":                                  {Request: control.Request{Op: control.OpFindingGet, ID: "n1", After: 4}, text: true},
	} {
		if !want.text && !strings.Contains(line, "--json") {
			want.Key = "k"
		}
		got, err := parseInitiative(strings.Fields(line), strings.NewReader("Piped\n"))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{"", "close n1", "create --repo demo --title Goal", "show", "show n1 n2", "show n1 --request-key k", "load", "load n1 n2", "outcomes", "load n1 --version 2", "edit n1", "brief n1 --file " + brief,
		"brief n1 --version 0", "brief n1 --version 1 --file " + brief + ".none", "finding n1", "finding n1 --close x", "finding n1 --close 4 text", "finding n1 --show 4 text", "finding n1 --show 4 --close 4", "finding n1 --show 0", "finding n1 --show 4 --request-key k", "list n1", "show n1 --title T"} {
		if got, err := parseInitiative(strings.Fields(line), strings.NewReader("")); err == nil {
			t.Errorf("%q parsed as %+v", line, got)
		}
	}
	if got, err := parseInitiative([]string{"finding", "n1", "Slow"}, nil); err != nil || got.Key == "" {
		t.Errorf("a write without a request key: %+v, %v", got, err)
	}
}

func TestPlanCommandsSetTheirPlaceInAnInitiative(t *testing.T) {
	e := Env{Getenv: func(string) string { return "" }}
	link := func(l control.InitiativeLink) *control.InitiativeLink { return &l }
	for line, want := range map[string]struct {
		op   string
		set  []string
		link *control.InitiativeLink
		pr   string
	}{
		"plan create --repo demo --word x --title X --initiative n1 --idea --order 2": {"create", nil, link(control.InitiativeLink{ID: "n1", Idea: true, Order: 2}), ""},
		"plan create --repo demo --word x --title X":                                  {"create", nil, nil, ""},
		"plan edit p1 --initiative=":                                                  {"edit", []string{"initiative"}, link(control.InitiativeLink{}), ""},
		"plan edit p1 --idea=false":                                                   {"edit", []string{"idea"}, link(control.InitiativeLink{}), ""},
		"plan edit p1 --idea --title X":                                               {"edit", []string{"idea", "title"}, link(control.InitiativeLink{Idea: true}), ""},
		"plan edit p1 --result Faster --lesson Cache":                                 {"edit", []string{"lesson", "result"}, link(control.InitiativeLink{Result: "Faster", Lesson: "Cache"}), ""},
		"plan edit p1 --result=":                                                      {"edit", []string{"result"}, link(control.InitiativeLink{}), ""},
		"plan edit p1 --title X":                                                      {"edit", []string{"title"}, nil, ""},
		"plan finish p1 --pr https://example.test/1 --result Faster --lesson Cache":   {control.OpPlanFinish, nil, link(control.InitiativeLink{Result: "Faster", Lesson: "Cache"}), "https://example.test/1"},
	} {
		got, err := Parse(strings.Fields(line), e)
		if err != nil || got.Op != want.op || !reflect.DeepEqual(got.Set, want.set) || !reflect.DeepEqual(got.Item.Initiative, want.link) || got.Item.PR != want.pr || got.Result != "" {
			t.Errorf("%s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{"plan create --repo demo --word x --title X --idea", "plan edit p1 --order 0", "plan finish p1 --result Faster --lesson Cache",
		"plan finish p1 --pr https://example.test/1 --result Faster", "task finish t1 --pr x --result a --lesson b", "task finish t1", "task edit t1 --initiative n1", "task edit t1 --result Faster",
		"plan approve p1 --lesson Cache"} {
		if got, err := Parse(strings.Fields(line), e); err == nil {
			t.Errorf("%s parsed as %+v", line, got)
		}
	}
}

func TestInitiativeUsageAndAServerWithoutInitiatives(t *testing.T) {
	var out, errOut bytes.Buffer
	reply := `{}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) }))
	t.Cleanup(server.Close)
	e := Env{Out: &out, Err: &errOut, Client: &control.Client{URL: server.URL, Token: "x"}}
	if code := Main([]string{"init", "--help"}, e); code != 0 || out.String() != initiativeUsage || !strings.Contains(out.String(), "engine plan preview and engine plan delivery") {
		t.Errorf("--help: exit %d, %q", code, out.String())
	}
	if code := Main([]string{"initiative", "shut", "n1"}, e); code != 2 || !strings.Contains(errOut.String(), initiativeUsage) {
		t.Errorf("an unknown verb: exit %d, %q", code, errOut.String())
	}
	for _, args := range [][]string{{"show", "n1"}, {"brief", "n1"}} {
		errOut.Reset()
		if code := Main(append([]string{"initiative"}, args...), e); code != 1 || !strings.Contains(errOut.String(), "sent no initiative") {
			t.Errorf("%v with nothing sent: exit %d, %q", args, code, errOut.String())
		}
	}
	reply, out = `{"initiative":{"item":{"id":"n1"}}}`, bytes.Buffer{}
	if code := Main([]string{"initiative", "brief", "n1"}, e); code != 1 {
		t.Errorf("a reply without a brief: exit %d", code)
	}
	if code := Main([]string{"initiative", "show", "n1", "--json"}, e); code != 0 || !strings.Contains(out.String(), `"id": "n1"`) {
		t.Errorf("--json: exit %d, %q", code, out.String())
	}
}

func TestAnInitiativeIsShownAsText(t *testing.T) {
	at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	v := control.InitiativeView{
		FileBytes: 1024,
		Measures:  []control.MeasureSummary{{Name: "latency", Unit: "ms", Start: "20", Now: "12", At: at, Target: "10"}},
		Item:      control.Item{ID: "n5", Name: "demo-goal-n5", Title: "Reach\nthe goal", State: "open", Version: 4, Body: "# Goal\n\nBe fast\x1b[31m\n\n"},
		Briefs:    []control.Brief{{Version: 1, Words: 2, At: at}, {Version: 3, Words: 4, At: at}},
		Plans: []control.InitiativePlan{
			{ID: "p1", Name: "demo-p1", Title: "First", State: "done", Status: "done", Order: 1, Result: "Half\nthe time", Lesson: "Caches help", PR: "https://example.test/1"},
			{ID: "p2", Name: "demo-p2", Title: "Second", State: "planned", Status: "executing", Order: 2},
			{ID: "p3", Name: "demo-p3", Title: "Third", State: "cancelled", Status: "cancelled", Order: 3, Dropped: "Too costly"},
			{ID: "p4", Name: "demo-p4", Title: "Fourth", State: "prepare", Status: "prepare", Order: 4, Idea: true}},
		Waiting:    []control.SummaryPlan{{ID: "p2", Name: "demo-p2", Repo: "owner/demo", Title: "Second", Status: "executing", Coordinating: true, Total: 2, Waiting: []string{"session exited"}}},
		Unrecorded: []string{"p3"},
		Findings:   []control.InitiativeFinding{{ID: 7, Text: "It is\nslow", Item: "t9", By: "a8", At: at}, {ID: 8, Text: "It is big", By: "operator", At: at}},
		Planning:   []control.SessionView{{KeptSession: control.KeptSession{Name: "demo-p4", Plan: "p4", Open: true, OpenedAt: at}, Attempt: "a7", Host: "devbox", Window: "@7", Sight: control.Sight{State: "waiting", Address: "https://apps.example/a7"}}},
		Kept: &control.SessionView{KeptSession: control.KeptSession{Initiative: "n5", Open: true, Name: "demo-goal-n5", OpenedAt: at}, Attempt: "a6", Host: "devbox",
			Window: "@6", Sight: control.Sight{State: "waiting", Address: "https://apps.example/a6"}},
	}
	want := `demo-goal-n5  Reach the goal — open (version 4)

Brief (4 words, since version 3, 07 Nov 2026 09:00 UTC)

# Goal

Be fast[31m

Files  1.0 KiB of 2 GiB

Measures
   latency (ms)  start 20  now 12 (2026-11-07T09:00:00Z)  target 10

Plans, in order
   1. demo-p1  First — done
      Result: Half the time
      Lesson: Caches help
      PR: https://example.test/1
   2. demo-p2  Second — executing
   3. demo-p3  Third — dropped
      Dropped: Too costly
   4. demo-p4  Fourth — idea

Running
   None.

Waiting
   demo-p2  owner/demo · Second — executing · 0/2 tasks done
      session exited

Ended without a result or a lesson
   demo-p3 — record them with engine plan edit p3 --result <text> --lesson <text>

Open findings
   7  It is slow (t9, 07 Nov 2026)
   8  It is big (operator, 07 Nov 2026)

Planning p4
   demo-p4 — open on devbox · waiting · since 07 Nov 09:00 UTC
   Carry on at https://apps.example/a7
   End with engine plan session close p4

Session
   demo-goal-n5 — open on devbox · waiting · since 07 Nov 09:00 UTC
   Carry on at https://apps.example/a6
   or here with engine attach n5
`
	if got := initiativeText(v); got != want {
		t.Errorf("show prints\n%s\nwant\n%s", got, want)
	}
	empty := initiativeText(control.InitiativeView{Item: control.Item{ID: "n5", State: "open", Version: 1, Deleted: &control.Deletion{}}})
	if !strings.HasPrefix(empty, "n5   — open, deleted (version 1)\n\nBrief\n   None.\n\nFiles  0 B of 2 GiB\n\nPlans, in order\n   None.\n") {
		t.Errorf("an empty one prints\n%s", empty)
	}
	list := initiativeList([]control.Item{{ID: "n1", Title: "Old", State: "closed"}, {ID: "n2", Name: "demo-n2", Title: "New", State: "open"}})
	if list != "demo-n2  New — open\nn1  Old — closed\n" || initiativeList(nil) != "No initiatives.\n" {
		t.Errorf("list prints %q", list)
	}
}
