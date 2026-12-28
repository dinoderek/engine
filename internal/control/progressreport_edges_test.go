package control

import (
	"reflect"
	"testing"
	"time"
)

// spellsOf are r's events, as their kind and their hours from start to end.
func spellsOf(r ProgressReport, start time.Time) []string {
	out := []string{}
	for _, e := range r.Events {
		end := "open"
		if !e.Open {
			end = e.End.Sub(start).String()
		}
		out = append(out, e.Kind+" "+e.At.Sub(start).String()+" "+end)
	}
	return out
}

// While nothing is coordinated no pass reads a host, which ends no spell of
// it: one that a later read still finds is the same one.
func TestAnUnreadHostEndsNoSpell(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	start := *now
	saw := func(h int, uses ...SlotUse) {
		t.Helper()
		*now = start.Add(time.Duration(h) * time.Hour)
		if err := s.SawSlots(uses); err != nil {
			t.Fatal(err)
		}
	}
	held := SlotUse{Host: "mac", Slots: 2, Paused: true, Limited: []string{"claude"}, Idle: &SlotIdle{Code: IdlePaused}}
	devbox := SlotUse{Host: "devbox", Slots: 1}
	lost := SlotUse{Host: "devbox", Unreachable: true, Idle: &SlotIdle{Code: IdleUnreachable}}
	saw(1, held, lost)
	saw(2)
	want := []string{"host-paused 1h0m0s open", "host-unreachable 1h0m0s open", "usage-limit 1h0m0s open"}
	*now = start.Add(3 * time.Hour)
	if got := spellsOf(reportFor(t, s, start, time.Time{}), start); !reflect.DeepEqual(got, want) {
		t.Errorf("nothing coordinated: %q, want %q", got, want)
	}
	saw(4, held, lost)
	saw(5, SlotUse{Host: "mac", Slots: 2, Limited: []string{"claude"}}, devbox)
	saw(6, devbox) // mac has left hosts.toml
	*now = start.Add(7 * time.Hour)
	want = []string{"host-paused 1h0m0s 5h0m0s", "host-unreachable 1h0m0s 5h0m0s", "usage-limit 1h0m0s 6h0m0s"}
	if got := spellsOf(reportFor(t, s, start, time.Time{}), start); !reflect.DeepEqual(got, want) {
		t.Errorf("read again: %q, want %q", got, want)
	}
}

// A spell from before the period is one, though the record in force at its
// start says nothing of it.
func TestASpellFromBeforeAnUnreadStartIsKept(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	start := *now
	held := SlotUse{Host: "mac", Slots: 2, Paused: true, Limited: []string{"claude"}, Idle: &SlotIdle{Code: IdlePaused}}
	lost := SlotUse{Host: "mac", Unreachable: true, Paused: true, Idle: &SlotIdle{Code: IdleUnreachable}}
	for i, uses := range [][]SlotUse{{held}, {lost}, nil, {held}} {
		*now = start.Add(time.Duration(i) * time.Hour)
		if err := s.SawSlots(uses); err != nil {
			t.Fatal(err)
		}
	}
	*now = start.Add(4 * time.Hour)
	from := start.Add(150 * time.Minute) // the unread record is in force
	for until, want := range map[time.Time][]string{
		start.Add(170 * time.Minute): {"host-paused 0s open", "host-unreachable 0s open", "usage-limit 0s open"},
		*now:                         {"host-paused 0s open", "host-unreachable 0s 30m0s", "usage-limit 0s open"},
	} {
		r := reportFor(t, s, from, until)
		if got := spellsOf(r, from); !reflect.DeepEqual(got, want) {
			t.Errorf("until %v: %q, want %q", until.Sub(start), got, want)
		}
		for _, e := range r.Events {
			if !e.Earlier {
				t.Errorf("%s does not say it began before the period", e.Kind)
			}
		}
	}
}

// A task's timeline stops when it is done or failed. Its session holds its
// slot until it ends, and is drawn that far.
func TestASessionIsDrawnPastTheEndOfItsTask(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{"done": PhaseCleanup, "failed": PhaseGap} {
		s, now := retentionClock(t)
		start := *now
		repo, plan := repoPlan(t, s)
		task := newTask(t, s, repo.ID, plan.ID)
		approve(t, s, plan)
		dispatch(t, s, task)
		edit(t, s.Store, func(tx *Tx) {
			at := tx.attempt(tx.item(task.ID).Attempt)
			at.Host, at.State, at.Started = "mac", "running", start
			tx.PutAttempt(at)
		})
		*now = start.Add(time.Hour)
		if state == "done" {
			complete(t, s, task.ID, "")
		} else {
			call(t, s, op, Request{Op: "state", ID: task.ID, Version: itemOf(t, s, task.ID).Version, State: "failed", Body: "gave up"})
		}
		*now = start.Add(5 * time.Hour)
		session := reportFor(t, s, start, time.Time{}).Hosts[0].Rows[0].Sessions[0]
		last := session.Phases[len(session.Phases)-1]
		if !session.Open || last != (ProgressPhase{Phase: want, From: start.Add(time.Hour), To: *now}) {
			t.Errorf("%s: open %t, drawn %+v, want %s from its end to now", state, session.Open, session.Phases, want)
		}
		// A period wholly after it has the session too.
		session = reportFor(t, s, start.Add(2*time.Hour), time.Time{}).Hosts[0].Rows[0].Sessions[0]
		if len(session.Phases) != 1 || session.Phases[0].Phase != want || !session.Phases[0].From.Equal(session.From) {
			t.Errorf("%s: a later period draws %+v, want %s throughout", state, session.Phases, want)
		}
	}
}

// A failed task whose session is found dead later failed once, in whichever
// period that was.
func TestAFailureIsListedOnlyInItsPeriod(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	start := *now
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	dispatch(t, s, task)
	*now = start.Add(time.Hour)
	failed := call(t, s, op, Request{Op: "state", ID: task.ID, Version: itemOf(t, s, task.ID).Version, State: "failed", Body: "gave up"}).Item
	*now = start.Add(3 * time.Hour)
	if _, err := s.EndDead(failed.Attempt, "its window is gone", ""); err != nil {
		t.Fatal(err)
	}
	*now = start.Add(4 * time.Hour)
	eventOf(t, reportFor(t, s, start, start.Add(2*time.Hour)), ProgressTaskFailed)
	for _, kind := range kindsOf(reportFor(t, s, start.Add(2*time.Hour), time.Time{})) {
		if kind == ProgressTaskFailed {
			t.Error("the failure is listed again in the next period")
		}
	}
}

// A failure that a session's death was says why, and only once that it failed.
func TestAFailureSaysWhatEndedIt(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	edit(t, s.Store, func(tx *Tx) {
		it := tx.item(task.ID)
		it.State = "failed"
		tx.PutItem(it)
		tx.AppendUpdate(coordinatorActor, Request{ID: task.ID}, "execution-ended", EndFailed+": its window is gone", now.Add(time.Minute))
	})
	start := *now
	*now = start.Add(time.Hour)
	if e := eventOf(t, reportFor(t, s, start, time.Time{}), ProgressTaskFailed); e.Text != "its window is gone" {
		t.Errorf("the failure says %q", e.Text)
	}
}

// A question that the coordinator withdrew was not answered, unless that came
// after the period.
func TestAWithdrawnQuestionIsUnanswered(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	start := *now
	edit(t, s.Store, func(tx *Tx) {
		for i, by := range []Actor{op, coordinatorActor} {
			q := tx.AppendUpdate(op, Request{ID: task.ID, RequiresReply: true, Recipient: "operator"}, "ask", "Which?", start.Add(time.Duration(2*i)*time.Hour))
			tx.AppendUpdate(by, Request{ID: task.ID, ReplyTo: q.ID}, "resolved", ResolutionWithdrawn+"\nstopped", start.Add(time.Duration(2*i+1)*time.Hour))
		}
	})
	*now = start.Add(5 * time.Hour)
	for until, want := range map[time.Duration][]bool{5 * time.Hour: {false, false, true, false}, 150 * time.Minute: {false, false, false, true}} {
		var got []bool
		for _, e := range reportFor(t, s, start, start.Add(until)).Events {
			got = append(got, e.Unanswered, e.Open)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("until %v: unanswered and open %v, want %v", until, got, want)
		}
	}
}

// A timeline reads only some kinds of update, and several tasks' at once: both
// give the events that a task's whole thread gives.
func TestABatchReadGivesATasksWholeTimeline(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	kinds := []string{"created", "say", "execution", "execution-ended", "ask", "reply", "decision", "resolved", KindPaneAnswer, KindPaneMessage, KindStep, "state", "held",
		"complete-external", KindOverride, Cleaned, "merge-request", MergeTurn, MergeMerged, MergeRefused, MergeWithdrawn, KindIntegrateRequest, KindIntegrateTurn, KindIntegrated,
		KindIntegrateRefused, KindIntegrateWithdrawn, KindFinalAsk, KindFinalTurn, KindFinalReleased, KindDelivered, "acknowledged", "unknown"}
	edit(t, s.Store, func(tx *Tx) {
		var asked []int
		for i := range 3 * len(kinds) {
			*now = now.Add(time.Minute)
			kind := kinds[i%len(kinds)]
			r := Request{ID: task.ID, RequiresReply: kind == "ask" || kind == "unknown"}
			if len(asked) > 0 && i%2 == 0 {
				r.ReplyTo = asked[i*7%len(asked)]
			}
			if i%5 == 0 {
				r.ID = plan.ID
			}
			u := tx.AppendUpdate(op, r, kind, "a1: running", *now)
			if r.ID == plan.ID {
				u.Task = task.ID
				tx.PutUpdate(u)
			}
			if r.RequiresReply || queueEnds[kind] != nil {
				asked = append(asked, u.ID)
			}
		}
		var thread []Update
		for u := range tx.UpdatesAbout(task.ID) {
			thread = append(thread, u)
		}
		want := updateEvents(tx, task.ID, thread)
		for _, ids := range [][]string{{task.ID}, {plan.ID, task.ID}} {
			read := tx.timelineRecords(ids)[task.ID].updates
			if got := updateEvents(tx, task.ID, read); len(want) < 20 || len(read) >= len(thread) || !reflect.DeepEqual(got, want) {
				t.Errorf("read with %v, %d of %d updates give %d events, want the thread's %d", ids, len(read), len(thread), len(got), len(want))
			}
		}
	})
}
