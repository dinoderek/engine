package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The acceptance test of tasks from before review records, timelines and
// the run archive, on a database the server of that time wrote:
// testdata/records-preplan.sql.

// The fixture's tasks, the running task's attempt and the credential that
// server issued it.
const (
	preplanMerged, preplanRunning, preplanWaiting = "t3", "t4", "t5"
	preplanAttempt                                = "a7"
	preplanCredential                             = "a3b4518d99cbd514cf5d0ea0a9a4bfa77600696df6ebdcbbcd427547522344c4"
)

// A database from before review records opens with every record: its
// tasks read as they did, with no review rounds or archive and a timeline
// derived from the records they have, and they operate: the running task's
// attempt submits and disposes of a round, which the metrics then count,
// and the operator writes on the waiting task's thread.
func TestADatabaseFromBeforeReviewRecordsOpensAndItsTasksReadAndOperate(t *testing.T) {
	t.Parallel()
	db := filepath.Join(t.TempDir(), "control.db")
	loadSQL(t, db, filepath.Join("testdata", "records-preplan.sql"))
	s := newControlStackAt(t, db, "devbox")
	operator := tokenVars(t, s, s.token, "")
	merged := legacyJSON[control.Response](t, s, operator, "task", "show", preplanMerged).Item
	if merged == nil || merged.State != "done" || merged.PR == "" {
		t.Fatalf("the merged task reads as %+v", merged)
	}
	for _, task := range []string{preplanMerged, preplanRunning, preplanWaiting} {
		if r := legacyJSON[reviewRecordsJSON](t, s, operator, "review", "list", task, "--json"); len(r.Reviews) != 0 || len(r.Audits) != 0 {
			t.Errorf("%s has review records %+v; want none", task, r)
		}
		if a := legacyJSON[[]control.ArchiveFile](t, s, operator, "archive", "list", task, "--json"); len(a) != 0 {
			t.Errorf("%s has archived files %+v; want none", task, a)
		}
	}
	tl := legacyJSON[control.Timeline](t, s, operator, "timeline", preplanMerged, "--json")
	if want := []string{"attempt dispatch", "update created", "update merge-request", "update merged", "attempt session-end"}; !subsequence(kinds(tl), want) || len(tl.Phases) == 0 {
		t.Errorf("the merged task's timeline %q, %d phases; want %q derived from its records, with phases", kinds(tl), len(tl.Phases), want)
	}
	if m := legacyJSON[control.ReviewMetrics](t, s, operator, "review", "metrics", "--json"); m.Tasks != 0 || m.Rounds != 0 {
		t.Errorf("the metrics count %d tasks and %d rounds before any record; want none", m.Tasks, m.Rounds)
	}
	worker := tokenVars(t, s, preplanCredential, preplanAttempt)
	report := filepath.Join(t.TempDir(), "report")
	writeFile(t, report, approvedScoped)
	started := s.clock.now().Add(-2 * time.Minute).Format(time.RFC3339)
	round := legacyJSON[control.ReviewRound](t, s, worker, "review", "submit", preplanRunning, "--round", "1", "--reason", "initial",
		"--base", strings.Repeat("1", 40), "--head", strings.Repeat("2", 40), "--harness", "claude", "--model", "opus",
		"--started", started, "--report-file", report)
	disposition := filepath.Join(t.TempDir(), "disposition")
	writeFile(t, disposition, `{"findings":[],"attestation":{"commits":[]}}`)
	legacyRun(t, s, worker, "review", "dispose", round.ID, "--file", disposition)
	legacyRun(t, s, operator, "tell", preplanWaiting, "Still waiting on the running task.")
	running := legacyJSON[control.Timeline](t, s, operator, "timeline", preplanRunning, "--json")
	if want := []string{"update question", "review review", "review disposition"}; !subsequence(kinds(running), want) {
		t.Errorf("the running task's timeline %q; want %q", kinds(running), want)
	}
	if m := legacyJSON[control.ReviewMetrics](t, s, operator, "review", "metrics", "--json"); m.Tasks != 1 || m.FirstRoundApproved != 1 {
		t.Errorf("after the new round the metrics count %d tasks, %d approved first; want 1 and 1", m.Tasks, m.FirstRoundApproved)
	}
	said := legacyJSON[control.Response](t, s, operator, "updates", preplanWaiting).Updates
	if !slices.ContainsFunc(said, func(u control.Update) bool { return u.Body == "Still waiting on the running task." }) {
		t.Errorf("the waiting task's thread lacks the operator's note: %+v", said)
	}
}

// loadSQL runs the SQL script at script into a new database at db, with
// its merged PR's number, which the script spells {pr} since no file names
// a PR, filled in.
func loadSQL(t *testing.T, db, script string) {
	t.Helper()
	conn, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = conn.ExecContext(context.Background(), strings.ReplaceAll(string(readFile(t, script)), "{pr}", "7")); err != nil {
		t.Fatal(err)
	}
}

// tokenVars is the environment of an engine command holding token, and,
// for a session, its attempt.
func tokenVars(t *testing.T, s *controlStack, token, attempt string) map[string]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"ENGINE_SERVER_URL": s.url(), "ENGINE_SERVER_TOKEN_FILE": path, "ENGINE_ATTEMPT_ID": attempt}
}

// legacyRun runs an engine command with vars and fails unless it exits 0.
func legacyRun(t *testing.T, s *controlStack, vars map[string]string, args ...string) []byte {
	t.Helper()
	var out, errOut bytes.Buffer
	env := Env{Out: &out, Err: &errOut, Home: t.TempDir(), Now: s.clock.now, Getenv: func(k string) string { return vars[k] }}
	if code := Run(args, env); code != 0 {
		t.Fatalf("engine %s: exit %d: %s", strings.Join(args, " "), code, &errOut)
	}
	return out.Bytes()
}

// legacyJSON is legacyRun's output decoded as a T.
func legacyJSON[T any](t *testing.T, s *controlStack, vars map[string]string, args ...string) T {
	t.Helper()
	var v T
	if out := legacyRun(t, s, vars, args...); json.Unmarshal(out, &v) != nil {
		t.Fatalf("engine %s printed %s", strings.Join(args, " "), out)
	}
	return v
}
