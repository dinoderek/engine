package controlcmd

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestAFindingClosesWithAReasonAndEvidence(t *testing.T) {
	t.Parallel()
	_, id, run := loadEnv(t)
	run(0, "The goal", "brief", id, "--file", "-", "--version", "1")
	run(0, "x", "file", "put", id, "it's.md")
	for range 4 {
		run(0, "", "finding", id, "It is slow")
	}
	for _, args := range [][]string{
		{"--close", "1", "--file", "it's.md"}, {"--close", "1", "--version", "1"}, {"--close", "1", "--file", "it's.md", "--version", "1", "--brief", "2"},
		{"--close", "1", "--brief", "0"}, {"--show", "1", "--why", "x"}, {"--why", "x", "It is slow"}, {"--close", "1", "--show", "1"},
	} {
		if _, said := run(2, "", append([]string{"finding", id}, args...)...); !strings.Contains(said, closeUsage) {
			t.Errorf("%q: %s", args, said)
		}
	}
	_, said := run(1, "", "finding", id, "--close", "1", "--file", "none.md", "--version", "1")
	holds(t, "no such file", said, `no such file or version "none.md"`)
	out, _ := run(0, "", "finding", id, "--show", "1")
	holds(t, "after the refusals", out, "— open (")

	run(0, "", "finding", id, "--close", "1", "--file", "it's.md", "--version", "1", "--why", "The cache settles it", "--request-key", "one")
	run(0, "", "finding", id, "--close", "1", "--file", "it's.md", "--version", "1", "--why", "The cache settles it", "--request-key", "one")
	run(1, "", "finding", id, "--close", "1", "--request-key", "two")
	run(0, "", "finding", id, "--close", "2", "--brief", "2")
	run(0, "", "finding", id, "--close", "3")
	run(0, "y", "file", "put", id, "it's.md", "--version", "1")
	shows := func(finding, want string) {
		t.Helper()
		out, _ := run(0, "", "finding", id, "--show", finding)
		if _, tail, _ := strings.Cut(out, "It is slow\n"); tail != want {
			t.Errorf("finding %s ends\n%s\nwant\n%s", finding, tail, want)
		}
	}
	shows("1", "\nClosed by operator: The cache settles it\nEvidence: it's.md version 1 (now version 2)\n   engine initiative file get "+id+" --version 1 -- 'it'\\''s.md'\n")
	shows("2", "\nClosed by operator: no reason was given\nEvidence: the brief, version 2\n   engine initiative brief "+id+" --version 2\n")
	shows("3", "\nClosed by operator: no reason was given\nEvidence: none was named\n")
	shows("4", "")
	run(0, "", "file", "rm", id, "it's.md")
	shows("1", "\nClosed by operator: The cache settles it\nEvidence: a document that is hidden now\n")

	// One that was closed without a record reads as it always did.
	old := control.InitiativeFinding{ID: 9, Text: "It is slow", By: "a6", At: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Closed: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)}
	got, err := findingText(control.InitiativeView{Item: control.Item{ID: "n5"}, Findings: []control.InitiativeFinding{old}})
	if want := "Finding 9 of n5 — closed 03 Jan 2026 (a6, 02 Jan 2026)\n\nIt is slow\n"; got != want || err != nil {
		t.Errorf("an old one: %q, %v", got, err)
	}
}

func TestADocumentIsMarkedSupersededAndUnmarked(t *testing.T) {
	t.Parallel()
	_, id, run := loadEnv(t)
	for _, args := range [][]string{
		{"supersede", id}, {"supersede", id, "a.md"}, {"supersede", id, "a.md", "--version", "1", "--by", "b.md", "--by-version", "1"},
		{"supersede", id, "a.md", "--version", "1", "--by", "b.md", "--why", "x"}, {"supersede", id, "a.md", "--by", "b.md", "--by-version", "1", "--why", "x"},
		{"supersede", id, "a.md", "--version", "1", "--by-version", "1", "--why", "x"}, {"supersede", id, "a.md", "--mark", "1", "--why", "x"},
		{"unsupersede", id, "a.md", "--mark", "1"}, {"unsupersede", id, "a.md", "--why", "x"}, {"unsupersede", id, "a.md", "--version", "1", "--why", "x"},
		{"superseded", id, "a.md"}, {"superseded"}, {"rm", id, "a.md", "--why", "x"},
	} {
		if _, said := run(2, "", append([]string{"file"}, args...)...); !strings.Contains(said, supersedeUsage) {
			t.Errorf("%q: %s", args, said)
		}
	}
	none, _ := run(0, "", "file", "superseded", id)
	holds(t, "without a mark", none, "No document was marked superseded.\n")
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		run(0, "x", "file", "put", id, name, "--about", "About "+name)
	}
	before, _ := run(0, "", "file", "list", id)
	index, _ := run(0, "", "load", id)
	mark := func(name, by string) []string {
		return []string{"file", "supersede", id, name, "--version", "1", "--by", by, "--by-version", "1", "--why", "It says more"}
	}
	out, _ := run(0, "", append(mark("a.md", "b.md"), "--request-key", "one")...)
	again, _ := run(0, "", append(mark("a.md", "b.md"), "--request-key", "one")...)
	holds(t, "marked", out, `"id": 1`, `"state": "current"`)
	if again != out {
		t.Errorf("the same request again: %s", again)
	}
	_, said := run(1, "", mark("a.md", "c.md")...)
	holds(t, "marked twice", said, "supersession 1 marks", "undo it first")
	loaded, _ := run(0, "", "load", id)
	holds(t, "loaded", loaded, "a.md — About a.md (version 1, ", ")\n      superseded by b.md version 1\n   b.md — ")
	run(0, "", mark("b.md", "c.md")...)
	run(0, "y", "file", "put", id, "c.md", "--version", "1")
	loaded, _ = run(0, "", "load", id)
	holds(t, "loaded with a chain", loaded, "superseded by b.md version 1, itself superseded: read c.md version 2\n", "superseded by c.md version 1 (now version 2)\n")
	listed, _ := run(0, "", "file", "list", id)
	holds(t, "listed", listed, "  superseded by b.md version 1, itself")
	js, _ := run(0, "", "file", "list", id, "--json")
	holds(t, "listed as JSON", js, `"superseded": {`, `"final": "c.md"`, `"why": "It says more"`)
	text, said := run(0, "", "file", "get", id, "a.md", "--version", "1")
	holds(t, "its own read", said, "a.md is version 1: to save over it, --version 1\nThis version is superseded by b.md version 1, itself superseded: read c.md version 2 (supersession 1, by operator: It says more)\n")
	if text != "x" {
		t.Errorf("a superseded document reads %q", text)
	}

	run(0, "", "file", "unsupersede", id, "b.md", "--mark", "2", "--why", "It does not")
	run(0, "", "file", "rm", id, "b.md")
	history, _ := run(0, "", "file", "superseded", id)
	holds(t, "the history", history, "1  a.md version 1, superseded by a hidden document — without effect while a document is hidden\n   It says more (operator, ",
		"2  a hidden document, superseded by c.md version 1 — undone\n", "   Undone: It does not (operator, ")
	run(0, "", "file", "restore", id, "b.md")
	run(0, "", "file", "unsupersede", id, "a.md", "--mark", "1", "--why", "It does not")
	after, _ := run(0, "", "file", "list", id)
	if !strings.HasPrefix(after, strings.Split(before, "b.md")[0]) || strings.Contains(after, "superseded") {
		t.Errorf("listed after the undo:\n%s\nbefore:\n%s", after, before)
	}
	loaded, _ = run(0, "", "load", id)
	if strings.Replace(loaded, "c.md (version 2", "c.md (version 1", 1) != index {
		t.Errorf("loaded after the undo:\n%s\nbefore:\n%s", loaded, index)
	}
	js, _ = run(0, "", "file", "superseded", id, "--json")
	holds(t, "the history as JSON", js, `"state": "undone"`, `"with": "b.md"`)
}

func TestMarksAreToldWithWhoMadeThem(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	got := marksText([]control.Supersession{{ID: 4, Name: "a\u202e.md", Version: 1, With: "b.md", WithVersion: 3, Why: "It says\nmore", By: "a6", Item: "t9", At: at, State: control.MarkOutdated}})
	const want = "4  a.md version 1, superseded by b.md version 3 — outdated: the document has a later version, which is not marked\n   It says more (a6 of t9, 02 Jan 2026)\n"
	if got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	closed := resolutionText("n5", &control.Resolution{By: "a6", Item: "t9", Why: "Done"})
	if closed != "\nClosed by a6 of t9: Done\nEvidence: none was named\n" {
		t.Errorf("closed: %q", closed)
	}
}
