package cli

import (
	"bufio"
	"encoding/json"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The acceptance test of the review and timeline views, end to end on the
// operations fleet (opsfleet_test.go), with the review rig in
// reviewrun_test.go, `engine ui` as its own process and a Chromium browser.

// The CLI's review history, timeline, metrics and JSON Lines exports, and
// the dashboard's Reviews and Timeline tabs and review metrics view, give
// the same numbers for the same records: a task through three rounds and a
// task merged with no review.
func TestTheCLIAndTheDashboardShowTheSameNumbersForTheSameRecords(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	f := newOpsFleet(t, "mac", "box")
	flag := f.task("Add a flag")
	plain := f.task("Tidy the docs", flag.ID)
	r := reviewTaskAndMerge(f, flag)
	r.release()
	mergeUnreviewed(f, plain)
	rec, tl, m := f.records(flag.ID), f.timeline(flag.ID), f.metrics()
	findings := 0
	for _, round := range rec.Reviews {
		findings += len(round.Findings)
	}
	if len(rec.Reviews) != 3 || findings != m.MustFix+m.Optional || m.Tasks != 1 || m.Audits.Covered != 1 || m.Audits.NoReview != 1 {
		t.Fatalf("the CLI reads %d rounds, %d findings and metrics %+v", len(rec.Reviews), findings, m)
	}
	rounds := exportLines[control.ReviewRound](f, "reviews")
	exported := 0
	for _, round := range rounds {
		exported += len(round.Findings)
	}
	events := exportLines[control.TimelineEvent](f, "timeline", "--task", flag.ID)
	if len(rounds) != m.Rounds || exported != findings || !reflect.DeepEqual(events, tl.Events) {
		t.Errorf("the exports hold %d rounds, %d findings and %d events; the reads %d, %d and %d", len(rounds), exported, len(events), m.Rounds, findings, len(tl.Events))
	}
	d := startDashboardOn(t, f.url, f.token)
	var served control.ReviewMetrics
	if code, env := d.get(t, "/api/review-metrics", &served); code != 200 || !reflect.DeepEqual(served, m) {
		t.Errorf("the dashboard's metrics (%d %s): %+v; the CLI's %+v", code, env.Error, served, m)
	}
	b := launchBrowser(t, path)
	b.viewport(1280, 900, false)
	b.navigate(d.base + "/#/plans/" + f.plan.ID + "?state=all&panel=" + flag.ID + "&tab=reviews")
	b.waitFor("the Reviews tab", "document.querySelectorAll('#view-reviews article').length > 0")
	var shown struct{ Rounds, Findings, Audits int }
	b.value(`({Rounds: document.querySelectorAll('#view-reviews article').length,
		Findings: [...document.querySelectorAll('#view-reviews article strong')].filter(s => ['Must fix', 'Optional'].includes(s.innerText)).length,
		Audits: document.querySelectorAll('#view-reviews section li strong').length})`, &shown)
	if shown.Rounds != len(rec.Reviews) || shown.Findings != findings || shown.Audits != len(rec.Audits) {
		t.Errorf("the Reviews tab shows %+v; the CLI %d rounds, %d findings, %d audits", shown, len(rec.Reviews), findings, len(rec.Audits))
	}
	tap(b, "#tab-timeline")
	b.waitFor("the Timeline tab", "document.querySelectorAll('#view-timeline ol').length === 2")
	var lists []int
	b.value("[...document.querySelectorAll('#view-timeline ol')].map(l => l.children.length)", &lists)
	if !reflect.DeepEqual(lists, []int{len(tl.Phases), len(tl.Events)}) {
		t.Errorf("the Timeline tab lists %v phases and events; the CLI %d and %d", lists, len(tl.Phases), len(tl.Events))
	}
	tap(b, "#panel-close")
	tap(b, "#tab-metrics")
	b.waitFor("the metrics view", "document.querySelector('.metrics-table')")
	var rows map[string]string
	b.value(`Object.fromEntries([...document.querySelectorAll('.metrics-table')].flatMap(t =>
		[...t.rows].map(r => [t.getAttribute('aria-label') + '/' + r.cells[0].innerText, r.cells[1].innerText])))`, &rows)
	want := metricRows(m)
	if shown, from := slices.Sorted(maps.Keys(rows)), slices.Sorted(maps.Keys(want)); !slices.Equal(shown, from) {
		t.Errorf("the metrics view shows the rows %q; the CLI's metrics give %q", shown, from)
	}
	for key, n := range want {
		got, err := strconv.ParseFloat(strings.ReplaceAll(rows[key], ",", ""), 64)
		if err != nil || math.Abs(got-n) > 0.005 {
			t.Errorf("the metrics view's %s is %q; the CLI's %v", key, rows[key], n)
		}
	}
}

// mergeUnreviewed merges task, once dispatched, with no review record, and
// releases its session.
func mergeUnreviewed(f *opsFleet, task control.Item) {
	f.t.Helper()
	f.passes(2)
	s := runningSession(f, task)
	n := s.review(s.commit("docs.txt", "Tidy the docs"), "Tidy the docs", "Tidies the docs.")
	f.passes(2)
	f.audit()
	idleAfterCleanup(f, s)
	f.passes(2)
	if f.github.pr(n).State != "MERGED" {
		f.t.Fatalf("the unreviewed task's PR is %s\n%s", f.github.pr(n).State, f.logs)
	}
}

// exportLines are the JSON Lines engine export writes for args, each
// decoded as a T.
func exportLines[T any](f *opsFleet, args ...string) []T {
	f.t.Helper()
	var out []T
	sc := bufio.NewScanner(strings.NewReader(f.mustOperator(append([]string{"export"}, args...)...)))
	sc.Buffer(nil, 1<<22)
	for sc.Scan() {
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			f.t.Fatalf("engine export %s: %v in %s", strings.Join(args, " "), err, sc.Text())
		}
		out = append(out, v)
	}
	return out
}

// metricRows are the metrics view's rows, by table and row name, as m
// gives them.
func metricRows(m control.ReviewMetrics) map[string]float64 {
	rows := map[string]float64{
		"Review rounds/Reviewed tasks": float64(m.Tasks), "Review rounds/Rounds": float64(m.Rounds),
		"Review rounds/Unparsed rounds": float64(m.UnparsedRounds), "Review rounds/Mean rounds per task": m.RoundsPerTask.Mean,
		"Review rounds/Median rounds per task": m.RoundsPerTask.Median, "Review rounds/First-round approvals": float64(m.FirstRoundApproved),
		"Review rounds/Approved within two rounds": float64(m.ApprovedWithinTwo), "Review rounds/Tasks with 3+ rounds": float64(m.ThreePlusRounds),
		"Findings/Must-fix findings": float64(m.MustFix), "Findings/Must-fix per parsed round": m.MustFixPerRound,
		"Findings/Optional findings": float64(m.Optional), "Findings/Optional per parsed round": m.OptionalPerRound,
		"Findings/First raised after round 1": float64(m.LaterFindings), "Findings/Declined or disputed without escalation": float64(m.Unescalated),
		"Follow-up and escalation/Reviews after approval": float64(m.ReviewsAfterApproval), "Follow-up and escalation/Review hard stops": float64(m.Escalations),
		"Delivery audits/Covered": float64(m.Audits.Covered), "Delivery audits/Uncovered": float64(m.Audits.Uncovered),
		"Delivery audits/No review": float64(m.Audits.NoReview), "Delivery audits/No approval": float64(m.Audits.NoApproval),
		"Delivery audits/Unsettled": float64(m.Audits.Unsettled),
	}
	for title, s := range map[string]control.Stat{"Review time": m.ReviewSeconds, "First approval to delivery": m.ApprovalToDeliverySeconds} {
		rows[title+"/Tasks"], rows[title+"/Total (seconds)"], rows[title+"/Mean (seconds)"], rows[title+"/Median (seconds)"] = float64(s.N), s.Total, s.Mean, s.Median
	}
	for key, name := range map[string]string{"implemented": "Implemented", "deferred": "Deferred", "declined": "Declined", "disputed": "Disputed", "none": "Awaiting disposition"} {
		rows["Optional finding dispositions/"+name] = float64(m.OptionalDispositions[key])
	}
	for reason, n := range m.AfterApprovalReasons {
		rows["Follow-up and escalation/"+strings.ToUpper(reason[:1])+strings.ReplaceAll(reason[1:], "-", " ")] = float64(n)
	}
	return rows
}
