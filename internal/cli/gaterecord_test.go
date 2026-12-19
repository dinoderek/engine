package cli

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// engine gate record, in a real git worktree, sends the last gate run to
// the server, which stores it as submitted under the worktree's origin,
// and prints its reference and verdict: unjudged with no background
// sample, or contended when this host's real load is high. The worktree
// gains no file.
func TestGateRecordCommandLine(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := gateRepo(t, map[string]string{".test-ai-results/summary.md": gateSummaryText})
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/owner/demo.git"},
		{"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	server, data := gateRunsServer(t), t.TempDir()
	getenv := func(k string) string {
		if k == "XDG_DATA_HOME" {
			return data
		}
		return server(k)
	}
	var out, errOut bytes.Buffer
	env := Env{Out: &out, Err: &errOut, Getenv: getenv, Home: t.TempDir(), Dir: root, Local: session.Exec}
	before, _ := filepath.Glob(filepath.Join(root, "*", "*"))
	if code := Run([]string{"gate", "record"}, env); code != 0 || errOut.Len() > 0 || !strings.HasPrefix(out.String(), "gate run 20261219T201500Z-") ||
		!strings.Contains(out.String(), ": unjudged (") && !strings.Contains(out.String(), ": contended (") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	if after, _ := filepath.Glob(filepath.Join(root, "*", "*")); len(after) != len(before) {
		t.Errorf("the worktree gained files: %v", after)
	}
	run := strings.TrimPrefix(strings.SplitN(out.String(), ":", 2)[0], "gate run ")
	code, got, _ := gateRuns(t, getenv, "--json", "owner/demo")
	var runs []control.StoredGateRun
	if code != 0 || json.Unmarshal([]byte(got), &runs) != nil {
		t.Fatalf("stored: exit %d, %s", code, got)
	}
	i := slices.IndexFunc(runs, func(r control.StoredGateRun) bool { return r.Run.Run == run })
	if i < 0 || runs[i].Arrival != control.ArrivalSubmitted || runs[i].Run.Branch != "main" || len(runs[i].Run.Commit) != 40 {
		t.Errorf("run %s stored as %+v", run, runs)
	}
}
