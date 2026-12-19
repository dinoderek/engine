package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestTimelineFloorCLIUsageAndExitCodes(t *testing.T) {
	t.Parallel()
	run := floorCLI(t, nil)
	for _, args := range [][]string{
		nil, {"--repo"}, {"--repo", ""}, {"--repo", "r1", "--since", "soon"},
		{"--repo", "r1", "--plan", "p2"}, {"--repo", "r1", "extra"},
	} {
		if code, out, errOut := run(args...); code != 2 || out != "" || !strings.Contains(errOut, "engine timeline floor") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if code, out, errOut := run("--help"); code != 0 || !strings.Contains(out, "--since is inclusive and defaults to 30d") || errOut != "" {
		t.Errorf("help: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestTimelineFloorCLIOutputAndFilters(t *testing.T) {
	t.Parallel()
	s := newControlStack(t)
	seedFloorCLI(t, s)
	run := floorCLI(t, s)
	if code, out, errOut := run("--repo", "r101"); code != 0 || errOut != "" ||
		out != "r101 finished tasks: 1\nLower quartile: 20 minutes\nMedian: 20 minutes\n" {
		t.Errorf("default: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	now := s.clock.now()
	for _, tt := range []struct {
		since string
		want  control.TaskFloor
	}{
		{"60d", control.TaskFloor{Tasks: 2, LowerQuartileMinutes: 10, MedianMinutes: 15}},
		{now.AddDate(0, 0, -30).Format(time.DateOnly), control.TaskFloor{Tasks: 1, LowerQuartileMinutes: 20, MedianMinutes: 20}},
		{now.Format(time.RFC3339), control.TaskFloor{}},
	} {
		code, out, errOut := run("--repo=r101", "--since", tt.since, "--json")
		var got control.TaskFloor
		if err := json.Unmarshal([]byte(out), &got); code != 0 || errOut != "" || err != nil || got != tt.want {
			t.Errorf("since %s: exit %d, stdout %q, stderr %q, want %+v", tt.since, code, out, errOut, tt.want)
		}
	}
	if code, out, errOut := run("--repo", "r102"); code != 0 || errOut != "" || out != "No finished tasks for r102 in the selected period.\n" {
		t.Errorf("empty repo: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, out, errOut := run("--repo", "r999"); code != 1 || out != "" || !strings.Contains(errOut, "unknown repository r999") {
		t.Errorf("unknown repo: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func floorCLI(t *testing.T, s *controlStack) func(...string) (int, string, string) {
	t.Helper()
	home := t.TempDir()
	vars := map[string]string{}
	if s != nil {
		token := filepath.Join(home, "token")
		if err := os.WriteFile(token, []byte(s.token), 0o600); err != nil {
			t.Fatal(err)
		}
		vars["ENGINE_SERVER_URL"], vars["ENGINE_SERVER_TOKEN_FILE"] = s.url(), token
	}
	return func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		env := Env{Out: &out, Err: &errOut, Home: home, Getenv: func(k string) string { return vars[k] }}
		code := Run(append([]string{"timeline", "floor"}, args...), env)
		return code, out.String(), errOut.String()
	}
}

func seedFloorCLI(t *testing.T, s *controlStack) {
	t.Helper()
	now := s.clock.now()
	err := s.service.Store.Write(t.Context(), func(tx *control.Tx) error {
		for _, id := range []string{"r101", "r102"} {
			tx.PutItem(control.Item{ID: id, Kind: "repo"})
		}
		for _, seed := range []struct {
			task, attempt string
			days, minutes int
		}{{"t103", "a104", 1, 20}, {"t105", "a106", 31, 10}} {
			done := now.AddDate(0, 0, -seed.days)
			tx.PutItem(control.Item{ID: seed.task, Repo: "r101", Kind: "task", State: "done"})
			tx.PutAttempt(control.Attempt{ID: seed.attempt, Item: seed.task, State: "ended",
				Started: done.Add(-time.Duration(seed.minutes) * time.Minute), Ended: done})
			tx.AppendUpdate(control.Actor{Name: "coordinator"}, control.Request{ID: seed.task}, control.MergeMerged, "", done)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
