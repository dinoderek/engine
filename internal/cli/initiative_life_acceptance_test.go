package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// lifeGH is a gh whose PRs are the files of $HOME/prs, each naming its branch
// in the repository @REMOTE@. A merge squashes the branch onto main there.
const lifeGH = `#!/bin/sh
g() { git -C '@REMOTE@' "$@"; }
pr=$HOME/prs/$3
case "$1 $2" in
"pr view")
  read -r branch < "$pr" || exit 1
  state=OPEN; commit=
  [ ! -f "$pr.merged" ] || { state=MERGED; read -r commit < "$pr.merged"; }
  printf '{"number":%s,"state":"%s","headRefOid":"%s","headRefName":"%s","baseRefName":"main","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","title":"Change","body":"","statusCheckRollup":[],"mergeCommit":{"oid":"%s"}}\n' \
    "$3" "$state" "$(g rev-parse "refs/heads/$branch")" "$branch" "$commit";;
"pr merge")
  read -r branch < "$pr" || exit 1
  commit=$(g commit-tree "$(g merge-tree --write-tree main "$branch")" -p main -m "Change") && g update-ref refs/heads/main "$commit" && echo "$commit" > "$pr.merged";;
"pr list") echo '[]';;
"api repos/"*/compare/*)
  span=${2##*/compare/}
  printf '{"base":"%s","behind":%s}\n' "$(g rev-parse "${span%%...*}")" "$(g rev-list --count "${span##*...}..${span%%...*}")";;
api*activity*) echo '[]';;
api*runs*) echo '{"workflow_runs":[]}';;
esac
`

// lifeBegin is what a task's session does about its kickoff: it records what it
// found, tries what is not its to do, writes the page if it is told to and else
// removes it, has its PR merged and leaves. @ENGINE@ and @IN@ are as in lifeReact.
const lifeBegin = `#!/bin/sh
engine() { ` + engineProcessVar + `=1 '@ENGINE@' "$@"; }
try() { tries=0; until "$@"; do tries=$((tries+1)); [ $tries -lt 100 ] || exit 1; sleep 0.1; done; }
case $1 in *"server executor"*" t"[0-9]*) ;; *) exit;; esac
t=t${1#*"server executor mode for t"}
t=${t%%[!t0-9]*}
case $1 in
*"engine initiative page @IN@ --write"*)
  try engine initiative finding @IN@ "Found by $t"
  engine plan create --repo demo --word mine --title Mine --initiative @IN@ && echo "MADE A PLAN"
  engine initiative close @IN@ --yes && echo "CLOSED IT"
  try engine initiative page @IN@ --write;;
*) git rm -q docs/speed.md;;
esac
git add -A . && git commit -q -m "Change" && git push -q origin HEAD || exit 1
git branch --show-current > "$HOME/prs/${t#t}"
url=https://github.com/o/demo/pull/${t#t}
review() {
  version=$(engine task show "$t") || return 1
  version=${version#*'"version": '}
  engine task state "$t" --version "${version%%,*}" --state in-review --pr "$url"
}
try review
try engine task merge-ready "$t" --pr "$url" --head "$(git rev-parse HEAD)" --method squash --verdict APPROVED --result "Built by $t"
until engine task cleaned "$t"; do sleep 0.2; done 2>/dev/null
exit 1 # its session ends
`

// lifeReact is what the initiative's session does about a line. A round's
// document names its number, and @FIRST@ is the first plan it proposes.
const lifeReact = `#!/bin/sh
engine() { ` + engineProcessVar + `=1 '@ENGINE@' "$@"; }
transcript=$HOME/.claude/projects/$1.jsonl
event() { printf '{"session_id":"%s","hook_event_name":"%s","transcript_path":"%s","prompt":"%s"}' "$1" "$2" "$transcript" "$3"; }
[ -z "$ENGINE_ATTEMPT_ID" ] || [ -e "$transcript" ] || : > "$transcript"
case $2 in
/compact) for e in PreCompact PostCompact; do event "$1" "$e" | engine hook conversation --harness claude; done; exit;;
esac
printf '{"type":"user","sessionId":"%s","timestamp":"%s","promptSource":"typed","message":{"role":"user","content":"%s"}}\n' "$1" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$2" >> "$transcript"
event "$1" UserPromptSubmit "$2" | engine hook prompt --harness claude
case $2 in
*"initiative saved"*) engine initiative saved @IN@ --unchanged;;
*" is due, "*"review"*)
  echo "Reads take half the time." | engine initiative page @IN@ --path docs/speed.md --file -
  engine initiative ready @IN@ --kind review --summary "Index first" --doc https://claude.ai/public/artifacts/d1;;
*" is due, "*)
  version=$(engine plan show @FIRST@)
  version=${version#*'"version": '}
  engine plan edit @FIRST@ --version "${version%%,*}" --result "Twice as fast" --lesson "Measure first"
  echo "Reads take a third of the time." | engine initiative page @IN@ --file - --version 1
  engine initiative ready @IN@ --kind next --summary "Next: the cache" --doc https://claude.ai/public/artifacts/d2;;
*"go ahead with it"*)
  tries=0
  until engine plan approve @FIRST@ --quote "go ahead with it"; do tries=$((tries+1)); [ $tries -lt 100 ] || exit 1; done;;
esac
`

// life is one initiative from its creation to its close.
type life struct {
	*keptServer
	in string
}

func newLife(t *testing.T) *life {
	t.Helper()
	k := newKeptServer(t)
	l := &life{keptServer: k}
	remote := k.remote()
	k.made("", "repo", "add", "--title", "Demo", "--slug", "o/demo", "--remote", remote)
	if err := os.MkdirAll(filepath.Join(k.home, "prs"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(k.tools, "gh"), strings.ReplaceAll(lifeGH, "@REMOTE@", l.dir))
	// A page is there already, which engine did not write.
	l.git("commit", "-q", "--allow-empty", "-m", "More")
	l.commits("By hand: reads are slow.\n")
	return l
}

func (l *keptServer) git(args ...string) string {
	l.t.Helper()
	cmd := engineCommand(l.t.Context(), l.t, l.home)
	cmd.Path, cmd.Args = filepath.Join(l.tools, "git"), append([]string{"git", "-C", l.dir}, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		l.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// commits commits text as the page on the default branch, as a person would.
func (l *life) commits(text string) {
	l.t.Helper()
	l.git("reset", "-q", "--hard")
	if err := os.MkdirAll(filepath.Join(l.dir, "docs"), 0o755); err != nil {
		l.t.Fatal(err)
	}
	writeFile(l.t, filepath.Join(l.dir, "docs", "speed.md"), text)
	l.git("add", "docs")
	l.git("commit", "-q", "-m", "Say how fast it is")
}

// plan is a plan of one task, in initiative if it is not "".
func (l *life) plan(word, initiative string) (plan, task string) {
	l.t.Helper()
	args := []string{"plan", "create", "--repo", "demo", "--word", word, "--title", "Do " + word, "--body-file", "-"}
	if initiative != "" {
		args = append(args, "--initiative", initiative)
	}
	plan = l.made("What it does", args...)
	return plan, l.made("## Outcome\nFaster\n## Tests\nProve it", "task", "create", "--repo", "demo", "--plan", plan, "--word", "build", "--title", "Build "+word, "--body-file", "-")
}

// builds waits until the task of an approved plan ran, merged and ended it.
func (l *life) builds(plan, task string) {
	l.t.Helper()
	l.passes("the start of "+task, task, func(t control.Item) bool { return t.Attempt != "" })
	l.eventually("the PR of "+task, func() bool {
		var out control.Response
		err := json.Unmarshal([]byte(l.run("", "merge-queue", "demo")), &out)
		return err == nil && len(out.Queue) == 1
	})
	// A queued merge runs at the start of the pass. Restart once to bring
	// it forward, then leave the host call alone: interrupting it can defer
	// the next eligible queue check beyond the fixture deadline.
	l.restart(func() {})
	l.pollUntil("the end of "+plan, 100*time.Millisecond, func() bool {
		return l.pollItem(plan).State == "done"
	})
	if p := l.item(plan); p.State != "done" {
		l.t.Fatalf("CLI did not confirm the end of %s: %+v", plan, p)
	}
}

// readied waits until round n invites the operator.
func (l *life) readied(n int, kind string) {
	l.t.Helper()
	l.eventually("round "+string(rune('0'+n)), func() bool {
		l.run("", "initiative", "session", "open", l.in) // the loop looks at once
		time.Sleep(300 * time.Millisecond)
		r := l.round(l.in)
		return r != nil && r.Number == n && !r.Ready.IsZero()
	})
	if r := l.round(l.in); r.Kind != kind {
		l.t.Errorf("round %d: %+v, want one of the kind %s", n, r, kind)
	}
}

// says checks that a command prints each of want.
func (l *life) says(args []string, want ...string) {
	l.t.Helper()
	text := l.run("", args...)
	for _, w := range want {
		if !strings.Contains(text, w) {
			l.t.Errorf("engine %s lacks %q:\n%s", strings.Join(args, " "), w, text)
		}
	}
}

// refused checks that the operator's command fails, and says each of want.
func (l *life) refused(args []string, want ...string) {
	l.t.Helper()
	cmd := engineCommand(l.t.Context(), l.t, l.home, args...)
	cmd.Env = append(cmd.Env, "ENGINE_SERVER_URL="+l.url())
	out, err := cmd.CombinedOutput()
	if err == nil {
		l.t.Errorf("engine %s was not refused", strings.Join(args, " "))
	}
	for _, w := range want {
		if !strings.Contains(string(out), w) {
			l.t.Errorf("engine %s lacks %q:\n%s", strings.Join(args, " "), w, out)
		}
	}
}

// One initiative goes through its whole life: it takes in a plan that has
// ended, is re-evaluated, has a plan approved in its session, which finds
// something and refreshes the page, proposes a next step, survives the loss of
// its session, and is closed, which removes the page.
func TestAnInitiativeIsCarriedFromItsCreationToItsClose(t *testing.T) {
	t.Parallel()
	l := newLife(t)
	defer func() {
		if t.Failed() {
			t.Logf("typed %q\nbegan %s\nreacted %s\nstderr %s", l.lines("typed"), strings.Join(l.lines("began"), "\n"), strings.Join(l.lines("reacted"), "\n"), l.stderr.String())
			t.Logf("%s\n%s\n%s", l.run("", "summary"), l.run("", "host", "status", "--all"), l.git("log", "--oneline", "--all"))
		}
	}()

	// A plan done before there was an initiative joins it, with what it taught.
	old, done := l.plan("profile", "")
	l.run("", "task", "complete-external", done, "--version", "1", "--pr", fmt.Sprintf("https://github.com/o/demo/pull/%d", 9000))
	l.run("", "plan", "approve", old)
	l.run("", "run", old)
	l.passes("the end of the first plan", old, func(p control.Item) bool { return p.State == "done" })
	l.in = l.made("Be fast.", "init", "create", "--repo", "demo", "--word", "speed", "--title", "Speed", "--brief-file", "-")
	l.run("", "plan", "edit", old, "--initiative", l.in, "--result", "Reads are slow", "--lesson", "Profile first")
	first, build := l.plan("index", l.in)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("@ENGINE@", self, "@IN@", l.in, "@FIRST@", first)
	writeExec(t, filepath.Join(l.home, "react"), fill.Replace(lifeReact))
	writeExec(t, filepath.Join(l.home, "begin"), fill.Replace(lifeBegin))

	// The operator asks for a re-evaluation, and approves its plan in the session.
	l.run("", "initiative", "session", "open", l.in)
	l.run("", "initiative", "round", l.in, "--review")
	l.readied(1, control.RoundReview)
	time.Sleep(time.Until(l.round(l.in).Ready.Truncate(time.Second).Add(time.Second))) // a transcript counts whole seconds
	l.tmux("send-keys", "-t", l.window(l.in), "-l", "Good. Now go ahead with it")
	l.tmux("send-keys", "-t", l.window(l.in), "Enter")
	l.eventually("the approval", func() bool { return l.item(first).ApprovedVersion != 0 })

	// Its task records what it finds, may do nothing more, and writes the page
	// over someone's text, which it records first.
	l.builds(first, build)
	if got := l.git("show", "main:docs/speed.md"); got != "Reads take half the time.\n" {
		t.Errorf("the page in the repository: %q", got)
	}
	l.says([]string{"initiative", "show", l.in}, "Found by "+build, "docs/speed.md was there before the page was first written", "By hand: reads are slow.")
	if began := strings.Join(l.lines("began"), "\n"); strings.Contains(began, "MADE A PLAN") || strings.Contains(began, "CLOSED IT") {
		t.Errorf("a task did more than record a finding: %s", began)
	}

	// The plan's end leads to a next step, once its result and lesson are there.
	l.readied(2, control.RoundNext)
	l.says([]string{"initiative", "show", l.in}, "Result: Twice as fast", "Lesson: Measure first", "Result: Reads are slow", "Next: the cache")

	// The session's window dies, and the same conversation goes on.
	launched := l.lines("launched")
	conversation := flagOf(launched[0], "--session-id")
	l.tmux("kill-window", "-t", l.window(l.in))
	l.run("", "tell", l.in, "Still there?")
	l.eventually("the resume", func() bool { return len(l.lines("launched")) > len(launched) })
	if again := l.lines("launched")[len(launched)]; flagOf(again, "--resume") != conversation {
		t.Errorf("resumed %q, want conversation %s", again, conversation)
	}

	// The next plan refreshes the page, which someone changed since.
	l.commits("Reads take half the time, on a good day.\n")
	next, more := l.plan("cache", l.in)
	l.refused([]string{"initiative", "close", l.in, "--yes"}, next+" is open")
	l.run("", "plan", "approve", next)
	l.run("", "run", next)
	l.builds(next, more)
	if got := l.git("show", "main:docs/speed.md"); got != "Reads take a third of the time.\n" {
		t.Errorf("the refreshed page: %q", got)
	}
	l.says([]string{"initiative", "show", l.in}, "since version 1", "+ Reads take half the time, on a good day.")

	l.closes(next)
}

// closes closes the initiative, whose last plan is last, and removes its page
// once the operator approves it.
func (l *life) closes(last string) {
	t := l.t
	t.Helper()
	l.refused([]string{"initiative", "close", l.in}, last+" lacks a result and a lesson", "findings still open", "has not said that every lasting rule", "--yes")
	l.run("", "initiative", "rules", l.in, "All in docs/rules.md")
	l.says([]string{"initiative", "close", l.in, "--yes"}, "docs/speed.md goes once you approve and run", "All in docs/rules.md")
	var out control.Response
	if err := json.Unmarshal([]byte(l.run("", "initiative", "show", l.in, "--json")), &out); err != nil || out.Initiative == nil || out.Initiative.Closed == nil {
		t.Fatalf("the closed initiative: %+v, %v", out.Initiative, err)
	}
	removal := out.Initiative.Closed.Removal
	l.eventually("the session to close", func() bool {
		return !strings.Contains(l.tmux("list-windows", "-a", "-F", "#{window_name}"), "-"+l.in+".session")
	})
	l.says([]string{"initiative", "show", l.in}, "closed", "Lesson: Measure first", "Found by ", "In spite of: ")
	l.says([]string{"initiative", "brief", l.in}, "Be fast.")
	l.says([]string{"initiative", "page", l.in}, "Reads take a third of the time.")
	l.says([]string{"summary"}, "awaiting approval")
	l.refused([]string{"initiative", "finding", l.in, "Too late"}, "engine initiative reopen "+l.in)

	if p := l.item(removal); p.ApprovedVersion != 0 || !p.OneShot {
		t.Fatalf("the removal does not wait for an approval: %+v", p)
	}
	var tasks control.Response
	if err := json.Unmarshal([]byte(l.run("", "task", "list", removal)), &tasks); err != nil || len(tasks.Items) != 1 {
		t.Fatalf("the removal's task: %+v, %v", tasks.Items, err)
	}
	l.run("", "plan", "approve", removal)
	l.run("", "run", removal)
	l.builds(removal, tasks.Items[0].ID)
	if got := l.git("ls-tree", "-r", "--name-only", "main"); strings.Contains(got, "speed.md") {
		t.Errorf("the page is still there: %s", got)
	}
}
