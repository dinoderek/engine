package control

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// coordinatorAt is the coordinator's actor in the timeline tests.
var coordinatorAt = Actor{Name: "coordinator", Role: "coordinator"}

// timelineFixture is a done task, its plan and its records from every
// source the server derives from: three sessions (one vanished after an
// idle spell, one at a usage limit and resumed, then moved, one released),
// a task question and a plan question with their answers, a review round
// and its disposition, two merge requests, a refresh turn, the merge and
// the cleanup.
func timelineFixture(t *testing.T, s Service) (Item, Item) {
	t.Helper()
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	edit(t, s.Store, func(tx *Tx) {
		tx.PutAttempt(Attempt{ID: "a1", Item: task.ID, Host: "devbox", Harness: "claude", State: "ended", Started: minute(0),
			Ended: minute(30), Reason: EndVanished, IdleSince: minute(5)})
		a2 := Attempt{ID: "a2", Item: task.ID, Host: "devbox", Harness: "claude", State: "ended", Started: minute(40),
			Ended: minute(120), Reason: EndMoved, ResumeAt: minute(58)}
		limited := a2
		limited.LimitedSince = minute(55)
		RecordEndedSpells(tx, limited, a2, minute(59)) // as the pass that saw it end
		tx.PutAttempt(a2)
		tx.PutAttempt(Attempt{ID: "a3", Item: task.ID, Host: "mac", Harness: "claude", State: "ended", Started: minute(125),
			Ended: minute(170), IdleSince: minute(168)})
		up := func(r Request, kind, body string, m int) Update {
			return tx.AppendUpdate(coordinatorAt, r, kind, body, minute(m))
		}
		up(Request{ID: task.ID}, "execution", "a1: running", 1)
		up(Request{ID: task.ID}, "state", "running (version 3)", 1)
		q := up(Request{ID: task.ID, Recipient: "operator", RequiresReply: true}, "ask", "Which way?", 45)
		up(Request{ID: task.ID, ReplyTo: q.ID}, "reply", "thinking", 47)
		up(Request{ID: task.ID, ReplyTo: q.ID}, "resolved", "this way", 50)
		pq := up(Request{ID: plan.ID, Recipient: "operator", RequiresReply: true}, "ask", "For the whole plan?", 60)
		pq.Task = task.ID
		tx.PutUpdate(pq)
		up(Request{ID: plan.ID, ReplyTo: pq.ID}, "resolved", "yes", 65)
		r1 := up(Request{ID: task.ID}, "merge-request", "ready", 130)
		up(Request{ID: task.ID, ReplyTo: r1.ID}, MergeTurn, "refresh", 140)
		r2 := up(Request{ID: task.ID}, "merge-request", "ready again", 150)
		up(Request{ID: task.ID}, "say", "chatter no timeline shows", 151)
		item := tx.item(task.ID)
		item.State, item.Attempt = "done", "a3"
		tx.PutItem(item)
		up(Request{ID: task.ID, ReplyTo: r2.ID}, MergeMerged, "Merged", 160)
		up(Request{ID: task.ID}, Cleaned, "cleaned", 165)
		tx.PutReview(ReviewRound{ID: "v1", Task: task.ID, Attempt: "a2", Round: 1, Reason: "initial", Model: "model-y",
			Started: minute(100), Finished: minute(110), Verdict: VerdictApproved, FindingsState: FindingsParsed,
			Disposition: &ReviewDisposition{Attempt: "a2", At: minute(112)}})
	})
	return task, plan
}

// stored is the task's stored events, in order, as text.
func stored(t *testing.T, s *Store, task string) []string {
	t.Helper()
	var out []string
	err := s.Read(context.Background(), func(tx *Tx) error {
		events := tx.TimelineOf(task)
		SortEvents(events)
		for _, e := range events {
			out = append(out, Encode(e))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// derive runs DeriveTimeline on s and returns how many it stored.
func derive(t *testing.T, s *Store, task string) int {
	t.Helper()
	var n int
	edit(t, s, func(tx *Tx) { n = DeriveTimeline(tx, task) })
	return n
}

func TestDerivingATimelineTwiceOrAfterARestartStoresNothingMore(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _ := timelineFixture(t, s)
	// Every event but the limit spell, which the pass that saw it end stored.
	if n := derive(t, s.Store, task.ID); n != 24 {
		t.Fatalf("the first derivation stored %d events: %s", n, strings.Join(stored(t, s.Store, task.ID), "\n"))
	}
	first := stored(t, s.Store, task.ID)
	if n := derive(t, s.Store, task.ID); n != 0 || !slices.Equal(stored(t, s.Store, task.ID), first) {
		t.Fatalf("a second derivation stored %d events", n)
	}
	path := s.Store.path
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openAt(t, path)
	if n := derive(t, reopened, task.ID); n != 0 || !slices.Equal(stored(t, reopened, task.ID), first) {
		t.Fatalf("a derivation after the restart stored %d events", n)
	}
}

// line is an event of a read timeline as text: its source, ID, kind and
// phase.
func line(e TimelineEvent) string {
	return fmt.Sprintf("%s:%s %s %s", e.Source, e.SourceID, e.Kind, e.Phase)
}

func TestATimelineReadsEverySourceInOrderWithItsPhases(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _ := timelineFixture(t, s)
	edit(t, s.Store, func(tx *Tx) {
		if !tx.AppendTimeline(TimelineEvent{Task: task.ID, Source: "summary", SourceID: "lane/unit", At: minute(90), End: minute(95), Kind: EventGate, Detail: "unit PASS"}) {
			t.Error("a new event was not appended")
		}
	})
	s.Now = func() time.Time { return minute(180) }
	if err := s.RecordGitHubTimes(task.ID, []TimelineEvent{
		{Source: SourceGitHub, SourceID: "pr/opened", At: minute(129), Kind: EventPROpened},
		{Source: SourceGitHub, SourceID: "ci/7/1", At: minute(131), End: minute(138), Kind: EventCI},
	}, ""); err != nil {
		t.Fatal(err)
	}
	tl := call(t, s, op, Request{Op: "timeline", ID: task.ID}).Timeline
	var got []string
	for _, e := range tl.Events {
		got = append(got, line(e))
	}
	want := []string{
		"attempt:a1/session dispatch working", "update:3 created working", "update:4 session-start working", "update:5 state working",
		"attempt:a1/idle/" + nanos(minute(5)) + " idle idle", "attempt:a1/end session-end gap",
		"attempt:a2/session retry working", "update:6 question operator", "update:7 reply operator", "update:8 answer working",
		"attempt:a2/limited/" + nanos(minute(55)) + " limited limited", "attempt:a2/resume/" + nanos(minute(58)) + " resume limited",
		"update:9 question operator", "update:10 answer working", "summary:lane/unit gate gating",
		"review:v1 review reviewing", "review:v1/disposition disposition working", "attempt:a2/end session-end gap",
		"attempt:a3/session move working", "github:pr/opened pr-opened working", "update:11 merge-request queued",
		"github:ci/7/1 ci ci", "update:12 merge-turn working", "update:13 merge-request queued", "update:15 merged cleanup",
		"update:16 cleaned cleanup", "attempt:a3/idle/" + nanos(minute(168)) + " idle cleanup", "attempt:a3/end session-end cleanup",
		"github:fetched github-fetched ",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	if p := tl.Phases; len(p) == 0 || p[0].Phase != PhaseWorking || !p[0].From.Equal(minute(0)) || p[len(p)-1].Phase != PhaseCleanup {
		t.Fatalf("phases %+v", tl.Phases)
	}
}

func TestAnUnstoredTimelineReadsFromTheRecordsWithItsOpenSpans(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _ := timelineFixture(t, s)
	edit(t, s.Store, func(tx *Tx) {
		item := tx.item(task.ID)
		item.State, item.Attempt = "running", "a4"
		tx.PutItem(item)
		tx.PutAttempt(Attempt{ID: "a4", Item: task.ID, Host: "mac", State: "running", Started: minute(200), IdleSince: minute(210)})
		tx.AppendUpdate(coordinatorAt, Request{ID: task.ID, RequiresReply: true}, "ask", "Again?", minute(220))
	})
	s.Now = func() time.Time { return minute(230) }
	before := stored(t, s.Store, task.ID)
	tl := call(t, s, op, Request{Op: "timeline", ID: task.ID}).Timeline
	last := tl.Phases[len(tl.Phases)-1]
	if last.Phase != PhaseOperator || !last.Open || !last.To.Equal(minute(230)) {
		t.Fatalf("the open question's phase: %+v", last)
	}
	open := 0
	for _, e := range tl.Events {
		if e.Open {
			open++
		}
	}
	if open != 3 { // the session, its idle spell and the question
		t.Fatalf("%d open events in %s", open, Encode(tl.Events))
	}
	if !slices.Equal(stored(t, s.Store, task.ID), before) {
		t.Fatal("a read stored events")
	}
	// A derivation stores what has ended, never what is open.
	derive(t, s.Store, task.ID)
	for _, e := range stored(t, s.Store, task.ID) {
		if strings.Contains(e, `"open":true`) || strings.Contains(e, "a4/") {
			t.Fatalf("stored an open span: %s", e)
		}
	}
}

func TestAnAppendedEventIsStoredOnceAndNeverChanged(t *testing.T) {
	t.Parallel()
	s := service(t)
	e := TimelineEvent{Task: "t9", Source: "audit", SourceID: "head", At: minute(1), Kind: "audit", Detail: "first"}
	edit(t, s.Store, func(tx *Tx) {
		if !tx.AppendTimeline(e) {
			t.Error("not appended")
		}
		again := e
		again.Detail = "second"
		if tx.AppendTimeline(again) {
			t.Error("appended twice")
		}
	})
	if got := stored(t, s.Store, "t9"); len(got) != 1 || !strings.Contains(got[0], `"detail":"first"`) {
		t.Fatalf("stored %v", got)
	}
	for name, bad := range map[string]TimelineEvent{
		"no source":   {Task: "t9", SourceID: "x", At: minute(1), Kind: "k"},
		"no time":     {Task: "t9", Source: "s", SourceID: "x", Kind: "k"},
		"backwards":   {Task: "t9", Source: "s", SourceID: "x", Kind: "k", At: minute(2), End: minute(1)},
		"still open":  {Task: "t9", Source: "s", SourceID: "x", Kind: "k", At: minute(1), Open: true},
		"no kind":     {Task: "t9", Source: "s", SourceID: "x", At: minute(1)},
		"no task":     {Source: "s", SourceID: "x", Kind: "k", At: minute(1)},
		"no sourceid": {Task: "t9", Source: "s", Kind: "k", At: minute(1)},
	} {
		err := s.Store.Write(context.Background(), func(tx *Tx) error { tx.AppendTimeline(bad); return nil })
		if err == nil {
			t.Errorf("%s: appended", name)
		}
	}
}

func TestTheTimelineReadIsScopedToTheRepository(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task, _, _ := inReview(t, s, repo, plan)
	other, b, _ := inReview(t, s, repo, *call(t, s, op, Request{Op: "get", ID: plan.ID}).Item)
	if tl := call(t, s, b, Request{Op: "timeline", ID: task.ID}).Timeline; tl == nil || tl.Task != task.ID || len(tl.Events) == 0 {
		t.Fatalf("a sibling's timeline %+v", tl)
	}
	_, elsewhere := repoPlan2(t, s)
	far := itemOf(t, s, elsewhere)
	reject(t, s, b, Request{Op: "timeline", ID: newTask(t, s, far.Repo, far.ID).ID}, 403)
	if tl := call(t, s, b, Request{Op: "timeline", ID: other.ID}).Timeline; tl == nil || tl.Task != other.ID || len(tl.Events) == 0 {
		t.Fatalf("own timeline %+v", tl)
	}
	reject(t, s, op, Request{Op: "timeline", ID: "t999"}, 404)
	reject(t, s, op, Request{Op: "timeline", ID: task.Plan}, 404)
}

func TestATimelineShowsASessionTheTextsOfItsRepository(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _ := timelineFixture(t, s)
	derive(t, s.Store, task.ID) // stored events are scoped as derived ones are
	other := approve(t, s, newPlan(t, s, task.Repo, ""))
	worker, _ := dispatch(t, s, taskAfter(t, s, task.Repo, other.ID, task.ID))
	texts := func(a Actor) map[string]string {
		out := map[string]string{}
		for _, e := range call(t, s, a, Request{Op: "timeline", ID: task.ID}).Timeline.Events {
			if e.Source == SourceUpdate {
				out[e.Kind] += "|" + e.Detail
			}
		}
		return out
	}
	got, all := texts(worker), texts(op)
	if all[EventQuestion] != "|Which way?|For the whole plan?" || all[EventAnswer] != "|this way|yes" {
		t.Fatalf("the operator's view: %q", all)
	}
	for kind, text := range all {
		if got[kind] != text {
			t.Fatalf("the task's %s updates differ: %q against %q", kind, got[kind], text)
		}
	}
	// A text of another repository's stays there, and its event does not.
	storeWrite(t, s, func(tx *Tx) {
		for u := range tx.UpdatesAfter(0, task.Plan) {
			u.Item = "p999"
			tx.PutUpdate(u)
		}
	})
	if got := texts(worker); got[EventQuestion] != "|Which way?|" || got[EventAnswer] != "|this way|" {
		t.Fatalf("a worker's view of what it may not read: %q", got)
	}
}

func TestTimelinesSurviveAYearOfRetention(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _ := timelineFixture(t, s)
	derive(t, s.Store, task.ID)
	before := stored(t, s.Store, task.ID)
	s.Now = func() time.Time { return minute(0).AddDate(1, 0, 0) }
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "a year on"})
	if !slices.Equal(stored(t, s.Store, task.ID), before) {
		t.Fatal("retention swept timeline events")
	}
}

func TestAnOutageEndsIdleSpellsAtTheLastPass(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _ := timelineFixture(t, s)
	edit(t, s.Store, func(tx *Tx) {
		tx.PutAttempt(Attempt{ID: "a4", Item: task.ID, State: "running", Started: minute(200), IdleSince: minute(205)})
		tx.SetPassAt(minute(210))
	})
	if _, outage, err := s.Store.StartPass(minute(300), time.Minute); err != nil || !outage {
		t.Fatalf("no outage: %v", err)
	}
	want := spell(task.ID, "a4", EventIdle, minute(205), minute(210))
	got := slices.DeleteFunc(stored(t, s.Store, task.ID), func(e string) bool { return !strings.Contains(e, `"a4/`) })
	if len(got) != 1 || got[0] != Encode(want) {
		t.Fatalf("stored %v, want %s", got, Encode(want))
	}
}
