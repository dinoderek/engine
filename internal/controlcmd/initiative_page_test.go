package controlcmd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

func TestPageCommandsBecomeRequests(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "page.md")
	if err := os.WriteFile(file, []byte("Half the time\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, piped, path, none := "Half the time\n", "Piped\n", "docs/speed.md", ""
	for line, want := range map[string]pageCommand{
		"page n1":                      {Request: control.Request{Op: control.OpPage}},
		"page n1 --version 2 --json":   {Request: control.Request{Op: control.OpPage, Version: 2}, json: true},
		"page n1 --write":              {Request: control.Request{Op: control.OpPage}, write: true},
		"page --write n1":              {Request: control.Request{Op: control.OpPage}, write: true},
		"page n1 --path docs/speed.md": {Request: control.Request{Op: control.OpPageEdit, Change: &control.InitiativeChange{Path: &path}}},
		"page n1 --path=":              {Request: control.Request{Op: control.OpPageEdit, Change: &control.InitiativeChange{Path: &none}}},
		"page n1 --file " + file + " --version 3 --path docs/speed.md": {Request: control.Request{Op: control.OpPageEdit, Version: 3, Change: &control.InitiativeChange{Path: &path, Text: &text}}},
		"page n1 --file -":              {Request: control.Request{Op: control.OpPageEdit, Change: &control.InitiativeChange{Text: &piped}}},
		"rules n1 All in docs/rules.md": {Request: control.Request{Op: control.OpRules, Body: "All in docs/rules.md"}},
		"rules n1 -":                    {Request: control.Request{Op: control.OpRules, Body: "Piped\n"}},
		"close n1":                      {Request: control.Request{Op: control.OpClose, Change: &control.InitiativeChange{}}},
		"close n1 --yes":                {Request: control.Request{Op: control.OpClose, Change: &control.InitiativeChange{Yes: true}}},
		"close --yes n1":                {Request: control.Request{Op: control.OpClose, Change: &control.InitiativeChange{Yes: true}}},
		"reopen n1":                     {Request: control.Request{Op: control.OpInitiativeReopen}},
	} {
		want.ID = "n1"
		got, err := parsePage(strings.Fields(line), strings.NewReader("Piped\n"))
		if (got.Key != "") != (want.Op != control.OpPage) {
			t.Errorf("%s: the key is %q", line, got.Key)
		}
		got.Key = ""
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{"page", "page n1 n2", "page n1 --version 0", "page n1 --write --json", "page n1 --write --path a.md", "page n1 --write --version 2", "page n1 --path a.md --json",
		"page n1 --path a.md --version 2", "page n1 --request-key k", "page n1 --yes", "page n1 --file " + file + ".none", "rules n1", "rules n1 --yes", "close", "close n1 now", "reopen n1 --yes"} {
		if got, err := parsePage(strings.Fields(line), strings.NewReader("")); err == nil {
			t.Errorf("%q parsed as %+v", line, got)
		}
	}
}

func TestAnInitiativeIsClosedAndReopenedThroughTheCLI(t *testing.T) {
	t.Parallel()
	e, _, in, _, _ := keptEnv(t)
	says(t, e, 1, "page", in)
	says(t, e, 2, "close")
	holds(t, "a path", says(t, e, 0, "page", in, "--path", "docs/speed.md"), "page path: docs/speed.md")
	holds(t, "show", says(t, e, 0, "show", in), "docs/speed.md — no text yet")
	e.In = strings.NewReader("Half the time\n")
	holds(t, "a text", says(t, e, 0, "page", in, "--file", "-"), "page replaced: 3 words (version 1)")
	if got := says(t, e, 0, "page", in); got != "Half the time\n" {
		t.Errorf("the page reads %q", got)
	}
	holds(t, "--json", says(t, e, 0, "page", in, "--json"), `"hashes": [`, `"path": "docs/speed.md"`)
	holds(t, "a refused word", func() string {
		e.In = strings.NewReader("By engine\n")
		return says(t, e, 1, "page", in, "--file", "-", "--version", "1")
	}(), `"engine" on line 1 (the word engine)`)

	holds(t, "a refused close", says(t, e, 1, "close", in), "has not said that every lasting rule", "--yes")
	holds(t, "rules", says(t, e, 0, "rules", in, "In docs/caching.md"), "Recorded for "+in)
	holds(t, "show", says(t, e, 0, "show", in), "Page for people without engine\n   docs/speed.md — version 1, 3 words", "Lasting rules, in the permanent docs (operator", "In docs/caching.md")
	command(t, e, "initiative", "finding", in, "It is slow")
	holds(t, "the close", says(t, e, 0, "close", in, "--yes"), "In spite of: findings still open: 1", in+" is closed.", "docs/speed.md goes once you approve and run", "Its session says of the lasting rules: In docs/caching.md")
	holds(t, "show", says(t, e, 0, "show", in), "Closed ", "removes its page, once you approve and run it")
	holds(t, "the reopening", says(t, e, 0, "reopen", in), in+" is open.", "docs/speed.md stays", "engine initiative session open "+in)
}

func TestShowSaysInSpiteOfWhatAnInitiativeWasClosed(t *testing.T) {
	t.Parallel()
	got := pageText(control.InitiativeView{Closed: &control.Closing{Spite: []string{"findings still\nopen: 4"}}})
	holds(t, "a close", got, "In spite of: findings still open: 4\n")
	if strings.Contains(got, "removes") || pageText(control.InitiativeView{}) != "" {
		t.Errorf("what it does not have: %q", got)
	}
}

// pageCase is a repository whose worktree the page is written in.
type pageCase struct {
	t   *testing.T
	e   Env
	in  string
	dir string
}

const pageFileName = "docs/speed.md"

// newPageCase has a page of one text, in a repository that lacks it. It
// changes the working directory, so its tests are not parallel.
func newPageCase(t *testing.T) *pageCase {
	t.Helper()
	c := &pageCase{t: t, dir: t.TempDir()}
	c.e, _, c.in, _, _ = keptEnv(t)
	t.Chdir(c.dir)
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_SYSTEM": os.DevNull, "GIT_AUTHOR_NAME": "A", "GIT_AUTHOR_EMAIL": "a@example.test", "GIT_COMMITTER_NAME": "A", "GIT_COMMITTER_EMAIL": "a@example.test"} {
		t.Setenv(name, value)
	}
	c.git("init", "--quiet", "-b", "main")
	c.git("commit", "--quiet", "--allow-empty", "-m", "Start")
	c.page(0, "One\nTwo\nThree\n")
	says(t, c.e, 0, "page", c.in, "--path", pageFileName)
	return c
}

func (c *pageCase) git(args ...string) string {
	c.t.Helper()
	out, err := session.Exec("git", append([]string{"-C", c.dir}, args...)...)
	if err != nil {
		c.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(out)
}

// page replaces version of the page with text.
func (c *pageCase) page(version int, text string) {
	c.t.Helper()
	c.e.In = strings.NewReader(text)
	args := []string{"page", c.in, "--file", "-"}
	if version > 0 {
		args = append(args, "--version", string(rune('0'+version)))
	}
	says(c.t, c.e, 0, args...)
}

func (c *pageCase) file() string {
	c.t.Helper()
	b, err := os.ReadFile(filepath.Join(c.dir, pageFileName))
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}

// commit commits text as the page's file, or its removal when text is "".
func (c *pageCase) commit(text string) {
	c.t.Helper()
	path := filepath.Join(c.dir, pageFileName)
	if text == "" {
		c.git("rm", "--quiet", pageFileName)
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			c.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			c.t.Fatal(err)
		}
		c.git("add", pageFileName)
	}
	c.git("commit", "--quiet", "-m", "Change the page")
}

// write writes the page and checks the file, and how many findings there are.
func (c *pageCase) write(what string, findings int, want ...string) {
	c.t.Helper()
	holds(c.t, what, says(c.t, c.e, 0, "page", c.in, "--write"), want...)
	if got, page := c.file(), says(c.t, c.e, 0, "page", c.in); got != page {
		c.t.Errorf("%s: the file holds %q, want %q", what, got, page)
	}
	if got := len(c.findings()); got != findings {
		c.t.Errorf("%s: %d findings, want %d: %q", what, got, findings, c.findings())
	}
}

// findings are the open findings, the newest first.
func (c *pageCase) findings() []string {
	c.t.Helper()
	var out []string
	for _, f := range command(c.t, c.e, "initiative", "show", c.in, "--json").Initiative.Findings {
		out = append([]string{f.Text}, out...)
	}
	return out
}

func TestThePageIsWrittenWhereItDiffers(t *testing.T) {
	c := newPageCase(t)
	c.write("the first write", 0, "Wrote docs/speed.md (version 1 of the page). Commit it.")
	c.write("again, before the commit", 0, "holds the page already")
	c.commit(c.file())
	c.write("again, after the commit", 0, "holds the page already")
	c.page(1, "One\nTwo and a half\nThree\n")
	sub := filepath.Join(c.dir, "docs")
	c.t.Chdir(sub) // from anywhere in the worktree
	c.write("the next text", 0, "version 2 of the page")
	c.commit(c.file())
	if got := c.git("status", "--porcelain"); got != "" {
		t.Errorf("the worktree is not clean: %s", got)
	}
}

func TestSomeoneElsesChangeIsRecordedBeforeThePageIsWritten(t *testing.T) {
	c := newPageCase(t)
	// A file that was there before the page.
	c.commit("Not engine's\n")
	c.write("a file that was there", 1, "recorded as finding")
	holds(t, "the finding", c.findings()[0], "was there before the page", "+ Not engine's", "git show "+c.git("log", "-1", "--format=%h")+":docs/speed.md")
	c.write("again, not yet committed", 1, "holds the page already")
	c.commit(c.file())
	c.write("again, committed", 1, "holds the page already")

	// A changed line, while the page has a new text too.
	c.commit("One\nTwo, by hand\nThree\n")
	c.page(1, "One\nTwo and a half\nThree\n")
	c.write("a changed line", 2, "recorded as finding")
	if got := c.findings()[0]; !strings.HasSuffix(got, "\n- Two\n+ Two, by hand") || !strings.Contains(got, "since version 1") {
		t.Errorf("the finding: %q", got)
	}
	c.commit(c.file())

	// An earlier text brought back is a change too, and so is a removal.
	c.commit("One\nTwo\nThree\n")
	c.write("an earlier text", 3, "recorded as finding")
	c.commit(c.file())
	c.commit("")
	c.write("a removal", 4, "recorded as finding")
	holds(t, "the finding", c.findings()[0], "The page docs/speed.md was removed in commit ")
	c.commit(c.file())

	// Someone who wrote what the page now says changed nothing.
	c.page(2, "The same\n")
	c.commit("The same\n")
	c.write("the same text", 4, "holds the page already")
}

func TestAPageThatGoesBackToAnEarlierTextIsNoOnesChange(t *testing.T) {
	c := newPageCase(t)
	for version, text := range []string{"One\n", "Two\n", "One\n"} {
		c.page(version+1, text)
		c.write("the next text", 0, "Wrote")
		c.commit(c.file())
	}
	c.page(4, "Two\n")
	c.commit("By hand\n")
	c.write("a change by hand", 1, "recorded as finding")
	holds(t, "the finding", c.findings()[0], "since version 4", "- One\n+ By hand")
}

// Two plans of an initiative end side by side, and the second takes the first
// one's file where the two conflict, as its kickoff says.
func TestAPageAnotherPlanWroteMeanwhileIsNoOnesChange(t *testing.T) {
	for name, byHand := range map[string]bool{"another plan's text": false, "a change by hand after it": true} {
		t.Run(name, func(t *testing.T) {
			c := newPageCase(t)
			c.write("the first plan", 0, "Wrote")
			c.commit(c.file())
			c.git("branch", "second")
			c.page(1, "The other plan's\n")
			c.write("the other plan", 0, "Wrote")
			c.commit(c.file())
			findings := 0
			if byHand {
				findings = 1
				c.commit("By hand\n")
			}
			c.page(2, "The second plan's\n")
			c.git("checkout", "--quiet", "second")
			c.write("the second plan", 0, "Wrote")
			c.commit(c.file())
			if _, err := session.Exec("git", "-C", c.dir, "merge", "--quiet", "main"); err == nil {
				t.Fatal("the merge does not conflict")
			}
			c.git("checkout", "--quiet", "--theirs", pageFileName)
			c.git("commit", "--quiet", "-am", "Merge main")
			c.write("after the merge", findings, "version 3 of the page")
		})
	}
}

func TestAChangeWhoseFindingIsOpenIsNotRecordedAgain(t *testing.T) {
	c := newPageCase(t)
	c.commit("By hand\n")
	c.write("the first write", 1, "recorded as finding")
	c.git("checkout", "--quiet", "--", ".")
	c.write("a write after the first was lost", 1, "is recorded already, as finding 1")
}

func TestAPageThatCannotBeRecordedOrReplacedIsNotWritten(t *testing.T) {
	c := newPageCase(t)
	path := filepath.Join(c.dir, pageFileName)
	c.commit("Kept\n")
	if err := os.WriteFile(path, []byte("Not committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	holds(t, "an uncommitted change", says(t, c.e, 1, "page", c.in, "--write"), "changes that are not committed")
	c.git("checkout", "--quiet", "--", ".")
	for range control.OpenFindings {
		command(t, c.e, "initiative", "finding", c.in, "It is slow")
	}
	holds(t, "no room for the finding", says(t, c.e, 1, "page", c.in, "--write"), "is not recorded, so the page is not written")
	if got := c.file(); got != "Kept\n" {
		t.Errorf("the file was written over: %q", got)
	}

	// Nothing is written through a link, in or out of the repository.
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("Outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.git("rm", "--quiet", pageFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	holds(t, "a link", says(t, c.e, 1, "page", c.in, "--write"), "is no regular file")
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	holds(t, "a linked directory", says(t, c.e, 1, "page", c.in, "--write"), "docs is a link or a file, not a directory")
	if entries, err := os.ReadDir(filepath.Dir(outside)); err != nil || len(entries) != 1 {
		t.Errorf("the write left the repository: %v, %v", entries, err)
	}

	says(t, c.e, 0, "page", c.in, "--path=")
	holds(t, "no page", says(t, c.e, 0, "page", c.in, "--write"), "keeps no page: nothing to write")
	t.Chdir(t.TempDir())
	says(t, c.e, 0, "page", c.in, "--path", pageFileName)
	holds(t, "outside a repository", says(t, c.e, 1, "page", c.in, "--write"), "not a git repository")
}

func TestALongChangeIsCutToAFindingsLength(t *testing.T) {
	t.Parallel()
	if got := cut(" "+strings.Repeat("é", 10)+" ", 10); got != strings.Repeat("é", 10) {
		t.Errorf("one that fits: %q", got)
	}
	if got := cut(strings.Repeat("é", 11), 10); got != strings.Repeat("é", 9)+"…" {
		t.Errorf("a longer one: %q", got)
	}
	if got := changedLines("a\nb\nc\nd\n", "a\nx\nc\ny\nd\n"); got != "- b\n- c\n+ x\n+ c\n+ y\n" {
		t.Errorf("the changed lines: %q", got)
	}
}
