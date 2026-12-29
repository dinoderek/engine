package controlcmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/dinoderek/engine/internal/control"
)

// goldenReport is a day in which the clocks went back, so 25 hours long, with
// every kind of event, phase and reason a row was empty.
func goldenReport() control.ProgressReport {
	from := time.Date(2026, 10, 24, 11, 0, 0, 0, time.UTC)
	at := func(h float64) time.Time { return from.Add(time.Duration(h * float64(time.Hour))) }
	event := func(kind string, start, end float64, e control.ProgressEvent) control.ProgressEvent {
		e.Kind, e.At = kind, at(start)
		if e.Open = end < 0; end > 0 {
			e.End = at(end)
		}
		return e
	}
	phases := func(start float64, all ...any) []control.ProgressPhase {
		var out []control.ProgressPhase
		for i := 0; i < len(all); i += 2 {
			name, waits := strings.CutSuffix(all[i].(string), "+")
			end := all[i+1].(float64)
			out = append(out, control.ProgressPhase{Phase: name, From: at(start), To: at(end), Waiting: waits})
			start = end
		}
		return out
	}
	session := func(start, end float64, p []control.ProgressPhase) control.ProgressSession {
		return control.ProgressSession{From: at(start), To: at(end), Phases: p}
	}
	empty := func(start, end float64, code string) control.ProgressEmpty {
		return control.ProgressEmpty{From: at(start), To: at(end), Code: code}
	}
	return control.ProgressReport{
		From: from, To: at(25),
		Totals: control.ProgressTotals{Finished: 5, OnMain: 3, OnPlanBranch: 1, NoChange: 1, Plans: 1, OneShots: 1},
		Counts: control.ProgressCounts{Reviews: 5, Gates: 1, Retries: 2, Recoveries: 3},
		Delivered: []control.ProgressRepo{{ID: "r1", Slug: "owner/demo", Title: "Demo", Work: []control.ProgressWork{
			{ID: "p1", Name: "demo-p1", Title: "Merge low-risk work", Completed: at(3), Done: 2, Total: 2, OnMain: true, Tasks: []control.ProgressTask{
				{ID: "t2", Name: "demo-t2", Title: "Queue", Earlier: true, OnMain: true}, {ID: "t3", Name: "demo-t3", Title: "Rule", Result: "Clean heads merge\nat once", OnMain: true}}},
			{ID: "p4", Name: "demo-p4", Title: "Fix it", OneShot: true, Completed: at(4), Done: 1, Total: 1, OnMain: true, Tasks: []control.ProgressTask{{ID: "t5", Name: "demo-t5", Title: "Fix it", OnMain: true}}},
			{ID: "p6", Name: "demo-p6", Title: "Slow tests", Done: 10, Total: 11, Tasks: []control.ProgressTask{{ID: "t7", Name: "demo-t7", Title: "Tests", Result: "Twice as fast"}}},
		}}, {ID: "r2", Slug: "owner/other", Work: []control.ProgressWork{
			{ID: "p8", Name: "other-p8", Title: "Sync", Done: 1, Total: 2, OnMain: true, Tasks: []control.ProgressTask{{ID: "t9", Name: "other-t9", Title: "One", OnMain: true}}}}}},
		Events: []control.ProgressEvent{
			event(control.ProgressServerDown, -1, 0.5, control.ProgressEvent{Earlier: true}),
			event(control.ProgressUpgrade, 1, 1.2, control.ProgressEvent{Down: 95, Upgrade: &control.UpgradeRun{Changes: 8, Titles: []string{"One", "Two", "Three", "Four", "Five", "Six", "Seven"}}}),
			event(control.ProgressUpgrade, 2, 0, control.ProgressEvent{Upgrade: &control.UpgradeRun{}}),
			event(control.ProgressUpgrade, 2.5, -1, control.ProgressEvent{Upgrade: &control.UpgradeRun{}}),
			event(control.ProgressPlanStarted, 3, 0, control.ProgressEvent{Name: "demo-p6", Title: "Slow tests"}),
			event(control.ProgressTaskFailed, 4, 0, control.ProgressEvent{Name: "demo-t8", Title: "Broken", Text: "it died twice"}),
			event(control.ProgressQuestion, 5, 5.5, control.ProgressEvent{Name: "demo-t7", Question: "Which one?"}),
			event(control.ProgressQuestion, 6, -1, control.ProgressEvent{Host: "mac", Question: "mac is unreachable."}),
			event(control.ProgressQuestion, 6.5, 6.75, control.ProgressEvent{Host: "mac", Question: "mac is unreachable.", Unanswered: true}),
			event(control.ProgressDecision, 7, 0, control.ProgressEvent{Name: "demo-t7", Question: "Ship it?", Text: "Yes"}),
			event(control.ProgressUnreachable, 8, 8.005, control.ProgressEvent{Host: "mac"}),
			event(control.ProgressPaused, 14, -1, control.ProgressEvent{Host: "mac"}),
			event(control.ProgressLimit, 15, 17.25, control.ProgressEvent{Host: "mac", Harness: "claude"}),
			event(control.ProgressDied, 18, 0, control.ProgressEvent{Name: "demo-t7", Title: "Tests", Host: "mac", Text: "out of memory"}),
			event(control.ProgressMoved, 19, 0, control.ProgressEvent{Name: "demo-t7", Title: "Tests", Host: "mac"}),
		},
		Hosts: []control.ProgressHost{
			{Host: "devbox", Slots: 0, Rows: []control.ProgressRow{{Sessions: []control.ProgressSession{session(5, 10, phases(5, "working", 10.0))}, Empty: []control.ProgressEmpty{empty(0, 5, control.EmptyUnrecorded), empty(10, 25, control.EmptyUnrecorded)}}}},
			{Host: "mac", Slots: 2, Rows: []control.ProgressRow{
				{Sessions: []control.ProgressSession{session(0, 14, phases(0, "working", 4.0, "reviewing", 5.0, "gating", 7.0, "operator", 8.0, "limited", 9.0, "ci", 10.0, "queued+", 12.0, "ci+", 13.0, "cleanup", 14.0)), session(14, 20, phases(14, "queued", 16.0, "idle", 18.0, "gap", 20.0))},
					Empty: []control.ProgressEmpty{empty(20, 22, control.IdleNothingReady), empty(22, 23, control.IdleNoHeavySlot), empty(23, 24, control.IdleUsageLimit), empty(24, 25, control.IdlePaused)}},
				{Empty: []control.ProgressEmpty{empty(0, 10, control.EmptyNoSlot), empty(10, 12.5, control.EmptyInUse), empty(12.5, 14, control.IdleUnreachable), empty(14, 25, control.IdleOther)}},
				{Extra: true, Sessions: []control.ProgressSession{session(10, 12, phases(10, "working", 12.0))}},
			}},
		},
	}
}

func london(t *testing.T) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func TestTheProgressTextMatchesItsGoldenFile(t *testing.T) {
	t.Parallel()
	const file = "testdata/progress.golden"
	got := progressText(goldenReport(), london(t))
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the text is not %s's:\n%s", file, got)
	}
}

func TestALongDeliveryFoldsItsFinishedPlans(t *testing.T) {
	t.Parallel()
	r := control.ProgressReport{From: time.Unix(0, 0), To: time.Unix(7*86400, 5e6)}
	work := control.ProgressWork{Name: "demo-p1", Title: "Done", Completed: r.From, OnMain: true}
	for i := range longDelivery {
		work.Tasks = append(work.Tasks, control.ProgressTask{Name: fmt.Sprintf("demo-t%d", i), Title: "One"})
	}
	open := control.ProgressWork{Name: "demo-p2", Title: "Open", OnMain: true, Done: 1, Total: 2, Tasks: []control.ProgressTask{{Name: "demo-t99", Title: "Two"}}}
	r.Delivered = []control.ProgressRepo{{Title: "Demo", Work: []control.ProgressWork{work}}}
	if text := progressText(r, time.UTC); strings.Count(text, "demo-t") != longDelivery || strings.Contains(text, "(40 tasks)") {
		t.Errorf("a list that fits was folded:\n%s", text)
	}
	r.Delivered[0].Work = append(r.Delivered[0].Work, open)
	text := progressText(r, time.UTC)
	if !strings.HasPrefix(text, "7 days · ") || !strings.Contains(text, "✓ demo-p1  Done (40 tasks)\n  … demo-p2  Open: 1 of 2 done\n      ✓ demo-t99  Two\n") || strings.Count(text, "demo-t") != 1 {
		t.Errorf("the long list:\n%s", text)
	}
	if !strings.Contains(text, "No tasks finished") || strings.Contains(text, "SLOTS") || strings.Contains(text, "Also") {
		t.Errorf("an empty part is shown:\n%s", text)
	}
}

// The clocks change inside the period, which is a real 24 hours whatever they
// read.
func TestAnAgeCountsRealHoursAcrossAChangeOfClock(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, london(t))
	for _, v := range []string{"24h", "1d"} {
		since, err := periodTime("--since", v, now)
		if err != nil || now.Sub(since) != 24*time.Hour {
			t.Errorf("%s: %v, %v", v, since, err)
		}
		if text := progressText(control.ProgressReport{From: since, To: now}, london(t)); !strings.HasPrefix(text, "24 h · Sat 24 Oct 13:00 BST to Sun 25 Oct 12:00 GMT\n") {
			t.Errorf("%s: %s", v, text)
		}
	}
}

func TestReportUsageAndJSON(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"status", "extra"}, {"progress", "extra"}, {"progress", "--since", "soon"}, {"progress", "--until", "7"}, {"progress", "--days", "2"}, {"settings", "quiet"}, {"settings", "quiet", "none", "off"}, {"settings", "--all"}} {
		var out, errOut bytes.Buffer
		if code := reportMain(args, Env{Out: &out, Err: &errOut}); code != 2 || out.Len() > 0 || errOut.Len() == 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, &out, &errOut)
		}
	}
	for _, args := range [][]string{{"--help"}, {"progress", "--help"}, {"settings", "--help"}} {
		var out bytes.Buffer
		if code := reportMain(args, Env{Out: &out}); code != 0 || out.String() != reportUsage {
			t.Errorf("%v: exit %d, %q", args, code, &out)
		}
	}
	want := goldenReport()
	var out bytes.Buffer
	var got control.ProgressReport
	if err := printProgress(&out, &want, true); err != nil || json.Unmarshal(out.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("--json is not the data: %v\n%s", err, &out)
	}
	if printProgress(&out, nil, false) == nil {
		t.Error("a reply without a report is no error")
	}
}
