package revalidate

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

const demoPull = "https://github.com/o/demo/pull/" + "20"

// prRepo is a planRepo read as a PR: reviewed is its open head, tested
// while main was at old, and tip is main's live commit.
type prRepo struct {
	planRepo
	live string
}

func newPRRepo(t *testing.T, incoming map[string]string) *prRepo {
	p := newPlanRepo(t, "# Rules\n", incoming)
	return &prRepo{planRepo: p, live: p.tip}
}

// merge checks out Git's merge of base into the reviewed head, with edits
// made to it before its commit.
func (p *prRepo) merge(base string, edits map[string]string) string {
	p.t.Helper()
	p.git("checkout", "--quiet", "--detach", p.reviewed)
	if _, err := p.run("git", "merge", "--quiet", "--no-ff", "--no-commit", base); err != nil {
		p.git("checkout", "--ours", "--", ".")
	}
	return p.commit(edits)
}

// scoped runs revalidate on the PR with flags before its arguments. The
// commands run for real, with their output and errors watched.
func (p *prRepo) scoped(flags ...string) (int, string) {
	p.t.Helper()
	var out bytes.Buffer
	local := func(name string, args ...string) (string, error) {
		if name == "gh" {
			return fmt.Sprintf(`{"state":"OPEN","baseRefName":"main","headRefOid":"%s","baseRefOid":"%s","author":{"login":"x"}}`, p.reviewed, p.live), nil
		}
		return p.run(name, args...)
	}
	e := Env{Local: local, Out: &out, Err: &out, Stream: func(stdout, _ io.Writer, name string, args ...string) (int, error) {
		said, err := session.RunCommand(p.dir, isolatedGit, name, args...)
		_, _ = io.WriteString(stdout, said)
		if err != nil {
			return 7, nil
		}
		return 0, nil
	}}
	return Main(append(flags, p.reviewed, demoPull), e), out.String()
}

func focusedOn(base, command string) []string {
	return []string{"--scope", "focused", "--base", base, "--focused", command, "--full", "echo ran-full"}
}

const affected = `echo "affected since $TASK_BASE"`

func TestAFocusedRefreshRunsTheRegisteredCommandOnTheTestedHead(t *testing.T) {
	t.Parallel()
	p := newPRRepo(t, map[string]string{"src/other.go": "y\n"})
	head := p.merge(p.tip, nil)
	code, out := p.scoped(focusedOn(p.tip, affected)...)
	if code != 0 || !strings.Contains(out, "affected since "+p.reviewed+"\n") || strings.Contains(out, "ran-full") || !strings.Contains(out, "Focused gate passed at "+head) {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if code, out := p.scoped(focusedOn(p.tip, "echo broken; exit 1")...); code != 7 || strings.Contains(out, "ran-full") || strings.Contains(out, "passed") {
		t.Errorf("a failed focused command: exit %d:\n%s", code, out)
	}
	code, out = p.scoped(focusedOn(p.tip, "echo tests <paths>")...)
	if code != 0 || !strings.Contains(out, "tests src/other.go src/task.go\n") {
		t.Errorf("paths: exit %d:\n%s", code, out)
	}
	if code, out := p.scoped(focusedOn(p.tip, "touch stray")...); code != 1 || !strings.Contains(out, "worktree changed") {
		t.Errorf("a gate that dirtied the worktree: exit %d:\n%s", code, out)
	}
	if err := os.Remove(filepath.Join(p.dir, "stray")); err != nil {
		t.Fatal(err)
	}
	if code, out := p.scoped("--scope", "full", "--full", "echo ran-full"); code != 0 || !strings.Contains(out, "ran-full") || !strings.Contains(out, "Full gate passed at "+head) {
		t.Errorf("a full scope: exit %d:\n%s", code, out)
	}
}

// The base judged stays the one a focused refresh takes in, however far
// main has moved since.
func TestAFocusedRefreshTakesInTheBaseThatWasJudged(t *testing.T) {
	t.Parallel()
	p := newPRRepo(t, map[string]string{"src/other.go": "y\n"})
	p.git("checkout", "--quiet", "--detach", p.tip)
	p.live = p.commit(map[string]string{"db/2.sql": "x\n"})
	p.merge(p.tip, nil)
	if code, out := p.scoped(focusedOn(p.tip, affected)...); code != 0 || !strings.Contains(out, "Focused gate passed") {
		t.Errorf("the judged base: exit %d:\n%s", code, out)
	}
	p.merge(p.live, nil)
	if code, out := p.scoped(focusedOn(p.tip, affected)...); code != 0 || strings.Contains(out, "affected since") || !strings.Contains(out, "Full gate passed") {
		t.Errorf("a later base: exit %d:\n%s", code, out)
	}
	off := p.git("commit-tree", "-p", p.old, "-m", "off main", p.old+"^{tree}")
	p.merge(off, map[string]string{"src/new.go": "x\n"})
	if code, out := p.scoped(focusedOn(off, affected)...); code != 0 || strings.Contains(out, "affected since") {
		t.Errorf("a base main does not hold: exit %d:\n%s", code, out)
	}
}

func TestAFocusedRefreshFallsBackToTheFullCommand(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		incoming, edits map[string]string
		command, why    string
	}{
		"hand-edited":           {map[string]string{"src/other.go": "y\n"}, map[string]string{"src/other.go": "z\n"}, affected, "not verified as Git's clean merge"},
		"a resolved conflict":   {map[string]string{"src/task.go": "one\nzwei\nthree\n"}, nil, affected, "not verified as Git's clean merge"},
		"reported, and failed":  {map[string]string{"src/other.go": "y\n"}, nil, "echo '" + FullGateRequired + ": a migration'; exit 1", "cannot cover the change"},
		"reported, no newline":  {map[string]string{"src/other.go": "y\n"}, nil, "printf 'x\\n" + FullGateRequired + "'", "cannot cover the change"},
		"no registered command": {map[string]string{"src/other.go": "y\n"}, nil, "", "no focused command"},
		"another placeholder":   {map[string]string{"src/other.go": "y\n"}, nil, "make for <recorded-task-base>", "placeholder"},
		"a path like a flag":    {map[string]string{"-x": "y\n"}, nil, "echo <paths>", "placeholder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPRRepo(t, c.incoming)
			p.merge(p.tip, c.edits)
			code, out := p.scoped(focusedOn(p.tip, c.command)...)
			if code != 0 || strings.Contains(out, "affected since") || strings.Contains(out, "Focused gate passed") || !strings.Contains(out, "ran-full") ||
				!strings.Contains(out, c.why) || strings.Contains(out, "fresh review") != strings.Contains(c.why, "clean merge") && c.command == affected {
				t.Fatalf("exit %d:\n%s", code, out)
			}
		})
	}
}

func TestScopeFlagsAreChecked(t *testing.T) {
	t.Parallel()
	g := gateFixture{"src/a", "src/b", nil}
	var out bytes.Buffer
	e := Env{Out: &out, Err: &out, Local: g.run}
	for _, flags := range [][]string{
		{"--scope", "some"}, {"--scope", "focused"}, {"--scope", "focused", "--base", "main"}, {"--base", liveBase},
		{"--scope", "full", "--base", liveBase}, {"--full", "make test"}, {"--unknown"},
	} {
		if code := Main(append(flags, reviewedSHA, demoPull), e); code != 2 {
			t.Errorf("%v: exit %d", flags, code)
		}
	}
	if code := Main([]string{"--scope", "full", reviewedSHA, liveBase}, e); code != 2 {
		t.Errorf("a scope for a plan candidate: exit %d", code)
	}
}

// The OS repository's path policy never widens a scope the table named; who
// may narrow a gate there, and where, still holds.
func TestTheOSPathPolicyDoesNotWidenANamedScope(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		key, value string
		focused    bool
	}{
		"outside the path policy": {"", "", true},
		"no contributor":          {"git show " + liveBase + ":scripts/ci/external-contributors.txt", "other", false},
		"on the gate box":         {"python3 -B -c import sys; sys.path.insert(0,'scripts/gate'); import gate_box; print(gate_box.is_gate_box())", "True", false},
		"head not green":          {"gh api repos/sophiakyc/OS/commits/" + reviewedSHA + "/status", "{}", false},
	} {
		g := gateFixture{"shared/x", "elsewhere", map[string]string{c.key: c.value}}
		if got := refreshPlan(g.run, mergeSHA, reviewedSHA, osPull); strings.Join(got.command, " ") != "make test" {
			t.Fatalf("%s: with no scope %v", name, got.command)
		}
		var ran []string
		var out bytes.Buffer
		e := Env{Out: &out, Err: &out, Local: g.run, Stream: func(_, _ io.Writer, name string, args ...string) (int, error) {
			ran = append(ran, strings.Join(append([]string{name}, args...), " "))
			return 0, nil
		}}
		want := "make test"
		if c.focused {
			want = "env TASK_BASE=" + reviewedSHA + " sh -c make affected"
		}
		if code := Main([]string{"--scope", "focused", "--base", liveBase, "--focused", "make affected", reviewedSHA, osPull}, e); code != 0 || strings.Join(ran, ";") != want {
			t.Errorf("%s: exit %d, ran %q, want %q", name, code, ran, want)
		}
	}
}
