package remote

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
)

// A run holds no change only when its worktree is clean, its branch has no
// commit of its own, here or on origin, and no pull request came of it. The
// answer is the same whichever way the host is reached, and reading it changes
// nothing.
func TestUnchangedOverSSHAndLocally(t *testing.T) {
	d, work, put := changedRun(t)
	prs := "[]"
	d.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "gh" {
			return prs, nil
		}
		return realGit(dir, env, name, args...)
	}
	check := func(what, base, want string) {
		t.Helper()
		before := gitOut(t, work, "for-each-ref")
		for _, client := range []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
			got, err := Unchanged(client, "demo-run", "task", base)
			if err != nil || got.Head != gitOut(t, work, "rev-parse", "HEAD") || got.Problem != want {
				t.Fatalf("%s, %T: %+v %v, want %q", what, client, got, err, want)
			}
		}
		if after := gitOut(t, work, "for-each-ref"); after != before {
			t.Fatalf("%s: the refs changed from %s to %s", what, before, after)
		}
	}
	check("on its plan's branch", "integration", "")
	check("the plan's commits are its own beside the default branch alone", "", "1 commit of its own on its branch")
	put("new", "mine\n")
	check("an untracked file", "integration", hostops.IssueDirty)
	gitOut(t, work, "stash", "push", "--quiet", "-u")
	check("a stash", "integration", "changes stashed on its branch")
	gitOut(t, work, "stash", "pop", "--quiet")
	gitOut(t, work, "stash", "push", "--quiet", "-u", "-m", "later")
	check("a named stash", "integration", "changes stashed on its branch")
	gitOut(t, work, "stash", "pop", "--quiet")
	gitOut(t, work, "switch", "--quiet", "integration")
	for _, client := range []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
		if got, err := Unchanged(client, "demo-run", "task", "integration"); err != nil || got.Problem != "its worktree is not on its branch task: check it out" {
			t.Fatalf("on another branch, %T: %+v %v", client, got, err)
		}
	}
	gitOut(t, work, "stash", "push", "--quiet", "-u")
	gitOut(t, work, "switch", "--quiet", "task")
	check("another branch's stash", "integration", "")
	gitOut(t, work, "stash", "pop", "--quiet")
	gitOut(t, work, "add", ".")
	gitOut(t, work, "commit", "--quiet", "-m", "mine")
	check("a commit", "integration", "1 commit of its own on its branch")
	gitOut(t, work, "push", "--quiet", "origin", "task")
	check("a published commit", "integration", "1 commit of its own on its branch")
	mine := gitOut(t, work, "rev-parse", "HEAD")
	gitOut(t, work, "reset", "--quiet", "--hard", "origin/integration")
	check("a published commit it reset away", "integration", "commits of its own on origin's task")
	gitOut(t, work, "push", "--quiet", "origin", "+integration:task")
	check("published with no commit of its own", "integration", "")
	gitOut(t, work, "push", "--quiet", "origin", "+integration~1:task")
	check("published behind it", "integration", "")
	gitOut(t, work, "push", "--quiet", "origin", ":task")
	prs = `[{"url":"open","state":"OPEN"}]`
	check("an open pull request", "integration", hostops.IssueOpenPR+"open")
	prs = fmt.Sprintf(`[{"url":"merged","state":"MERGED","headRefOid":%q}]`, mine)
	check("a merged pull request", "integration", hostops.IssueMergedPR+"merged on this branch at another head; reconcile before conversion")
	prs = "null"
	check("pull requests unread", "integration", hostops.IssuePRsUnread)
	prs = "[]"
	gitOut(t, work, "remote", "set-url", "origin", work+"/none")
	check("origin unread", "integration", hostops.IssueOriginUnread)

	for _, args := range [][2]string{{"task", "never-fetched"}, {"another", ""}} {
		for _, client := range []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
			if got, err := Unchanged(client, "demo-run", args[0], args[1]); err == nil {
				t.Errorf("%v, %T: %+v, want an error", args, client, got)
			}
		}
	}
}

type unchangedClient struct{ Client }

func (unchangedClient) Unchanged(runID, branch, base string) (hostops.Work, error) {
	return hostops.Work{Head: runID + branch + base}, nil
}

func TestUnchangedOnOtherClients(t *testing.T) {
	if got, err := Unchanged(unchangedClient{}, "a", "b", "c"); err != nil || got.Head != "abc" {
		t.Error(got, err)
	}
	if _, err := Unchanged(nil, "a", "b", ""); err == nil || !strings.Contains(err.Error(), "cannot confirm") {
		t.Errorf("a client without the check: %v", err)
	}
	older := SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
		_, err := io.WriteString(out, `{`+envelope+`,"error":"unknown op \"unchanged\"; nothing was changed","refused":true}`)
		return 1, err
	}}
	var outdated *OutdatedError
	if _, err := Unchanged(older, "a", "b", ""); !errors.As(err, &outdated) || !strings.Contains(err.Error(), "run: engine setup --host mac") {
		t.Errorf("an older host: %v", err)
	}
}
