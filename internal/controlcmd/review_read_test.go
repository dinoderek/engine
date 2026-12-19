package controlcmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// run runs an engine command and returns its exit code, stdout and stderr.
func run(e Env, args ...string) (int, string, string) {
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	e.Out, e.Err = out, errOut
	return Main(args, e), out.String(), errOut.String()
}

// reviewedTask is a task with two rounds, the first requesting changes
// with one finding, as its session's environment.
func reviewedTask(t *testing.T) (Env, *control.Item) {
	t.Helper()
	e, task := reviewSession(t)
	e.In = strings.NewReader("Verdict: CHANGES_REQUESTED\n\n```engine-findings\n" +
		`[{"classification": "must-fix", "location": "PR body", "explanation": "terse", "fix": "say more"}]` + "\n```\n")
	if code, _, errOut := review(e, submitArgs(task.ID)...); code != 0 {
		t.Fatalf("submit: %s", errOut)
	}
	second := submitArgs(task.ID)
	second[3], second[5] = "2", "after-changes"
	e.In = strings.NewReader("Verdict: APPROVED\n\n```engine-findings\n[]\n```\n")
	if code, _, errOut := review(e, second...); code != 0 {
		t.Fatalf("submit: %s", errOut)
	}
	return e, task
}

func TestCLIReviewListOfATaskWithNoRecordsIsEmpty(t *testing.T) {
	e, task := reviewSession(t)
	if code, out, errOut := review(e, "list", task.ID); code != 0 || out != "No review rounds.\nNo delivery audits.\n" {
		t.Fatalf("list: %d %q %s", code, out, errOut)
	}
	if code, out, _ := review(e, "list", task.ID, "--json"); code != 0 || strings.Join(strings.Fields(out), "") != `{"reviews":[],"audits":[]}` {
		t.Fatalf("list --json: %d %s", code, out)
	}
	if code, _, errOut := review(e, "list", "t999"); code != 1 || !strings.Contains(errOut, "engine review:") {
		t.Fatalf("an unknown task: %d %s", code, errOut)
	}
}

func TestCLIReviewMetricsPrintsTextOrJSONForAFilter(t *testing.T) {
	e, task := reviewedTask(t)
	code, out, errOut := review(e, "metrics", "--task", task.ID, "--json")
	var m control.ReviewMetrics
	if err := json.Unmarshal([]byte(out), &m); code != 0 || err != nil || m.Tasks != 1 || m.Rounds != 2 || m.MustFix != 1 || m.Filter.Task != task.ID {
		t.Fatalf("metrics --json: %d %s %s %v", code, out, errOut, err)
	}
	code, out, _ = review(e, "metrics", "--task", task.ID, "--since", "2026-11-01", "--until", "2100-01-01T00:00:00Z")
	for _, want := range []string{"task " + task.ID + ", since 2026-11-01T00:00:00Z, until 2100-01-01T00:00:00Z", "Tasks reviewed", "Rounds per task",
		"mean 2.00, median 2.00 over 1 tasks", "First-round approval                   0 of 1 (0%)", "Approval within two rounds             1 of 1 (100%)",
		"Must-fix findings                      1, 0.50 per parsed round", "Delivered heads", "First approval to delivery             none"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("metrics text lacks %q: %d\n%s", want, code, out)
		}
	}
	if code, out, _ = review(e, "metrics", "--model", "nobody"); code != 0 || !strings.Contains(out, "Tasks reviewed                         0") {
		t.Fatalf("an unused model: %d\n%s", code, out)
	}
}

func TestCLITimelinePrintsPhasesAndEvents(t *testing.T) {
	e, task := reviewedTask(t)
	code, out, errOut := run(e, "timeline", task.ID)
	for _, want := range []string{"Phases\n", "Events\n", "reviewing", "review", "round 1 (initial) by model-y: CHANGES_REQUESTED", "(open)"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("timeline text lacks %q: %d %s\n%s", want, code, errOut, out)
		}
	}
	code, out, _ = run(e, "timeline", task.ID, "--json")
	var tl control.Timeline
	if err := json.Unmarshal([]byte(out), &tl); code != 0 || err != nil || tl.Task != task.ID || len(tl.Events) == 0 || len(tl.Phases) == 0 {
		t.Fatalf("timeline --json: %d %s %v", code, out, err)
	}
	for _, args := range [][]string{{"timeline"}, {"timeline", task.ID, "t2"}, {"timeline", "--json"}} {
		if code, _, errOut := run(e, args...); code != 2 || errOut != timelineUsage {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if code, _, errOut := run(e, "timeline", "t999"); code != 1 || !strings.Contains(errOut, "engine timeline:") {
		t.Fatalf("an unknown task: %d %s", code, errOut)
	}
}

func TestCLIExportWritesJSONLinesThatRoundTripEveryField(t *testing.T) {
	e, task := reviewedTask(t)
	code, out, errOut := run(e, "export", "reviews", "--task", task.ID)
	if code != 0 {
		t.Fatalf("export reviews: %d %s", code, errOut)
	}
	_, listed, _ := review(e, "list", task.ID, "--json")
	var records reviewRecords
	if err := json.Unmarshal([]byte(listed), &records); err != nil {
		t.Fatal(err)
	}
	lines := jsonLines(t, out)
	if len(lines) != 2 {
		t.Fatalf("export lines: %q", out)
	}
	for i, line := range lines {
		var r control.ReviewRound
		if err := json.Unmarshal([]byte(line), &r); err != nil || control.Encode(r) != line || line != control.Encode(records.Reviews[i]) {
			t.Fatalf("line %d does not round-trip:\n got %s\nwant %s (%v)", i, line, control.Encode(records.Reviews[i]), err)
		}
	}
	code, out, _ = run(e, "export", "timeline", "--plan", task.Plan)
	for _, line := range jsonLines(t, out) {
		var ev control.TimelineEvent
		if err := json.Unmarshal([]byte(line), &ev); code != 0 || err != nil || control.Encode(ev) != line || ev.Task != task.ID {
			t.Fatalf("timeline line %s: %d %v", line, code, err)
		}
	}
	if code, out, _ = run(e, "export", "reviews", "--until", "2026-01-01"); code != 0 || out != "" {
		t.Fatalf("an export selecting nothing: %d %q", code, out)
	}
	for _, args := range [][]string{{"export"}, {"export", "rounds"}, {"export", "reviews", task.ID}, {"export", "timeline", "--until", "soon"}} {
		if code, _, errOut := run(e, args...); code != 2 || !strings.Contains(errOut, exportUsage) {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
}

// jsonLines are out's lines, each checked to be one JSON value.
func jsonLines(t *testing.T, out string) []string {
	t.Helper()
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if !json.Valid(sc.Bytes()) {
			t.Fatalf("not one JSON value per line: %q", sc.Text())
		}
		lines = append(lines, sc.Text())
	}
	return lines
}

func TestPeriodTimes(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Time{
		"":                          {},
		"2026-12-01":                time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		"2026-12-01T10:00:00+01:00": time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		"30d":                       time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC),
		"12h":                       time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC),
		"90m":                       time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC),
	} {
		if got, err := periodTime("--since", v, now); err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v, want %v", v, got, err, want)
		}
	}
	for _, v := range []string{"yesterday", "0d", "-3d", "-2h", "2026-13-01"} {
		if _, err := periodTime("--since", v, now); err == nil || !strings.Contains(err.Error(), "--since takes") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

func TestRenderReviewsShowsAuditsAndUnparsedRounds(t *testing.T) {
	var b bytes.Buffer
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	rounds := []control.ReviewRound{{ID: "v4", Round: 1, Reason: "initial", Verdict: control.VerdictChangesRequested, Harness: "h", Model: "m",
		Started: at, Finished: at.Add(time.Minute), FindingsState: control.FindingsUnparsed, FindingsProblem: "no block"}}
	audits := []control.ReviewAudit{
		{Outcome: control.AuditMerged, At: at, ValidatedHead: "aaaaaaaaaa", DeliveredHead: "bbbbbbbbbb", Status: control.AuditUncovered,
			Commits: []control.AuditCommit{{SHA: "cccccccccc", Covers: control.CoveredRefresh}, {SHA: "dddddddddd"}}},
		{Outcome: control.AuditIntegrated, At: at, ValidatedHead: "eeeeeeeeee", Status: control.AuditFailed, Failure: "no history"},
	}
	if err := renderReviews(&b, rounds, audits); err != nil {
		t.Fatal(err)
	}
	want := "Round 1 v4 (initial): CHANGES_REQUESTED\n  reviewer  h m\n  reviewed  .. by \n" +
		"  time      2026-12-01T10:00:00Z to 2026-12-01T10:01:00Z (1m0s)\n  findings  unparsed: no block\n" +
		"Delivery audits\n  merged 2026-12-01T10:00:00Z, validated aaaaaaa, delivered bbbbbbb: uncovered\n" +
		"    ccccccc refresh\n    ddddddd uncovered\n  integrated 2026-12-01T10:00:00Z, validated eeeeeee: failed (no history)\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}
