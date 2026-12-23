package revalidate

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

var isolatedGit = []string{
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
	"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
}

// planRepo is a real repository whose plan tip moved from old to tip while
// a task's candidate, reviewed, was reviewed on old.
type planRepo struct {
	t                  *testing.T
	dir                string
	old, reviewed, tip string
}

func (p planRepo) run(name string, args ...string) (string, error) {
	return session.RunCommand(p.dir, isolatedGit, name, args...)
}

func (p planRepo) git(args ...string) string {
	p.t.Helper()
	out, err := p.run("git", args...)
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (p planRepo) commit(files map[string]string) string {
	p.t.Helper()
	for name, body := range files {
		path := filepath.Join(p.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			p.t.Fatal(err)
		}
	}
	p.git("add", "-A")
	p.git("commit", "--quiet", "-m", "change")
	return p.git("rev-parse", "HEAD")
}

// newPlanRepo makes the plan's base with agents as its AGENTS.md; the task
// changes src/task.go and a sibling, landing first, sibling's files.
func newPlanRepo(t *testing.T, agents string, sibling map[string]string) planRepo {
	t.Helper()
	return newPlanRepoWith(t, agents, map[string]string{"src/task.go": "one\nTWO\nthree\n"}, sibling)
}

// newPlanRepoWith is newPlanRepo with the task's own change.
func newPlanRepoWith(t *testing.T, agents string, task, sibling map[string]string) planRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	p := planRepo{t: t, dir: t.TempDir()}
	p.git("init", "--quiet", "-b", "main")
	p.old = p.commit(map[string]string{"AGENTS.md": agents, "dev": "#!/bin/sh\n", "src/task.go": "one\ntwo\nthree\n", "src/other.go": "x\n"})
	p.git("checkout", "--quiet", "-b", "task")
	p.reviewed = p.commit(task)
	p.git("checkout", "--quiet", "main")
	p.tip = p.commit(sibling)
	p.git("checkout", "--quiet", "--detach", p.tip)
	return p
}

// refresh makes the refreshed candidate: the reviewed change picked onto
// the new tip, then any further edits, as one commit on the tip.
func (p planRepo) refresh(edits map[string]string) string {
	p.t.Helper()
	if _, err := p.run("git", "cherry-pick", "--no-commit", p.reviewed); err != nil {
		p.git("checkout", "--theirs", "--", ".")
	}
	for name, body := range edits {
		if err := os.WriteFile(filepath.Join(p.dir, name), []byte(body), 0o644); err != nil {
			p.t.Fatal(err)
		}
	}
	p.git("add", "-A")
	p.git("commit", "--quiet", "-m", "refreshed")
	return p.git("rev-parse", "HEAD")
}

func (p planRepo) revalidate(args ...string) (int, string, []string) {
	return p.revalidateGate(0, args...)
}

// revalidateGate runs revalidate with a gate that exits gate.
func (p planRepo) revalidateGate(gate int, args ...string) (int, string, []string) {
	var out bytes.Buffer
	var ran []string
	e := Env{Local: p.run, Out: &out, Err: &out, Stream: func(_, _ io.Writer, name string, args ...string) (int, error) {
		ran = append([]string{name}, args...)
		return gate, nil
	}}
	return Main(args, e), out.String(), ran
}

const retain = "# Rules\n\n" + RetainReview + "\n"

func TestPlanRefreshKeepsReviewOnlyForGitsAutomaticMerge(t *testing.T) {
	sibling := map[string]string{"src/other.go": "y\n"}
	for _, tc := range []struct {
		name, agents string
		sibling      map[string]string
		edits        map[string]string
		code         int
		want         string
		gate         string
	}{
		{"byte-identical merge", retain, sibling, nil, 0, "Full gate passed at", "./dev test"},
		{"focused where the repository scopes", retain + "Engine refresh: ./dev test for\n", sibling, nil, 0, "Focused gate passed at", "./dev test for src/task.go src/other.go"},
		{"conflict", retain, map[string]string{"src/task.go": "one\nzwei\nthree\n"}, nil, ExitReview, "conflicts", ""},
		{"semantic change", retain, sibling, map[string]string{"src/other.go": "z\n"}, ExitReview, "a semantic change", ""},
		{"repository without retention", "# Rules\n", sibling, nil, ExitReview, "does not allow retaining review", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPlanRepo(t, tc.agents, tc.sibling)
			head := p.refresh(tc.edits)
			code, out, ran := p.revalidate(p.reviewed, p.tip)
			if code != tc.code || !strings.Contains(out, tc.want) || strings.Join(ran, " ") != tc.gate {
				t.Fatalf("exit %d, ran %q:\n%s\nwant exit %d, %q and gate %q", code, ran, out, tc.code, tc.want, tc.gate)
			}
			if tc.code == 0 && (!strings.Contains(out, head) || strings.Contains(tc.gate, " for ") == strings.Contains(out, "Full gate")) {
				t.Errorf("a focused run must never read as full:\n%s", out)
			}
		})
	}
}

// A side whose paths cannot be listed is never left out of a focused gate.
func TestPlanRefreshRunsTheFullGateWhenASideIsUnreadable(t *testing.T) {
	scoped := retain + "Engine refresh: ./dev test for\n"
	sibling := map[string]string{"src/other.go": "y\n"}
	for name, task := range map[string]map[string]string{
		"task path with a tab":  {"src/task.go": "one\nTWO\nthree\n", "src/odd\tname.go": "x\n"},
		"task path with a line": {"src/odd\nname.go": "x\n"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlanRepoWith(t, scoped, task, sibling)
			p.refresh(nil)
			code, out, ran := p.revalidate(p.reviewed, p.tip)
			if code != 0 || strings.Join(ran, " ") != "./dev test" || !strings.Contains(out, "Full gate passed") {
				t.Fatalf("exit %d, ran %q:\n%s", code, ran, out)
			}
		})
	}
}

func TestPlanRefreshGateFailuresNeverReadAsAReviewRequest(t *testing.T) {
	p := newPlanRepo(t, retain, map[string]string{"src/other.go": "y\n"})
	p.refresh(nil)
	for gate, want := range map[int]int{ExitReview: 1, 7: 7} {
		if code, out, ran := p.revalidateGate(gate, p.reviewed, p.tip); code != want || ran == nil || strings.Contains(out, "passed") {
			t.Errorf("a gate exiting %d: exit %d, ran %v:\n%s", gate, code, ran, out)
		}
	}
}

func TestPlanRefreshRefusesWhatIsNotACandidate(t *testing.T) {
	p := newPlanRepo(t, retain, map[string]string{"src/other.go": "y\n"})
	p.git("checkout", "--quiet", "--detach", p.reviewed)
	if code, out, ran := p.revalidate(p.reviewed, p.tip); code != 1 || !strings.Contains(out, "sole parent is the plan tip") || ran != nil {
		t.Errorf("a candidate on the old tip: exit %d, ran %v:\n%s", code, ran, out)
	}
	p.git("checkout", "--quiet", "--detach", p.tip)
	head := p.refresh(nil)
	unrelated := p.git("commit-tree", "-m", "unrelated", p.reviewed+"^{tree}")
	orphan := p.git("commit-tree", "-p", unrelated, "-m", "orphan", p.reviewed+"^{tree}")
	if code, out, _ := p.revalidate(orphan, p.tip); code != ExitReview || !strings.Contains(out, "does not hold the reviewed candidate's base "+unrelated) {
		t.Errorf("a candidate reviewed off the plan: exit %d:\n%s", code, out)
	}
	merge := p.git("commit-tree", "-p", p.old, "-p", p.reviewed, "-m", "merge", p.reviewed+"^{tree}")
	if code, out, _ := p.revalidate(merge, p.tip); code != ExitReview || !strings.Contains(out, "is not one commit on a plan tip") {
		t.Errorf("a merge as the reviewed candidate: exit %d:\n%s", code, out)
	}
	if err := os.WriteFile(filepath.Join(p.dir, "stray"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := p.revalidate(p.reviewed, p.tip); code != 1 || !strings.Contains(out, "clean repository root") {
		t.Errorf("a dirty worktree at %s: exit %d:\n%s", head, code, out)
	}
	if code, _, _ := p.revalidate(p.reviewed, "not-a-tip"); code != 2 {
		t.Errorf("a malformed tip: exit %d", code)
	}
}
