package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// changedRun is a host with the run demo-run, whose worktree is on the branch
// task, off integration, off main; put writes a file in it.
func changedRun(t *testing.T) (d hostops.Deps, work string, put func(name, text string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	bare := filepath.Join(t.TempDir(), "r.git")
	work = t.TempDir()
	put = func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitOut(t, "", "init", "--bare", "--quiet", "--initial-branch=main", bare)
	gitOut(t, work, "init", "--quiet", "--initial-branch=main")
	gitOut(t, work, "remote", "add", "origin", bare)
	put("kept", "one\n")
	gitOut(t, work, "add", ".")
	gitOut(t, work, "commit", "--quiet", "-m", "init")
	gitOut(t, work, "push", "--quiet", "origin", "main")
	gitOut(t, work, "remote", "set-head", "origin", "main")
	gitOut(t, work, "switch", "--quiet", "-c", "integration")
	put("integrated", "theirs\n")
	gitOut(t, work, "add", ".")
	gitOut(t, work, "commit", "--quiet", "-m", "integrated")
	gitOut(t, work, "push", "--quiet", "origin", "integration")
	gitOut(t, work, "switch", "--quiet", "-c", "task")
	d = hostops.Deps{Home: t.TempDir(), Run: realGit}
	dir, err := session.RunDir(d.Home, "demo-run")
	if err != nil {
		t.Fatal(err)
	}
	if err = session.WriteRecord(dir, session.Record{RunID: "demo-run", Repo: "o/r", Name: "demo", Control: true, Branch: "task", Worktree: work}); err != nil {
		t.Fatal(err)
	}
	return d, work, put
}

// A run's diff is what its worktree changed since it left its base, whichever
// way the host is reached, and reading it changes nothing.
func TestWorkDiffOverSSHAndLocally(t *testing.T) {
	d, work, put := changedRun(t)
	clients := []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}}
	read := func(base string) hostops.WorkDiffReply {
		t.Helper()
		var out hostops.WorkDiffReply
		for _, client := range clients {
			got, err := WorkDiff(client, hostops.WorkDiffRequest{RunID: "demo-run", Branch: "task", Base: base})
			if err != nil {
				t.Fatalf("%T: %v", client, err)
			}
			out = got
		}
		return out
	}
	if got := read("integration"); got.Diff != "" || got.Cut {
		t.Errorf("an unchanged worktree: %+v", got)
	}
	put("mine", "committed\n")
	gitOut(t, work, "add", ".")
	gitOut(t, work, "commit", "--quiet", "-m", "mine")
	put("kept", "one\nuncommitted\n")
	before := gitOut(t, work, "status", "--porcelain")
	got := read("integration").Diff
	if !strings.Contains(got, "+committed") || !strings.Contains(got, "+uncommitted") || strings.Contains(got, "+theirs") {
		t.Errorf("against the integration branch:\n%s", got)
	}
	if got = read("").Diff; !strings.Contains(got, "+theirs") || !strings.Contains(got, "+committed") {
		t.Errorf("against the default branch:\n%s", got)
	}
	if after := gitOut(t, work, "status", "--porcelain"); after != before {
		t.Errorf("the worktree is %q, was %q", after, before)
	}
	put("mine", strings.Repeat("é\n", hostops.MaxWorkDiff))
	if long := read(""); !long.Cut || len(long.Diff) > hostops.MaxWorkDiff || !utf8.ValidString(long.Diff) {
		t.Errorf("a long diff is %d bytes, cut %t", len(long.Diff), long.Cut)
	}
}

func TestWorkDiffRefusesARunItCannotVerify(t *testing.T) {
	d, _, _ := changedRun(t)
	for name, r := range map[string]hostops.WorkDiffRequest{
		"another branch": {RunID: "demo-run", Branch: "main"}, "no such run": {RunID: "gone", Branch: "task"},
		"a path": {RunID: "../demo-run", Branch: "task"}, "no such base": {RunID: "demo-run", Branch: "task", Base: "gone"},
	} {
		for _, client := range []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
			if got, err := WorkDiff(client, r); err == nil {
				t.Errorf("%s on %T: %+v", name, client, got)
			}
		}
	}
	if _, err := WorkDiff(nil, hostops.WorkDiffRequest{}); err == nil {
		t.Error("a client without the op answered")
	}
}
