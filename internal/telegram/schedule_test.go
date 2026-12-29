package telegram

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/dinoderek/engine/internal/control"
)

// newReportRig is a digestRig whose progress report goes at times, first
// passed at eight on the 7th.
func newReportRig(t *testing.T, times string) *digestRig {
	t.Helper()
	r := newDigestRig(t)
	r.set("progress_times", times)
	r.reports()
	return r
}

// reports runs a pass and returns the messages sent so far, which are all
// silent.
func (r *digestRig) reports() []told {
	r.t.Helper()
	if err := r.l.Reports(r.t.Context(), r.now); err != nil {
		r.t.Fatal(err)
	}
	sent := r.f.told(r.t, "sendMessage")
	for _, m := range sent {
		if !m.silent {
			r.t.Errorf("a report rings: %q", m.text)
		}
	}
	return sent
}

// happens records a finished task at the rig's time, which a report lists.
func (r *digestRig) happens(title string) {
	r.t.Helper()
	repo := command(r.t, r.l.Service, control.Request{Op: "get", ID: r.plan}).Item.Repo
	task := command(r.t, r.l.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: repo, Plan: r.plan, Title: title, Body: "## Outcome\nWorks\n\n## Tests\nOne"}}).Item.ID
	change(r.t, r.l, func(tx *control.Tx) {
		it, _ := tx.Item(task)
		it.State = "done"
		tx.PutItem(it)
		tx.AppendUpdate(coordinatorActor, control.Request{ID: task}, "state", "done", r.now)
	})
}

// restart reopens a copy of the store under a new loop, as a restart does.
func (r *digestRig) restart() {
	r.t.Helper()
	path := filepath.Join(r.t.TempDir(), "restart.db")
	if err := r.l.Service.Store.Backup(r.t.Context(), path); err != nil {
		r.t.Fatal(err)
	}
	store, err := control.Open(path)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = store.Close() })
	svc := r.l.Service
	svc.Store = store
	r.l = &Loop{Service: svc, Bot: r.l.Bot, Chat: r.l.Chat, Dashboard: r.l.Dashboard}
}

// expect runs a pass and fails unless it sent just these: for each, words of
// it, in order, split at " | ".
func (r *digestRig) expect(when string, before int, want ...string) int {
	r.t.Helper()
	sent := r.reports()
	if len(sent)-before != len(want) {
		r.t.Fatalf("%s: sent %d, want %d: %+v", when, len(sent)-before, len(want), sent[before:])
	}
	for i, words := range want {
		rest := sent[before+i].text
		for word := range strings.SplitSeq(words, " | ") {
			_, after, ok := strings.Cut(rest, word)
			if !ok {
				r.t.Fatalf("%s: no %q in\n%s", when, word, sent[before+i].text)
			}
			rest = after
		}
	}
	return len(sent)
}

func TestAProgressReportGoesAtEachTimeAndCoversTheTimeSinceTheLast(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00,18:00")
	r.happens("One")
	r.at(7, 8, 59)
	n := r.expect("before its time", 0)
	r.at(7, 9, 0)
	n = r.expect("at nine", n, "Last 24 h · to 09:00 | 1 task finished | One")
	n = r.expect("again at nine", n)
	r.at(7, 12, 0)
	r.happens("Two")
	r.at(7, 18, 0)
	n = r.expect("at six", n, "Last 9 h · to 18:00 | 1 task finished | Two")
	r.at(8, 9, 0)
	n = r.expect("when nothing happened", n)
	r.happens("Three")
	r.at(8, 18, 1)
	r.expect("after a skipped one", n, "Last 9 h 1 min | Three")
}

func TestAReportMissedDuringDowntimeGoesOnceOverTheWholeGap(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00,18:00")
	r.happens("One")
	r.at(7, 9, 0)
	n := r.expect("at nine", 0, "One")
	r.at(7, 20, 0)
	r.happens("Two")
	r.at(9, 11, 0) // three times passed while the server was down
	r.restart()
	n = r.expect("back up", n, "Last 2 days 2 h | Two")
	n = r.expect("the next pass", n)
	r.restart()
	r.expect("after another restart", n)
}

func TestScheduledReportsWaitOutTheQuietSpan(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "23:00")
	r.set("status_times", "07:00")
	r.set("quiet", "22:00-07:30")
	r.happens("One")
	r.at(7, 23, 0)
	n := r.expect("in the quiet span", 0)
	r.at(8, 7, 29)
	r.happens("Two")
	n = r.expect("still in it", n)
	r.at(8, 7, 30)
	r.expect("at its end", n, "to 07:30 | One | Two")
}

// The clocks go back on 25 October and forward on 29 March: nine is nine,
// once, on both days, and a report covers the hours that passed.
func TestAReportGoesOnceOnADayTheClocksChange(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		month  time.Month
		day    int
		covers string
	}{{time.October, 25, "Last 25 h"}, {time.March, 29, "Last 23 h"}} {
		r := newDigestRig(t)
		at := func(day, hour, minute int) { r.now = time.Date(2026, c.month, day, hour, minute, 0, 0, zone) }
		at(c.day-2, 12, 0)
		r.set("progress_times", "01:30,09:00")
		r.reports()
		r.set("progress_times", "09:00")
		n := 0
		for day := c.day - 1; day <= c.day+1; day++ {
			at(day, 0, 5)
			r.happens(fmt.Sprintf("Day %d", day))
			for hour := range 24 {
				at(day, hour, 0)
				if sent := len(r.reports()); sent != n && (hour != 9 || sent != n+1) {
					t.Fatalf("%s %d at %d: %d reports", c.month, day, hour, sent)
				} else {
					n = sent
				}
			}
		}
		if sent := r.reports(); n != 3 || !strings.Contains(sent[1].text, c.covers) {
			t.Errorf("%s: %d reports, the second %+v", c.month, n, sent[1])
		}
	}
}

func TestAStatusReportGoesAtItsTimesUnlessNothingGoesOn(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "none")
	r.set("status_times", "12:00")
	r.reports()
	r.at(7, 12, 0)
	n := r.expect("with nothing going on", 0)
	change(t, r.l, func(tx *control.Tx) {
		it, _ := tx.Item(r.plan)
		it.State, it.Coordinating = "planned", true
		tx.PutItem(it)
	})
	ask(t, r.l, r.plan)
	n = r.expect("later that day", n)
	r.at(8, 12, 3)
	n = r.expect("the next day", n, "Status · 12:03 | 1 stuck")
	r.expect("again", n)
}

func TestTheFirstReportOfTheDayTakesTheDecisionsIn(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00,18:00")
	r.happens("One")
	r.decide("Keep it?", "no", "edit")
	id := r.decide("Drop it?", "yes", "edit")
	command(t, r.l.Service, control.Request{Op: "overturn", ReplyTo: id, Body: "Keep it"})
	r.at(7, 9, 0)
	n := r.expect("at nine", 0, "One | 1 decision taken for you | Keep it? | engine overturn")
	first := r.reports()[0]
	if strings.Count(first.text, "Decided") != 1 || strings.Count(first.text, "Drop it?") != 1 {
		t.Errorf("a decision twice, or an overturned one:\n%s", first.text)
	}
	if !strings.HasPrefix(first.keys, "r:n:1440 r:n:360") {
		t.Errorf("a button would replace the decisions: %s", first.keys)
	}
	r.at(7, 17, 0)
	q := command(t, r.l.Service, control.Request{Op: "ask", ID: r.plan, Body: "Rename it?", Choices: []string{"yes", "no"}, Class: "product"}).Updates[0]
	r.at(7, 18, 0)
	n = r.expect("at six", n, "Rename it? Not answered")
	r.at(7, 19, 0)
	command(t, r.l.Service, control.Request{Op: "decide", ReplyTo: q.ID, Body: "yes", DecisionWhy: "simple", Undo: "edit"})
	r.at(8, 9, 0)
	n = r.expect("the next day, with nothing else to say", n, "1 decision taken for you | Rename it?")
	r.expect("again", n)
}

func TestDecisionsThatDoNotFitGoAlone(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	for i := range 12 {
		r.happens(fmt.Sprintf("Task %d %s", i, strings.Repeat("long ", 15)))
	}
	for i := range 8 {
		r.decide(fmt.Sprintf("Question %d %s?", i, strings.Repeat("words ", 40)), "yes", "edit")
	}
	r.at(7, 9, 0)
	n := r.expect("at nine", 0, "12 tasks finished | Task 11", "8 decisions taken for you | Question 7 | Question 0")
	if sent := r.reports(); strings.Contains(sent[0].text, "taken for you") || !strings.HasPrefix(sent[0].keys, "r:p:") {
		t.Errorf("the report also has decisions: %+v", sent[0])
	}
	r.expect("again", n)
}

func TestAChangedScheduleNeitherLosesNorRepeatsDecisions(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.decide("Keep it?", "no", "edit")
	r.at(7, 9, 0)
	n := r.expect("at nine", 0, "Keep it?")
	r.at(7, 10, 0)
	r.decide("Rename it?", "yes", "edit")
	r.happens("One")
	r.set("progress_times", "11:00")
	r.at(7, 11, 0)
	n = r.expect("a second report that day", n, "One")
	if strings.Contains(r.reports()[n-1].text, "taken for you") {
		t.Fatal("two digests in a day")
	}
	r.at(8, 8, 0)
	r.set("progress_times", "none")
	n = r.expect("with no report scheduled, before nine", n)
	r.at(8, 9, 0)
	n = r.expect("at nine", n, "1 decision taken for you | Rename it?")
	r.at(8, 12, 0)
	r.decide("Move it?", "yes", "edit")
	r.set("progress_times", "09:00") // already past today
	n = r.expect("a time already past", n)
	r.at(8, 13, 0)
	r.set("progress_times", "14:00")
	r.at(8, 14, 0)
	n = r.expect("the same day", n, "Last") // the time since the report at eleven
	r.at(9, 13, 59)
	n = r.expect("before two", n)
	r.at(9, 14, 0)
	n = r.expect("the next day", n, "1 decision taken for you | Move it?")
	r.expect("again", n)
}

func TestAReportOwedWhenItsTimeChangesStillGoes(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.happens("One")
	r.at(7, 9, 0)
	r.set("progress_times", "18:00") // before the pass that would have sent it
	n := r.expect("the change", 0, "One")
	r.happens("Two")
	r.set("progress_times", "08:30") // past, and never due
	r.at(7, 9, 5)
	r.expect("a new time already past", n)
}

// The first pass after the server learns to report sends nothing for a time
// already past that day.
func TestTheFirstPassOwesNoReport(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.at(7, 15, 0)
	r.happens("One")
	change(t, r.l, func(tx *control.Tx) {
		tx.SaveReportState(control.ReportState{Digest: control.DecisionDigest{Day: "2026-11-07"}})
	})
	r.set("progress_times", "09:00")
	n := r.expect("the first pass", 0)
	r.at(8, 9, 0)
	r.expect("the next day", n, "Last 24 h | One")
}

// change writes to l's store.
func change(t *testing.T, l *Loop, fn func(*control.Tx)) {
	t.Helper()
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error { fn(tx); return tx.Err() }); err != nil {
		t.Fatal(err)
	}
}

// On a store that never sent decisions, a time before midnight in the quiet
// span is always acted on the next morning, and takes them in all the same.
// The first reach a day back, however long they wait.
func TestTheFirstDecisionsGoWithAReportHeldOvernight(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.at(5, 7, 0)
	r.decide("Too old?", "yes", "edit")
	r.at(6, 9, 0)
	r.decide("Yesterday?", "yes", "edit")
	r.at(7, 8, 0)
	r.set("quiet", "22:00-07:30")
	r.set("progress_times", "23:00")
	n := r.expect("the first pass", 0)
	r.at(7, 12, 0)
	r.decide("Today?", "yes", "edit")
	r.at(7, 23, 0)
	n = r.expect("in the quiet span", n)
	r.at(8, 7, 30)
	n = r.expect("at its end", n, "2 decisions taken for you | Today? | Yesterday?")
	r.at(8, 12, 0)
	r.decide("Next?", "yes", "edit")
	r.at(9, 7, 30)
	n = r.expect("the next morning", n, "1 decision taken for you | Next?")
	r.expect("again", n)
}

// Just after a start the hosts are unread: a status owed waits for them, but
// not for long, and the pinned one keeps what it shows.
func TestAStatusWaitsForTheHostsAfterAStart(t *testing.T) {
	t.Parallel()
	r, step := newPinnedRig(t)
	r.set("status_times", "09:00")
	r.pinned("the first pass", 0, calls{1, 0, 1, 0})
	r.at(7, 9, 30)
	step("Reading")
	read := r.l.Service.StatusPass
	unread := func() control.StatusPass { return control.StatusPass{} }
	r.restart()
	r.l.Service.StatusPass = unread
	r.pinned("before the hosts are read", 0, calls{1, 0, 1, 0})
	r.l.Service.StatusPass = read
	r.pinned("once they are", 10*time.Second, calls{2, 1, 1, 0})
	r.at(8, 9, 30)
	r.restart()
	r.l.Service.StatusPass = unread
	r.pinned("the next day", 0, calls{2, 1, 1, 0})
	r.pinned("two minutes on, still unread", 2*time.Minute, calls{3, 2, 1, 0})
}

// Reports turned off for longer than one can cover: the next is cut to what
// it can, and takes in the decisions made since.
func TestAReportAfterALongGapIsCutToTheLongestPeriod(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.happens("One")
	r.at(7, 9, 0)
	n := r.expect("at nine", 0, "One")
	r.now = r.now.AddDate(0, 2, -1)
	r.happens("Two")
	r.decide("Keep it?", "no", "edit")
	r.now = r.now.AddDate(0, 0, 1)
	r.expect("two months on", n, "Last 31 days | Two | 1 decision taken for you | Keep it?")
}
