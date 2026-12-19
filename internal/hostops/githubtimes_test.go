package hostops

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// GitHub's canned answers: a merged PR from task-7, the repository's
// activity on it (a push, a force push and a branch creation), and its
// Actions runs (one completed, one still running).
const (
	prJSON       = `{"number":42,"createdAt":"2026-11-07T09:10:00Z","mergedAt":"2026-11-07T10:00:00Z","headRefName":"task-7"}`
	activityJSON = `[{"id":11,"timestamp":"2026-11-07T09:05:00Z","activity_type":"push","before":"aaa","after":"bbb","ref":"refs/heads/task-7"},
 {"id":12,"timestamp":"2026-11-07T09:30:00Z","activity_type":"force_push","before":"bbb","after":"ccc","ref":"refs/heads/task-7"},
 {"id":10,"timestamp":"2026-11-07T09:00:00Z","activity_type":"branch_creation","before":"000","after":"aaa","ref":"refs/heads/task-7"}]`
	runsJSON = `{"total_count":2,"workflow_runs":[
 {"id":501,"run_attempt":2,"name":"gates","event":"pull_request","head_sha":"ccc","status":"completed","conclusion":"success",
  "created_at":"2026-11-07T09:31:00Z","run_started_at":"2026-11-07T09:32:00Z","updated_at":"2026-11-07T09:50:00Z"},
 {"id":502,"run_attempt":1,"name":"gates","event":"push","head_sha":"ccc","status":"in_progress","conclusion":null,
  "created_at":"2026-11-07T09:31:00Z","run_started_at":"2026-11-07T09:31:30Z","updated_at":"2026-11-07T09:40:00Z"}]}`
)

// timesGH answers gh's PR, activity and runs calls, failing any whose line
// holds a key of fail, and records every call.
type timesGH struct {
	fail  map[string]error
	calls []string
}

func (g *timesGH) run(_ string, _ []string, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	g.calls = append(g.calls, line)
	for key, err := range g.fail {
		if strings.Contains(line, key) {
			return "", err
		}
	}
	switch {
	case strings.Contains(line, "pr view"):
		return prJSON, nil
	case strings.Contains(line, "/activity"):
		return activityJSON, nil
	case strings.Contains(line, "/actions/runs"):
		return runsJSON, nil
	}
	return "", errors.New("unexpected call " + line)
}

func at(s string) time.Time { t, _ := time.Parse(time.RFC3339, s); return t }

func TestGitHubTimesReadsAPRsTimesPushesAndRuns(t *testing.T) {
	t.Parallel()
	g := &timesGH{}
	got, err := GitHubTimes(Deps{Run: g.run, Home: "/home"}, TimesRequest{Repo: "o/r", PR: 42, Branches: []string{"task-7"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.PR == nil || got.PR.Number != 42 || !got.PR.Opened.Equal(at("2026-11-07T09:10:00Z")) || !got.PR.Merged.Equal(at("2026-11-07T10:00:00Z")) {
		t.Fatalf("PR %+v", got.PR)
	}
	wantPushes := []Push{{ID: 11, At: at("2026-11-07T09:05:00Z"), Branch: "task-7", Before: "aaa", After: "bbb"},
		{ID: 12, At: at("2026-11-07T09:30:00Z"), Branch: "task-7", Before: "bbb", After: "ccc", Forced: true}}
	if !slices.Equal(got.Pushes, wantPushes) {
		t.Fatalf("pushes %+v", got.Pushes)
	}
	if len(got.Runs) != 2 || got.Runs[0] != (CIRun{ID: 501, Attempt: 2, Name: "gates", Event: "pull_request", Head: "ccc", Status: "completed",
		Conclusion: "success", Created: at("2026-11-07T09:31:00Z"), Started: at("2026-11-07T09:32:00Z"), Updated: at("2026-11-07T09:50:00Z")}) ||
		got.Runs[1].Status != "in_progress" || got.Runs[1].Conclusion != "" {
		t.Fatalf("runs %+v", got.Runs)
	}
	// The PR's head branch is the one the request named: it is read once.
	want := []string{
		"gh pr view 42 -R o/r --json number,createdAt,mergedAt,headRefName",
		"gh api -X GET repos/o/r/activity -f ref=refs/heads/task-7 -f per_page=100",
		"gh api -X GET repos/o/r/actions/runs -f branch=task-7 -f per_page=100",
	}
	if !slices.Equal(g.calls, want) {
		t.Fatalf("calls\n got %q\nwant %q", g.calls, want)
	}
}

func TestGitHubTimesWithoutAPRReadsOnlyItsBranches(t *testing.T) {
	t.Parallel()
	g := &timesGH{}
	got, err := GitHubTimes(Deps{Run: g.run}, TimesRequest{Repo: "o/r", Branches: []string{"b", "a", "b", ""}})
	if err != nil || got.PR != nil || len(got.Pushes) != 4 || len(got.Runs) != 4 || len(g.calls) != 4 ||
		!strings.Contains(g.calls[0], "refs/heads/a") || !strings.Contains(g.calls[2], "refs/heads/b") {
		t.Fatalf("times %+v, calls %q: %v", got, g.calls, err)
	}
}

func TestGitHubTimesFailsOnAnyFailedOrUnreadableCall(t *testing.T) {
	t.Parallel()
	for key, fail := range map[string]error{"pr view": errors.New("HTTP 502"), "/activity": errors.New("HTTP 404"), "/actions/runs": errors.New("timeout")} {
		g := &timesGH{fail: map[string]error{key: fail}}
		if _, err := GitHubTimes(Deps{Run: g.run}, TimesRequest{Repo: "o/r", PR: 42}); err == nil || !strings.Contains(err.Error(), fail.Error()) {
			t.Errorf("%s failing: %v", key, err)
		}
	}
	garbled := func(string, []string, string, ...string) (string, error) { return "not json", nil }
	for _, r := range []TimesRequest{{Repo: "o/r", PR: 42}, {Repo: "o/r", Branches: []string{"b"}}} {
		if _, err := GitHubTimes(Deps{Run: garbled}, r); err == nil {
			t.Errorf("%+v: garbled output read", r)
		}
	}
	if _, err := GitHubTimes(Deps{Run: (&timesGH{}).run}, TimesRequest{Repo: "not a repo"}); !errors.As(err, new(*RefusedError)) {
		t.Errorf("a bad repository: %v", err)
	}
}

func TestTheGitHubTimesCommandReadsItsFlags(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	g := &timesGH{}
	code, reply, _ := call(t, Deps{Run: g.run, Home: h.dir}, "", "github-times", "--json", "--repo", "o/r", "--pr", "42", "--branch", "x", "--branch", "y")
	runs, _ := reply["runs"].([]any)
	if code != 0 || len(runs) != 6 || len(g.calls) != 7 || reply["host"] != "mac" {
		t.Fatalf("exit %d, reply %v, calls %q", code, reply, g.calls)
	}
	if code, reply, _ = call(t, Deps{Run: g.run, Home: h.dir}, "", "github-times", "--json", "--repo", "o/r", "--head", "x"); code != 1 || reply["refused"] != true {
		t.Fatalf("an unknown flag: exit %d, reply %v", code, reply)
	}
}
