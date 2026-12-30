package telegram

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

var reportTo = time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)

// goldenStatus has one of everything a status report shows.
func goldenStatus() control.StatusReport {
	ago := func(d time.Duration) time.Time { return reportTo.Add(-d) }
	host := func(name string, change func(*control.StatusHost)) control.StatusHost {
		h := control.StatusHost{HostRow: control.HostRow{Name: name, Slots: 3, HeavySlots: 1}}
		change(&h)
		return h
	}
	return control.StatusReport{
		At: reportTo, HostsAt: ago(6 * time.Minute), Sessions: 2, More: 4,
		Stuck: []control.Stuck{{ID: "t9-quiet", Item: "t9", Name: "eng-t9", Title: "Sync <all>", Text: "No activity.", Since: ago(65 * time.Minute)}},
		Running: []control.SummaryPlan{
			{ID: "p1", Name: "eng-p1", Title: "Cut test time", Done: 10, Total: 12, Integrated: 2, Sessions: []control.SummarySession{
				{ID: "t2", Name: "eng-t2", Host: "mac", Observed: "working", Started: ago(29 * time.Minute), Title: "Slow tests", Step: &control.UpdateRef{At: ago(4 * time.Minute), Summary: "Full gate `running`"}},
				{ID: "t3", Title: "Docs & pages", Host: "devbox", Observed: "waiting", Started: ago(50 * time.Hour)}}},
		},
		Next: []control.StatusWait{{ID: "t5", Title: "Module map", Reason: "needs a heavy slot", Usable: 1}},
		Hosts: []control.StatusHost{
			host("mac", func(h *control.StatusHost) {
				h.HeavyBusy, h.Limited, h.Sessions = 1, []string{"one"}, map[string]int{"one": 2, "two": 1}
				h.Quota = []control.HostQuota{{Harness: "one", Minutes: 10080, Used: 1.4}, {Harness: "two", Used: 74}}
			}),
			host("devbox-with-a-long-name", func(h *control.StatusHost) { h.FreeSlots, h.HeavyBusy = 2, 1 }),
			host("box", func(h *control.StatusHost) {
				h.FreeSlots, h.FreeHeavySlots, h.SignedOut = 3, 1, []string{"two"}
				h.Unlaunchable = map[string]string{"one": "no binary"}
			}),
			host("lost", func(h *control.StatusHost) { h.Unreachable = "ssh: connection\nrefused" }),
			host("held", func(h *control.StatusHost) {
				h.FreeSlots, h.Paused, h.Upgrade, h.Unready, h.RunsError = 3, true, &control.UpgradeHold{}, "no directory", "x"
			}),
			host("quiet", func(h *control.StatusHost) {
				h.FreeSlots, h.Quiet = 3, &control.QuietHold{By: "demo-goal-n9", Until: reportTo.Add(time.Hour)}
			}),
			host("keys", func(h *control.StatusHost) { h.Paused, h.PauseSubscriptionsOnly = true, true }),
		},
	}
}

// goldenProgress has one of every event, phase and mark.
func goldenProgress() control.ProgressReport {
	from := reportTo.Add(-24 * time.Hour)
	at := func(h float64) time.Time { return from.Add(time.Duration(h * float64(time.Hour))) }
	event := func(kind string, start, end float64, e control.ProgressEvent) control.ProgressEvent {
		e.Kind, e.At, e.Open = kind, at(start), end < 0
		if end > 0 {
			e.End = at(end)
		}
		return e
	}
	phase := func(name string, start, end float64, waiting bool) control.ProgressPhase {
		return control.ProgressPhase{Phase: name, From: at(start), To: at(end), Waiting: waiting}
	}
	upgrade := &control.UpgradeRun{Changes: 5, Titles: []string{"One", "Two <b>", "Three", "Four"}}
	return control.ProgressReport{
		From: from, To: reportTo,
		Totals: control.ProgressTotals{Finished: 4, OnMain: 2, OnPlanBranch: 1, NoChange: 1, Plans: 1, OneShots: 1},
		Counts: control.ProgressCounts{Reviews: 5, Gates: 1, Retries: 2, Recoveries: 3},
		Delivered: []control.ProgressRepo{{ID: "r1", Slug: "owner/demo", Title: "Demo & co", Work: []control.ProgressWork{
			{ID: "p1", Name: "demo-p1", Title: "Merge low-risk work", Completed: at(3), Done: 2, Total: 2, OnMain: true, Tasks: []control.ProgressTask{
				{Name: "demo-t2", Title: "Queue", Earlier: true}, {Name: "demo-t3", Title: "Rule", Result: "Clean heads merge\nat once"}}},
			{ID: "p4", Name: "demo-p4", Title: "Fix it", OneShot: true, Completed: at(4), Done: 1, Total: 1, OnMain: true, Tasks: []control.ProgressTask{{Name: "demo-t5", Title: "Fix it"}}},
			{ID: "p6", Name: "demo-p6", Title: "Slow tests", Done: 10, Total: 11, Tasks: []control.ProgressTask{{Name: "demo-t7", Title: "Tests", Result: "Twice as fast"}}},
		}}},
		Events: []control.ProgressEvent{
			event(control.ProgressServerDown, -1, 0.5, control.ProgressEvent{Earlier: true, Headline: true}),
			event(control.ProgressUpgrade, 1, 1.2, control.ProgressEvent{Down: 95, Upgrade: upgrade, Headline: true}),
			event(control.ProgressUpgrade, 2, 0, control.ProgressEvent{Upgrade: &control.UpgradeRun{}, Headline: true}),
			event(control.ProgressUpgrade, 2.5, -1, control.ProgressEvent{Upgrade: &control.UpgradeRun{}, Headline: true}),
			event(control.ProgressPlanStarted, 3, 0, control.ProgressEvent{Name: "demo-p6", Title: "Slow tests"}),
			event(control.ProgressTaskFailed, 4, 0, control.ProgressEvent{Name: "demo-t8", Title: "Broken", Text: "it died twice"}),
			event(control.ProgressQuestion, 5, 5.5, control.ProgressEvent{Name: "demo-t7", Question: "Which one?"}),
			event(control.ProgressQuestion, 6, -1, control.ProgressEvent{Host: "mac", Question: "mac is unreachable."}),
			event(control.ProgressQuestion, 6.5, 6.75, control.ProgressEvent{Question: "Lost?", Unanswered: true}),
			event(control.ProgressDecision, 7, 0, control.ProgressEvent{Name: "demo-t7", Question: "Ship it?", Text: "Yes"}),
			event(control.ProgressUnreachable, 8, 8.005, control.ProgressEvent{Host: "mac"}),
			event(control.ProgressPaused, 14, -1, control.ProgressEvent{Host: "mac"}),
			event(control.ProgressLimit, 15, 17.25, control.ProgressEvent{Host: "mac", Harness: "one"}),
			event(control.ProgressDied, 18, 0, control.ProgressEvent{Name: "demo-t7", Title: "Tests", Host: "mac", Text: "out of memory"}),
			event(control.ProgressMoved, 19, 0, control.ProgressEvent{Name: "demo-t7", Title: "Tests", Host: "mac"}),
			event("later-kind", 20, 0, control.ProgressEvent{}),
		},
		Hosts: []control.ProgressHost{
			{Host: "devbox-with-a-long-name", Rows: []control.ProgressRow{{}}},
			{Host: "mac", Slots: 1, Rows: []control.ProgressRow{
				{Sessions: []control.ProgressSession{{Phases: []control.ProgressPhase{phase("working", 0, 6, false), phase("reviewing", 6, 8, false), phase("gating", 8, 10, false), phase("queued", 10, 14, true), phase("cleanup", 14, 14.1, false)}}}},
				{Extra: true, Sessions: []control.ProgressSession{{Phases: []control.ProgressPhase{phase("working", 11, 23.9, false), phase("later-phase", 23.9, 24, false)}}}},
			}},
		},
	}
}

func TestTheReportsMatchTheirGoldenFiles(t *testing.T) {
	t.Parallel()
	for name, got := range map[string]string{
		"status":   statusMessage(statusReport{StatusReport: goldenStatus()}, "https://dash.test", time.UTC),
		"progress": join(progressSections(goldenProgress(), "https://dash.test", time.UTC)),
	} {
		balanced(t, got)
		file := "testdata/" + name + ".golden"
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if got+"\n" != string(want) {
			t.Errorf("the message is not %s's:\n%s", file, got)
		}
	}
}

// busyStatus and busyProgress are a fleet of n of everything.
func busyStatus(n int) control.StatusReport {
	r := control.StatusReport{At: reportTo, HostsAt: reportTo, Sessions: 2 * n}
	long := strings.Repeat("many `words` & <more> ", 20)
	for i := range n {
		session := control.SummarySession{ID: fmt.Sprintf("t%d", i), Host: "mac", Observed: "working", Started: reportTo.Add(-time.Hour), Step: &control.UpdateRef{At: reportTo, Summary: "step " + long}}
		r.Running = append(r.Running, control.SummaryPlan{Name: fmt.Sprintf("eng-p%d", i), Title: "plan " + long, Sessions: []control.SummarySession{session, session}})
		r.Stuck = append(r.Stuck, control.Stuck{Name: fmt.Sprintf("eng-t%d", i), Title: long, Text: long, Since: reportTo})
		if i < 10 {
			r.Next = append(r.Next, control.StatusWait{ID: fmt.Sprintf("t%d", i), Title: "next " + long, Reason: long})
		}
		if i < 10 || n > 100 {
			r.Hosts = append(r.Hosts, control.StatusHost{HostRow: control.HostRow{Name: fmt.Sprintf("a-host-of-many-%d", i), Slots: 12, HeavySlots: 10}, HeavyBusy: 10})
		}
	}
	return r
}

func busyProgress(n int) control.ProgressReport {
	r := goldenProgress()
	long := strings.Repeat("many `words` & <more> ", 20)
	r.Delivered[0].Work = nil
	r.Hosts = nil
	for i := range n {
		var tasks []control.ProgressTask
		for j := range 5 {
			tasks = append(tasks, control.ProgressTask{Name: fmt.Sprintf("demo-t%d", 10*i+j), Title: "title " + long, Result: "result " + long})
		}
		r.Delivered[0].Work = append(r.Delivered[0].Work, control.ProgressWork{Name: fmt.Sprintf("demo-p%d", i), Title: "plan " + long, Completed: r.To, OnMain: true, Tasks: tasks})
		r.Events = append(r.Events, control.ProgressEvent{Kind: control.ProgressTaskFailed, At: r.From, Name: "demo-t1", Title: long, Text: long})
		if i < 20 || n > 100 {
			r.Hosts = append(r.Hosts, control.ProgressHost{Host: fmt.Sprintf("a-host-of-many-%d", i), Rows: []control.ProgressRow{{Extra: i%2 == 1}}})
		}
	}
	return r
}

var pre = regexp.MustCompile(`(?s)<pre>(.*?)</pre>`)

// checkReport fails unless text is a message Telegram takes, whose slot rows
// fit a phone.
func checkReport(t *testing.T, what, text string) {
	t.Helper()
	balanced(t, text)
	if n := units(plain(text)); n > MessageLimit {
		t.Errorf("%s: %d characters", what, n)
	}
	for _, block := range pre.FindAllStringSubmatch(text, -1) {
		for row := range strings.SplitSeq(plain(block[1]), "\n") {
			if n := utf8.RuneCountInString(row); n > slotColumns {
				t.Errorf("%s: a row of %d columns: %q", what, n, row)
			}
		}
	}
}

// dropping is a report drawn for n of everything, words of each detail in the
// order it drops them, and where it says the whole is.
type dropping struct {
	name  string
	draw  func(n int) string
	order []string
	whole string
}

// check draws d for n of everything and fails unless what is gone is the
// first of d's details, and said to be. It returns the first detail shown.
func (d dropping) check(t *testing.T, n int) int {
	t.Helper()
	text := d.draw(n)
	what := fmt.Sprintf("%s of %d", d.name, n)
	checkReport(t, what, text)
	first := 0
	for first < len(d.order) && !strings.Contains(text, d.order[first]) {
		first++
	}
	for _, detail := range d.order[first:] {
		if !strings.Contains(text, detail) {
			t.Errorf("%s dropped %q and kept %q", what, detail, d.order[first])
		}
	}
	if said := strings.Contains(plain(text), "Shortened. The whole report: "+d.whole); said != (first > 0) {
		t.Errorf("%s, with %d details gone, says %t that it is shortened: %q", what, first, said, text[max(0, len(text)-120):])
	}
	return first
}

// A report drops detail in one order as the fleet grows, the slots last, and
// then says where it is whole.
func TestALongReportDropsDetailInOrder(t *testing.T) {
	t.Parallel()
	const period = "since=2026-11-06T09:00:00Z&until=2026-11-07T09:00:00Z"
	for dashboard, whole := range map[string][2]string{
		"https://dash.test": {"https://dash.test/#/now", "https://dash.test/#/progress?" + period},
		"":                  {"engine report status", "engine report progress --since 2026-11-06T09:00:00Z"},
	} {
		for _, d := range []dropping{
			{"status", func(n int) string {
				return statusMessage(statusReport{StatusReport: busyStatus(n)}, dashboard, time.UTC)
			},
				[]string{"step many", "● t0", "next many", "plan many", "heavy 10/10"}, whole[0]},
			{"progress", func(n int) string { return join(progressSections(busyProgress(n), dashboard, time.UTC)) },
				[]string{"result many", "✓ demo-t0", "Failed demo-t1", "plan many", "a-host-of…"}, whole[1]},
		} {
			seen := map[int]bool{}
			for _, n := range []int{1, 3, 4, 6, 8, 12, 20, 30, 200} {
				seen[d.check(t, n)] = true
			}
			if len(seen) < len(d.order) {
				t.Errorf("%s, dashboard %q: only drew levels %v", d.name, dashboard, seen)
			}
		}
	}
}

func TestAReportWithNothingInItIsShort(t *testing.T) {
	t.Parallel()
	status := plain(statusMessage(statusReport{StatusReport: control.StatusReport{At: reportTo}}, "", time.UTC))
	if status != "ℹ️ Status · 09:00\n0 sessions running · 0 stuck\n\nSlots in use\nThe hosts are not read yet" {
		t.Errorf("status %q", status)
	}
	progress := plain(join(progressSections(control.ProgressReport{From: reportTo.Add(-24 * time.Hour), To: reportTo}, "", time.UTC)))
	if progress != "ℹ️ Last 24 h · to 09:00\nNo tasks finished" {
		t.Errorf("progress %q", progress)
	}
}

// The content of the pinned status holds no age: the same work an hour later
// is the same content.
func TestAStatusWithoutAgesDoesNotAge(t *testing.T) {
	t.Parallel()
	r := goldenStatus()
	content := statusText(statusReport{StatusReport: r}, "", "", false)
	r.At = r.At.Add(time.Hour)
	if later := statusText(statusReport{StatusReport: r}, "", "", false); later != content {
		t.Errorf("the content aged:\n%s\nto\n%s", content, later)
	}
}

func TestARefusedReportIsSentAsPlainText(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.f.unparsed = 1
	r.ask(message(1, 99, "/progress"))
	sent := r.f.told(t, "sendMessage")
	if len(sent) != 2 || r.f.calls["sendMessage"][1]["parse_mode"] != nil || sent[1].text != sent[0].text || sent[1].keys != sent[0].keys {
		t.Errorf("sent %+v", sent)
	}
}

func TestLastedCountsDays(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		0: "under 1 min", 90 * time.Second: "2 min", time.Hour: "1 h", 25*time.Hour + 5*time.Minute: "25 h 5 min", 48 * time.Hour: "2 days", 75 * time.Hour: "3 days 3 h",
	} {
		if got := lasted(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
