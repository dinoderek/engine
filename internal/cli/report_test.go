package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// reportCLI runs engine report with a credential of s.
func reportCLI(t *testing.T, s *controlStack, credential string) func(...string) (int, string, string) {
	t.Helper()
	home := t.TempDir()
	token := filepath.Join(home, "token")
	if err := os.WriteFile(token, []byte(credential), 0o600); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"ENGINE_SERVER_URL": s.url(), "ENGINE_SERVER_TOKEN_FILE": token}
	return func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := Run(append([]string{"report"}, args...), Env{Out: &out, Err: &errOut, Home: home, Getenv: func(k string) string { return vars[k] }})
		return code, out.String(), errOut.String()
	}
}

func TestReportProgressCLI(t *testing.T) {
	t.Parallel()
	s := newControlStack(t)
	run, now := reportCLI(t, s, s.token), s.clock.now()
	if err := s.service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.PutItem(control.Item{ID: "r101", Kind: "repo", Title: "Demo"})
		tx.PutItem(control.Item{ID: "p102", Repo: "r101", Kind: "plan", State: "running", Title: "A plan"})
		tx.PutItem(control.Item{ID: "t103", Repo: "r101", Plan: "p102", Kind: "task", State: "done", Title: "A task"})
		tx.AppendUpdate(control.Actor{Name: "coordinator"}, control.Request{ID: "t103"}, control.MergeMerged, "", now.AddDate(0, 0, -1))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run("progress", "--since", "2d")
	if code != 0 || errOut != "" || !strings.HasPrefix(out, "2 days · ") || !strings.Contains(out, "1 task finished: 1 on main\n") || !strings.Contains(out, "t103") {
		t.Errorf("text: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	from, to := now.Add(-48*time.Hour).Truncate(time.Second), now.Add(-12*time.Hour).Truncate(time.Second)
	code, out, errOut = run("progress", "--since", from.Format(time.RFC3339), "--until", to.Format(time.RFC3339), "--json")
	var got control.ProgressReport
	if err := json.Unmarshal([]byte(out), &got); code != 0 || errOut != "" || err != nil || !got.From.Equal(from) || !got.To.Equal(to) || got.Totals.Finished != 1 {
		t.Errorf("--json: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, args := range [][]string{{"--since", "32d"}, {"--since", "2h", "--until", "3h"}} {
		if code, out, errOut := run(append([]string{"progress"}, args...)...); code != 1 || out != "" || errOut == "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
}

func TestReportProgressCLIRefusesAWorker(t *testing.T) {
	t.Parallel()
	s := newControlStack(t)
	const worker = "a-worker-credential-of-32-characters"
	if err := s.service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.PutItem(control.Item{ID: "t1", Kind: "task", State: "running", Attempt: "a1"})
		tx.PutAttempt(control.Attempt{ID: "a1", Item: "t1", State: "running"})
		tx.PutCredential(fmt.Sprintf("%x", sha256.Sum256([]byte(worker))), control.Actor{Name: "a1", Role: "worker", Attempt: "a1"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := reportCLI(t, s, worker)("progress"); code != 1 || out != "" || !strings.Contains(errOut, "operator") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
