package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// curates is what the initiative's session does in its rounds, in the order
// that the skill's curation reference gives. What it knows of an earlier part
// of a round, it reads from the state file on the server. The first time it is
// pointed to the next step, it stops once it has read, and its turn ends.
// @IN@ is the initiative, and @PLAN@ the plan that ends.
const curates = reactHead + `
get() { # the latest text of document $1, and its version
  text=$(engine initiative file get @IN@ "$1" 2> "$HOME/said") || return 1
  read -r version < "$HOME/said"
  version=${version##* }
}
brief() { # the same of the brief
  text=$(engine initiative brief @IN@)
  version=$(engine initiative load @IN@)
  version=${version#*(version }
  version=${version%%)*}
}
state() { # saves $1 as the round's state
  if get rounds/state.md; then set -- "$1" --version "$version"; fi
  text=$1; shift
  echo "$text" | engine initiative file put @IN@ rounds/state.md --about "What the round has reviewed, to carry on from" "$@"
}
# What the session adds to the document and to the brief.
document='Eviction by age: reads take 4 s (finding 1), not the 9 s of notes/old-run.md version 1.'
issue='Open: is eviction by size faster? Finding 2 says yes, finding 3 says no.'
case $2 in
*"initiative saved"*) engine initiative saved @IN@ --unchanged;;
*" is due, "*"(--kind next)"*)
  if ! get rounds/state.md; then
    engine initiative search @IN@ eviction
    brief; was=$version
    get notes/cache.md
    state "Read: brief $was, notes/cache.md $version."
    exit
  fi
  was=${text#*brief }; was=${was%%,*}
  had=${text#*cache.md }; had=${had%%.*}
  echo "$document" | engine initiative file put @IN@ notes/cache.md --version "$had" && echo "LOST A DOCUMENT EDIT"
  get notes/cache.md
  printf '%s\n%s\n' "$text" "$document" | engine initiative file put @IN@ notes/cache.md --version "$version"
  get notes/cache.md
  engine initiative finding @IN@ --close 1 --why "The design has it" --file notes/cache.md --version "$version"
  engine initiative file supersede @IN@ notes/old-run.md --version 1 --by notes/cache.md --by-version "$version" --why "Its host was busy"
  echo "$issue" | engine initiative brief @IN@ --file - --version "$was" && echo "LOST A BRIEF EDIT"
  brief
  printf '%s\n%s\n' "$text" "$issue" | engine initiative brief @IN@ --file - --version "$version"
  state "Reviewed: findings 1 to 3, notes/cache.md. Left: findings 2 and 3 disagree."
  version=$(engine plan show @PLAN@)
  version=${version#*'"version": '}
  engine plan edit @PLAN@ --version "${version%%,*}" --result "Eviction works" --lesson "Measure first"
  engine initiative ready @IN@ --kind next --summary "Next: the cache" --doc https://claude.ai/public/artifacts/d1;;
*" is due, "*)
  engine initiative search @IN@ eviction --include-superseded
  brief
  engine initiative finding @IN@ --close 4 --why "The brief has the decision" --brief "$version"
  get notes/cache.md
  engine initiative file supersede @IN@ notes/proposal.md --version 1 --by notes/cache.md --by-version "$version" --why "The operator decided"
  engine initiative file supersede @IN@ notes/size.md --version 1 --by notes/cache.md --by-version "$version" --why "Out of date"
  engine initiative file unsupersede @IN@ notes/size.md --mark 3 --why "Finding 2 still rests on it"
  state "Reviewed: everything. Left: findings 2 and 3 disagree."
  engine initiative ready @IN@ --kind review --summary "Settle size or age" --doc https://claude.ai/public/artifacts/d2;;
esac
`

// readsAfresh is what a new conversation does, which knows its kickoff alone:
// it loads the initiative, searches for its question, runs the command of the
// hit that the load says is about it, and then the one that a closed finding
// gives for its evidence. @FAR@ is an initiative of another repository.
const readsAfresh = `#!/bin/sh
engine() { ` + engineProcessVar + `=1 '@ENGINE@' "$@"; }
follow() { while IFS= read -r line; do case $line in "   engine initiative file get "*notes/cache.md) echo "$line"; eval "$line";; esac; done; }
echo "kickoff: $1"
echo "== load"; engine initiative load @IN@
echo "== search"; engine initiative search @IN@ eviction age --limit 5 > "$HOME/found"; cat "$HOME/found"
echo "== sources"; follow < "$HOME/found"
echo "== evidence"; engine initiative finding @IN@ --show 1 > "$HOME/found"; cat "$HOME/found"; follow < "$HOME/found"
echo "== dispute"; engine initiative finding @IN@ --show 2; engine initiative finding @IN@ --show 3
echo "== original"; engine initiative file get @IN@ notes/old-run.md --version 1
echo "== far"; engine initiative search @FAR@ eviction
echo "== end"
`

// curated is an initiative with what sessions left on it: a design, a
// proposal, old and disputed measurements, a raw file, and four findings.
type curated struct {
	*keptServer
	in, plan string
}

func newCurated(t *testing.T) *curated {
	t.Helper()
	c := &curated{keptServer: newKeptServer(t)}
	c.made("", "repo", "add", "--title", "Demo", "--slug", "o/demo", "--remote", c.remote())
	c.in = c.made("Be fast. Decided: evict by age.\n", "init", "create", "--repo", "demo", "--word", "goal", "--title", "Reach the goal", "--brief-file", "-")
	c.plan = c.made("What it does", "plan", "create", "--repo", "demo", "--word", "index", "--title", "Do index", "--initiative", c.in, "--body-file", "-")
	c.made("", "repo", "add", "--title", "Far", "--slug", "o/far", "--remote", "git@example.test:o/far.git")
	far := c.made("A far eviction.", "init", "create", "--repo", "far", "--word", "far", "--title", "Far", "--brief-file", "-")
	for _, d := range [][3]string{
		{"notes/cache.md", "How the cache works", "The cache holds 1 GB.\n"},
		{"notes/proposal.md", "A proposal for the cache", "Proposal: eviction by size.\n"},
		{"notes/old-run.md", "The first run", "With eviction by age, reads take 9 s.\n"},
		{"notes/size.md", "A run by size", "With eviction by size, reads take 3 s on box.\n"},
	} {
		c.run(d[2], "init", "file", "put", c.in, d[0], "--about", d[1])
	}
	c.run(strings.Repeat("Much else.\n", 20000)+"An eviction by age at 12:04.\n", "init", "file", "put", c.in, "raw/bench.txt")
	for _, text := range []string{"Reads take 4 s with eviction by age", "Eviction by size is faster: notes/size.md version 1", "Eviction by size is slower on a cold cache", "The operator chose eviction by age"} {
		c.run("", "init", "finding", c.in, text)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("@ENGINE@", self, "@IN@", c.in, "@PLAN@", c.plan, "@FAR@", far)
	writeExec(t, filepath.Join(c.home, "react"), fill.Replace(curates))
	writeExec(t, filepath.Join(c.home, "afresh"), fill.Replace(readsAfresh))
	return c
}

// until has the session's loop look until ok.
func (c *curated) until(what string, ok func() bool) {
	c.t.Helper()
	c.eventually(what, func() bool {
		c.run("", "initiative", "session", "open", c.in)
		time.Sleep(300 * time.Millisecond)
		return ok()
	})
}

// ready waits until round n invites the operator.
func (c *curated) ready(n int) {
	c.t.Helper()
	c.until(fmt.Sprintf("round %d", n), func() bool {
		r := c.round(c.in)
		return r != nil && r.Number == n && !r.Ready.IsZero()
	})
}

// open are the numbers of the findings that are open.
func (c *curated) open() (ids []int) {
	c.t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(c.run("", "initiative", "show", c.in, "--json")), &out); err != nil || out.Initiative == nil {
		c.t.Fatalf("show: %v", err)
	}
	for _, f := range out.Initiative.Findings {
		if f.Closed.IsZero() {
			ids = append(ids, f.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// holds checks that text has each of want.
func holds(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

// An initiative's session curates in a next step that is interrupted while
// others edit, and then in a re-evaluation. After a restart of the server, a
// conversation that saw none of it finds the decision and its evidence.
func TestRoundsCurateWhatAFreshConversationThenRecovers(t *testing.T) {
	t.Parallel()
	c := newCurated(t)
	defer func() {
		if t.Failed() {
			t.Logf("typed %q\nreacted %s\nbegan %s\nstderr %s", c.lines("typed"), strings.Join(c.lines("reacted"), "\n"), strings.Join(c.lines("began"), "\n"), c.stderr.String())
		}
	}()
	c.indexed(c.in, "eviction")
	c.run("", "initiative", "session", "open", c.in)

	// The next step stops once it has read. Others edit what it read, and its
	// window dies. It carries on from its state file, and keeps their edits.
	c.run("", "plan", "approve", c.plan)
	c.run("", "drop", c.plan, "--why", "done another way")
	stateFile := func() bool { return strings.Contains(c.run("", "init", "file", "list", c.in), "rounds/state.md") }
	c.until("the state file", stateFile)
	c.run("The cache holds 2 GB.\n", "init", "file", "put", c.in, "notes/cache.md", "--version", "1")
	version := c.initiativeVersion()
	c.run("Be fast, and cheap. Decided: evict by age.\n", "init", "brief", c.in, "--file", "-", "--version", fmt.Sprint(version))
	check(t, slices.Equal(c.open(), []int{1, 2, 3, 4}), "an interrupted round closed a finding: %v", c.open())
	c.tmux("kill-window", "-t", c.window(c.in))
	c.ready(1)
	c.afterTheNextStep()

	// The re-evaluation also looks at older decisions and proposals, and undoes
	// a mark that it should not have made.
	c.run("", "initiative", "round", c.in, "--review")
	c.ready(2)
	c.afterTheReview()

	// The conversation is gone with its window, and the server starts again.
	c.run("", "initiative", "session", "close", c.in)
	c.eventually("the close", func() bool { return len(c.session(c.in).Left) == 0 })
	c.restart(func() {
		if err := os.Rename(filepath.Join(c.home, "afresh"), filepath.Join(c.home, "begin")); err != nil {
			t.Fatal(err)
		}
	})
	c.indexed(c.in, "eviction")
	launched := len(c.lines("launched"))
	c.run("", "initiative", "session", "open", c.in)
	c.eventually("the reader", func() bool { return slices.Contains(c.lines("began"), "== end") })
	if now := c.lines("launched"); len(now) != launched+1 || flagOf(now[launched], "--resume") != "" {
		t.Errorf("the reader is no new conversation: %q", now)
	}
	c.recovered(strings.Join(c.lines("began"), "\n") + "\n")
}

func (c *curated) initiativeVersion() int {
	c.t.Helper()
	return c.call(c.t, control.Request{Op: control.OpInitiative, ID: c.in}).Initiative.Item.Version
}

// afterTheNextStep checks what the first round curated, and that doing it again
// changes nothing.
func (c *curated) afterTheNextStep() {
	t := c.t
	t.Helper()
	reacted := strings.Join(c.lines("reacted"), "\n")
	check(t, !strings.Contains(reacted, "LOST A"), "a save went over another's edit: %s", reacted)
	holds(t, "the refused save", reacted, "+ The cache holds 2 GB.")
	typed := strings.Join(c.lines("typed"), "\n")
	check(t, strings.Count(typed, "prepare the round as the rounds reference says") == 2, "the round was not pointed to again: %s", typed)
	holds(t, "the document", c.run("", "init", "file", "get", c.in, "notes/cache.md"), "The cache holds 2 GB.", "reads take 4 s (finding 1)")
	holds(t, "the brief", c.run("", "init", "brief", c.in), "and cheap", "Finding 2 says yes, finding 3 says no.")
	check(t, slices.Equal(c.open(), []int{2, 3, 4}), "open are %v", c.open())
	found := c.indexed(c.in, "eviction", "reads").names()
	check(t, slices.Contains(found, "document notes/size.md") && !slices.Contains(found, "document notes/old-run.md"), "found %q", found)

	history := c.run("", "updates", c.in)
	holds(t, "a second close", c.refusal("init", "finding", c.in, "--close", "1", "--file", "notes/cache.md", "--version", "3"), "already closed")
	holds(t, "a second mark", c.refusal("init", "file", "supersede", c.in, "notes/old-run.md", "--version", "1", "--by", "notes/cache.md", "--by-version", "3", "--why", "Again"), "already: undo it first")
	check(t, c.run("", "updates", c.in) == history, "a refused repeat left a trace")
	c.invitedOnce("Next: the cache")
}

// afterTheReview checks what the second round curated.
func (c *curated) afterTheReview() {
	t := c.t
	t.Helper()
	check(t, slices.Equal(c.open(), []int{2, 3}), "the dispute is not what is open: %v", c.open())
	holds(t, "finding 4", c.run("", "init", "finding", c.in, "--show", "4"), "The brief has the decision", "Evidence: the brief,")
	index := c.run("", "init", "load", c.in)
	check(t, strings.Count(index, "superseded by notes/cache.md version 3") == 2, "the index has other labels:\n%s", index)
	holds(t, "the marks", c.run("", "init", "file", "superseded", c.in), "The operator decided", "Undone: Finding 2 still rests on it")
	found := c.indexed(c.in, "eviction", "size").names()
	check(t, slices.Contains(found, "document notes/size.md") && !slices.Contains(found, "document notes/proposal.md"), "found %q", found)
	c.invitedOnce("Settle size or age")
}

// invitedOnce checks that the operator has had one message since it was last
// asked: the invitation to the round that says summary.
func (c *curated) invitedOnce(summary string) {
	c.t.Helper()
	sent := c.messages()
	if len(sent) != 1 || !strings.Contains(fmt.Sprint(sent[0].Body), summary) {
		c.t.Errorf("the operator was sent %v, want the invitation alone", sent)
	}
	if text := c.run("", "inbox", "--operator"); strings.Contains(text, c.in) {
		c.t.Errorf("the operator's inbox has curation in it: %s", text)
	}
}

// recovered checks what the fresh conversation printed.
func (c *curated) recovered(text string) {
	t := c.t
	t.Helper()
	part := func(name string) string {
		_, rest, _ := strings.Cut(text, "== "+name+"\n")
		out, _, _ := strings.Cut(rest, "\n== ")
		return out
	}
	load, search := part("load"), part("search")
	holds(t, "the load", load, "Decided: evict by age.", "notes/cache.md — How the cache works (version 3", "superseded by notes/cache.md version 3")
	check(t, !strings.Contains(load, "reads take 4 s"), "the load has a document's text:\n%s", load)
	holds(t, "the search", search, "document notes/cache.md", "document raw/bench.txt", "An eviction by age at 12:04.")
	check(t, !strings.Contains(search, "notes/old-run.md\n") && len(load)+len(search) < 6000, "the search has %d bytes:\n%s", len(search), search)
	holds(t, "the sources", part("sources"), "Eviction by age: reads take 4 s (finding 1), not the 9 s of notes/old-run.md version 1.", "The cache holds 2 GB.")
	holds(t, "the evidence", part("evidence"), "closed ", "The design has it", "Evidence: notes/cache.md version 3\n", "Eviction by age: reads take 4 s")
	dispute := part("dispute")
	check(t, strings.Count(dispute, " — open (") == 2, "the dispute is settled:\n%s", dispute)
	holds(t, "the dispute", dispute, "is faster: notes/size.md version 1", "is slower on a cold cache")
	holds(t, "the original", part("original"), "reads take 9 s.", "superseded by notes/cache.md version 3")
	check(t, !strings.Contains(text, "A far eviction."), "another repository's brief was read")
	holds(t, "the search of another repository's initiative", part("far"), "is outside this execution's scope")
}
