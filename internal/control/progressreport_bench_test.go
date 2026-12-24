package control

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// progressTarget is what a week's report should take: it reads every timeline
// of the week, so it is no scan of one index.
const progressTarget = 100 * time.Millisecond

// The week a report's benchmark database holds: tasks a day, each with its
// session, steps, review rounds and gate spans, on weekHosts hosts whose slot
// use changes slotChanges times a day, after weeks as busy as it.
const (
	weekTasks   = 35
	weekHosts   = 4
	slotChanges = 144
	weekSteps   = 10
	weekUpdates = 40
	weekGates   = 24
)

// weekStore is a server that has worked for days days, up to benchAt.
func weekStore(tb testing.TB, days int) Service {
	tb.Helper()
	store, err := Open(tb.TempDir() + "/control.db")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	n := days * weekTasks
	first := benchAt.AddDate(0, 0, -days)
	next, plan := 1, ""
	for day := range days {
		if err := store.Write(tb.Context(), func(tx *Tx) error {
			tx.PutItem(Item{ID: "r1", Kind: "repo", Slug: "owner/demo", Title: "Demo"})
			for i := day * weekTasks; i < (day+1)*weekTasks; i++ {
				start := first.Add(time.Duration(i) * benchAt.Sub(first) / time.Duration(n))
				if i%10 == 0 {
					plan = fmt.Sprintf("p%d", i+10)
					tx.PutItem(Item{ID: plan, Kind: "plan", Repo: "r1", Title: "A plan", State: "done", Version: 1})
				}
				next = weekTask(tx, i, next, plan, start)
			}
			for h := range weekHosts {
				for c := range slotChanges {
					u := SlotUse{Host: fmt.Sprintf("host%d", h), At: first.AddDate(0, 0, day).Add(time.Duration(c) * 24 * time.Hour / slotChanges), Slots: 4, Busy: c % 4,
						Idle: &SlotIdle{Code: []string{IdleNothingReady, IdleNoHeavySlot, IdleUsageLimit}[c/3%3], Detail: strings.Repeat("d", c/3%40)}}
					tx.exec("INSERT INTO slot_use(host,at,data) VALUES(?,?,?)", u.Host, u.At.Format(timeLayout), tx.encode(u))
				}
			}
			return nil
		}); err != nil {
			tb.Fatal(err)
		}
	}
	return Service{Store: store, Now: func() time.Time { return benchAt }}
}

// weekTask stores task i, which ran for three hours from start, its updates
// numbered from next, and returns the number after them.
func weekTask(tx *Tx, i, next int, plan string, start time.Time) int {
	task := Item{ID: fmt.Sprintf("t%d", i+10), Kind: "task", Repo: "r1", Plan: plan, Title: "A task of the plan", Body: strings.Repeat("requirement ", 80), State: "done", Result: strings.Repeat("r", 100)}
	at := Attempt{ID: fmt.Sprintf("a%d", i+10), Item: task.ID, Host: fmt.Sprintf("host%d", i%weekHosts), Harness: "claude", State: "ended", Started: start, Ended: start.Add(3 * time.Hour)}
	task.Attempt = at.ID
	tx.PutItem(task)
	tx.PutAttempt(at)
	running := task
	running.State = "running"
	for u := range weekUpdates {
		up := Update{ID: next, Item: task.ID, Author: at.ID, At: start.Add(time.Duration(u) * 4 * time.Minute), Kind: "say", Body: strings.Repeat("progress ", 20), Snapshot: slim(running)}
		switch {
		case u < weekSteps:
			up.Kind, up.Body = KindStep, "Writing the tests of the read"
		case u == weekSteps:
			up.Kind, up.Body, up.RequiresReply, up.Recipient = "ask", "Which one?", true, "operator"
		case u == weekSteps+1:
			up.Kind, up.ReplyTo = "resolved", next-1
		case u == weekUpdates-3:
			up.Kind = "merge-request"
		case u == weekUpdates-2:
			up.Kind, up.ReplyTo, up.Snapshot = MergeMerged, next-1, slim(task)
		}
		tx.PutUpdate(up)
		next++
	}
	for r := 1; r <= benchRounds; r++ {
		end := start.Add(time.Duration(60+20*r) * time.Minute)
		tx.PutReview(ReviewRound{ID: fmt.Sprintf("v%d%02d", i+10, r), Repo: "r1", Plan: plan, Task: task.ID, Attempt: at.ID, Round: r, Head: fmt.Sprintf("%040d", r),
			Started: end.Add(-5 * time.Minute), Finished: end, Report: strings.Repeat("finding ", 250), Verdict: VerdictApproved})
	}
	for g := range weekGates {
		from := start.Add(time.Duration(20+4*g) * time.Minute)
		tx.AppendTimeline(TimelineEvent{Task: task.ID, Source: SourceRun, SourceID: fmt.Sprintf("lane/%d", g), At: from, End: from.Add(time.Minute), Kind: EventGate, Attempt: at.ID, Detail: "unit: pass"})
	}
	tx.PutGateRun(StoredGateRun{RepoID: "r1", Task: task.ID, Attempt: at.ID, Run: gate.Run{Run: at.ID, Host: at.Host, Started: start, Seconds: 60}, Stored: start}, gate.Record{}, benchAt)
	return next
}

// progressOp is the read of the last days days, over a longer history.
func progressOp(s Service, days int, target time.Duration) operation {
	return operation{fmt.Sprintf("progress over %d days", days), target, func() (Response, error) {
		return s.Execute(op, Request{Op: OpProgress, Since: benchAt.AddDate(0, 0, -days)})
	}, func(r Response) error {
		// The last tasks still wait to merge at the end, and those before the
		// first ended in the period.
		if p := r.Progress; p == nil || p.Totals.Finished < days*weekTasks-10 || len(p.Hosts) != weekHosts || p.Counts.Gates != days*weekTasks || p.Counts.Reviews < days*weekTasks {
			return fmt.Errorf("unexpected answer %+v, %+v", r.Progress.Totals, r.Progress.Counts)
		}
		if n := len(Encode(r)); n > maxBody {
			return fmt.Errorf("a reply of %d bytes, over what a client reads", n)
		}
		return nil
	}}
}

// Serial: it times the store, so no parallel test runs meanwhile.
func TestAWeeksProgressAnswersWithinItsTarget(t *testing.T) {
	days, history := 7, 14
	if raceEnabled {
		days, history = 1, 2
	}
	if failures := perfGate([]operation{progressOp(weekStore(t, history), days, progressTarget)}, headroom, timed(), since()); len(failures) > 0 {
		t.Fatal(strings.Join(failures, "\n"))
	}
}

func BenchmarkProgress(b *testing.B) {
	s := weekStore(b, 32)
	for _, days := range []int{1, 7, 31} {
		o := progressOp(s, days, 0)
		b.Run(o.name, func(b *testing.B) {
			for b.Loop() {
				if _, err := o.run(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
