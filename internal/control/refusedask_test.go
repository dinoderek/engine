package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const missingBinary = "/h/bin/claude is not an executable claude binary: it does not exist"

// refusing is a service whose coordinated plan has three todo tasks, and a
// clock the test sets.
func refusing(t *testing.T) (*Service, []Item, *time.Time) {
	t.Helper()
	s := service(t)
	now := stretch
	s.Now = func() time.Time { return now }
	repo, plan := repoPlan(t, s)
	var tasks []Item
	for range 3 {
		tasks = append(tasks, newTask(t, s, repo.ID, plan.ID))
	}
	plan = approve(t, s, plan)
	runPlan(t, s, plan.ID)
	return &s, tasks, &now
}

// refusedOn is a read of id kept from starting by devbox's claude.
func refusedOn(id string) RefusedRead {
	return RefusedRead{Item: id, Host: "devbox", Harness: "claude", Reason: missingBinary}
}

func sawRefusals(t *testing.T, s *Service, reads ...RefusedRead) {
	t.Helper()
	if err := s.SawRefusals([]string{"devbox", "spare"}, reads); err != nil {
		t.Fatal(err)
	}
}

// readTo reads reads once a minute, as passes do, until stretch+d.
func readTo(t *testing.T, s *Service, now *time.Time, d time.Duration, reads ...RefusedRead) {
	t.Helper()
	for now.Before(stretch.Add(d)) {
		*now = now.Add(time.Minute)
		if now.After(stretch.Add(d)) {
			*now = stretch.Add(d)
		}
		sawRefusals(t, s, reads...)
	}
}

// One item kept from starting is asked about once it has waited
// RefusedAskAfter, in one question holding nothing, and never again across
// passes while it waits.
func TestAnItemKeptFromStartingIsAskedAboutOnceAfterTenMinutes(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	sawRefusals(t, s, refusedOn(t1))
	readTo(t, s, now, RefusedAskAfter-time.Second, refusedOn(t1))
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 0 {
		t.Fatalf("asked before %s: %+v", RefusedAskAfter, qs)
	}
	readTo(t, s, now, RefusedAskAfter, refusedOn(t1))
	for range 3 {
		sawRefusals(t, s, refusedOn(t1))
	}
	st := mustSnapshot(t, *s)
	qs := fleetQuestions(st)
	if len(qs) != 1 {
		t.Fatalf("questions %+v", qs)
	}
	q := qs[0]
	if q.Notice != NoticeFleetQuestion || q.Lead != t1+" cannot start: devbox refuses to launch claude." ||
		!strings.HasPrefix(q.Detail, "devbox refused: "+missingBinary) ||
		!strings.Contains(q.Detail, "Stop: holds "+t1+", so it is not dispatched, until `engine task resume "+t1+"`.") || q.Body != JoinParts(q.Parts) {
		t.Errorf("question %+v", q.Parts)
	}
	if !slices.Equal(q.Choices, []string{ChoiceWaitFix, "Stop " + t1}) || *q.Recommended != 0 || q.Item != "" || q.Host != "devbox" || q.Class != "environment" {
		t.Errorf("question %+v", q)
	}
	if st.Items[t1].Held || st.Items[t1].State != "todo" {
		t.Errorf("the question held %s: %+v", t1, st.Items[t1])
	}
	if w := st.Hosts["devbox"].Refusals["claude"].Items[t1]; w.Question != q.ID || !w.Since.Equal(stretch) {
		t.Errorf("record %+v", st.Hosts["devbox"].Refusals)
	}
}

// A failed task set back to do is asked about as well, though the execution
// that gave it up still reads as running.
func TestARetriedTaskKeptFromStartingIsAskedAbout(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	edit(t, s.Store, func(tx *Tx) {
		tx.PutAttempt(Attempt{ID: "a90", Item: t1, State: "running"})
		changeItem(tx, t1, func(it *Item) { it.Attempt = "a90" })
	})
	readTo(t, s, now, RefusedAskAfter+time.Minute, refusedOn(t1))
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 1 {
		t.Errorf("questions %+v", qs)
	}
}

// A new wait starts at the read's refusal when that is earlier than the
// read, but never more than refusedGap earlier: an older refusal was not
// refused continuously since, as after a long outage or stop.
func TestANewWaitGoesBackToItsRefusalButNoFurtherThanTheGap(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1, t2 := tasks[0].ID, tasks[1].ID
	recent, old := refusedOn(t1), refusedOn(t2)
	recent.Since, old.Since = stretch.Add(-time.Minute), stretch.Add(-3*time.Hour)
	sawRefusals(t, s, recent, old)
	st := mustSnapshot(t, *s)
	items := st.Hosts["devbox"].Refusals["claude"].Items
	if !items[t1].Since.Equal(stretch.Add(-time.Minute)) || !items[t2].Since.Equal(stretch.Add(-refusedGap)) {
		t.Errorf("waits %+v", items)
	}
	if qs := fleetQuestions(st); len(qs) != 0 {
		t.Errorf("an old refusal asked at once: %+v", qs)
	}
	readTo(t, s, now, RefusedAskAfter-refusedGap, recent, old)
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 1 || !strings.HasPrefix(qs[0].Body, t2+" cannot start") {
		t.Errorf("questions at %s: %+v", RefusedAskAfter-refusedGap, qs)
	}
	readTo(t, s, now, RefusedAskAfter-time.Minute, recent, old)
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 2 || !strings.HasPrefix(qs[1].Lead, "2 items cannot start") {
		t.Errorf("questions %+v", qs)
	}
}

// One pass that does not read an item, as one that dispatches it again,
// does not end its wait; refusedMisses passes in a row do, before a
// question. Slow passes end nothing.
func TestAWaitOutlastsAPassThatDoesNotReadItButNotASpell(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1, t2 := tasks[0].ID, tasks[1].ID
	other := func(r RefusedRead) RefusedRead { r.Host = "spare"; return r }
	sawRefusals(t, s, other(refusedOn(t1)), refusedOn(t2))
	*now = stretch.Add(30 * time.Second)
	sawRefusals(t, s, refusedOn(t2))
	readTo(t, s, now, 3*time.Minute, refusedOn(t2))
	readTo(t, s, now, 10*time.Minute, other(refusedOn(t1)), refusedOn(t2))
	qs := fleetQuestions(mustSnapshot(t, *s))
	if len(qs) != 1 || qs[0].Lead != t2+" cannot start: devbox refuses to launch claude." {
		t.Fatalf("a wait one pass did not read ended: %+v", qs)
	}
	// t1 was not read by the passes at 1 and 2 minutes: its wait starts
	// again at 4.
	readTo(t, s, now, 13*time.Minute, other(refusedOn(t1)), refusedOn(t2))
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 1 {
		t.Fatalf("a wait outlasted a spell no pass read it: %+v", qs)
	}
	readTo(t, s, now, 14*time.Minute, other(refusedOn(t1)), refusedOn(t2))
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 2 || qs[1].Lead != t1+" cannot start: spare refuses to launch claude." {
		t.Errorf("questions %+v", qs)
	}
}

// Items on one host × harness share a question: a second item replaces a
// question about one, resolving it as superseded, and a third joins the
// question covering two.
func TestItemsKeptFromStartingByOnePairShareOneQuestion(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1, t2, t3 := tasks[0].ID, tasks[1].ID, tasks[2].ID
	sawRefusals(t, s, refusedOn(t1))
	readTo(t, s, now, 4*time.Minute, refusedOn(t1))
	readTo(t, s, now, RefusedAskAfter, refusedOn(t1), refusedOn(t2))
	first := fleetQuestions(mustSnapshot(t, *s))
	readTo(t, s, now, RefusedAskAfter+5*time.Minute, refusedOn(t1), refusedOn(t2), refusedOn(t3))
	st := mustSnapshot(t, *s)
	qs := fleetQuestions(st)
	if len(first) != 1 || len(qs) != 2 {
		t.Fatalf("questions %+v", qs)
	}
	group := qs[1]
	if group.Notice != NoticeFleetQuestion || group.Lead != "2 items cannot start: devbox refuses to launch claude." || !strings.HasPrefix(group.Detail, "Items: "+t1+", "+t2+".") || group.Choices[1] != "Stop them" {
		t.Errorf("group %+v", group)
	}
	if got := resolutions(st, qs[0].ID); len(got) != 1 || !strings.HasPrefix(got[0], ResolutionSuperseded+"\nby question") {
		t.Errorf("the first question resolved %q", got)
	}
	readTo(t, s, now, 3*RefusedAskAfter, refusedOn(t1), refusedOn(t2), refusedOn(t3))
	other := refusedOn(t3)
	other.Host = "spare"
	st = mustSnapshot(t, *s)
	if qs := fleetQuestions(st); len(qs) != 2 {
		t.Fatalf("a third item asked again: %+v", qs)
	}
	if w := st.Hosts["devbox"].Refusals["claude"].Items[t3]; w.Question != group.ID {
		t.Errorf("%s did not join the group: %+v", t3, w)
	}
	// An item already asked about stays with its question when another pair
	// keeps it; one not yet asked about moves.
	sawRefusals(t, s, other)
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 2 {
		t.Errorf("asked again on another pair: %+v", qs)
	}
}

// A stop holds each task the question covers, once, with one note; a task
// that started meanwhile is left alone.
func TestAStopAnswerHoldsEachTaskOnce(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1, t2 := tasks[0].ID, tasks[1].ID
	sawRefusals(t, s, refusedOn(t1), refusedOn(t2))
	readTo(t, s, now, RefusedAskAfter, refusedOn(t1), refusedOn(t2))
	q := fleetQuestions(mustSnapshot(t, *s))[0]
	call(t, *s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: q.Choices[1]})
	for range 3 {
		sawRefusals(t, s)
	}
	st := mustSnapshot(t, *s)
	held := 0
	for _, u := range st.Updates {
		if u.Kind == "held" {
			held++
		}
	}
	if !st.Items[t1].Held || !st.Items[t2].Held || held != 2 {
		t.Fatalf("held %v %v, %d updates", st.Items[t1].Held, st.Items[t2].Held, held)
	}
	notes := coordinatorNotes(st)
	if len(notes) != 1 || !strings.Contains(notes[0], "stopped 2 items.\n\nStopped: "+t1+", "+t2+".") {
		t.Errorf("notes %q", notes)
	}
	if st.Hosts["devbox"].Refusals != nil {
		t.Errorf("held tasks still wait: %+v", st.Hosts["devbox"].Refusals)
	}
	call(t, *s, op, Request{Op: "task-resume", ID: t1})
	if st := mustSnapshot(t, *s); st.Items[t1].Held {
		t.Error("task resume did not lift the hold")
	}
}

// A wait answer runs nothing, and the items are not asked about again while
// they wait.
func TestAWaitAnswerLeavesTheItemsAndAsksNoMore(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	sawRefusals(t, s, refusedOn(t1))
	readTo(t, s, now, RefusedAskAfter, refusedOn(t1))
	q := fleetQuestions(mustSnapshot(t, *s))[0]
	call(t, *s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: ChoiceWaitFix})
	readTo(t, s, now, 3*RefusedAskAfter, refusedOn(t1))
	st := mustSnapshot(t, *s)
	if st.Items[t1].Held || len(coordinatorNotes(st)) != 0 || len(fleetQuestions(st)) != 1 {
		t.Errorf("a wait did something: %+v, notes %q", st.Items[t1], coordinatorNotes(st))
	}
}

// A question resolves itself once its items have started: a refused
// dispatch that launches, and the record is dropped.
func TestARefusedQuestionResolvesItselfOnceItsItemsStart(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	out := call(t, *s, op, Request{Op: "claim", ID: t1, Body: "devbox", State: "claude"})
	r := refusedOn(t1)
	r.Since = stretch
	sawRefusals(t, s, r)
	readTo(t, s, now, RefusedAskAfter, r)
	q := fleetQuestions(mustSnapshot(t, *s))[0]
	sawRefusals(t, s, r)
	if got := resolutions(mustSnapshot(t, *s), q.ID); len(got) != 0 {
		t.Fatalf("resolved while it waits: %q", got)
	}
	launched(t, *s, out.Attempt.ID)
	sawRefusals(t, s)
	sawRefusals(t, s)
	st := mustSnapshot(t, *s)
	if got := resolutions(st, q.ID); !slices.Equal(got, []string{ResolutionStarted}) {
		t.Errorf("resolutions %q", got)
	}
	if st.Hosts["devbox"].Refusals != nil {
		t.Errorf("record %+v", st.Hosts["devbox"].Refusals)
	}
}

// A planner's refused dispatch is asked about too; a stop stops its plan's
// coordination, as `engine plan stop` does.
func TestAPlannersRefusedDispatchIsAskedAboutAndAStopStopsThePlan(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := stretch
	s.Now = func() time.Time { return now }
	_, plan := repoPlan(t, s)
	plan = approve(t, s, plan)
	runPlan(t, s, plan.ID)
	call(t, s, op, Request{Op: "claim", ID: plan.ID, Body: "devbox", State: "claude"})
	r := refusedOn(plan.ID)
	r.Since = stretch
	sawRefusals(t, &s, r)
	readTo(t, &s, &now, RefusedAskAfter, r)
	qs := fleetQuestions(mustSnapshot(t, s))
	if len(qs) != 1 || !strings.Contains(qs[0].Body, "`engine plan stop "+plan.ID+"`") {
		t.Fatalf("questions %+v", qs)
	}
	call(t, s, op, Request{Op: "resolve", ReplyTo: qs[0].ID, Body: qs[0].Choices[1]})
	sawRefusals(t, &s, r)
	st := mustSnapshot(t, s)
	if st.Items[plan.ID].Coordinating {
		t.Error("the plan still coordinates")
	}
	if notes := coordinatorNotes(st); len(notes) != 1 || !strings.Contains(notes[0], "stopped "+plan.ID) {
		t.Errorf("notes %q", notes)
	}
}

// A stop the server refuses, as it refuses a task's dispatch still in
// flight, is named in the note, and the question is not asked again.
func TestAStopTheServerRefusesIsNamedInTheNote(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	call(t, *s, op, Request{Op: "claim", ID: t1, Body: "devbox", State: "claude"})
	r := refusedOn(t1)
	r.Since = stretch
	sawRefusals(t, s, r)
	readTo(t, s, now, RefusedAskAfter, r)
	q := fleetQuestions(mustSnapshot(t, *s))[0]
	if !strings.Contains(q.Detail, "ending its dispatch as `engine task stop "+t1+"` does") {
		t.Errorf("detail %q", q.Detail)
	}
	call(t, *s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: q.Choices[1]})
	sawRefusals(t, s, r)
	sawRefusals(t, s, r)
	st := mustSnapshot(t, *s)
	if notes := coordinatorNotes(st); len(notes) != 1 || !strings.Contains(notes[0], "stopped nothing.\n\nThe server refused to stop "+t1+" (") {
		t.Errorf("notes %q", notes)
	}
	if len(fleetQuestions(st)) != 1 {
		t.Errorf("asked again: %+v", fleetQuestions(st))
	}
}

// Passes minutes apart, as slow ones are, end no wait they read.
func TestSlowPassesEndNoWait(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	for _, d := range []time.Duration{0, 3 * time.Minute, 6 * time.Minute, 9 * time.Minute} {
		*now = stretch.Add(d)
		sawRefusals(t, s, refusedOn(t1))
	}
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 0 {
		t.Fatalf("asked before %s: %+v", RefusedAskAfter, qs)
	}
	*now = stretch.Add(RefusedAskAfter)
	sawRefusals(t, s, refusedOn(t1))
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 1 {
		t.Errorf("questions %+v", qs)
	}
}

// A stop on an in-review task whose session vanished, held back from its
// resume, takes it out of the merge queue and back to todo, held, as
// `engine task stop` does, withdrawing its open question.
func TestAStopOnAVanishedInReviewTaskLeavesTheQueue(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := stretch
	s.Now = func() time.Time { return now }
	task, a, claimed := reviewed(t, s)
	call(t, s, a, ready(task.ID, good()))
	asked := call(t, s, a, Request{Op: "ask", ID: task.Plan, Body: "Which one?"}).Updates[0]
	runPlan(t, s, task.Plan)
	editAttempt(t, s.Store, claimed.Attempt.ID, func(at *Attempt) { at.LiveAt = stretch.Add(-time.Hour) })
	if at, err := s.EndDead(claimed.Attempt.ID, "window gone", ""); err != nil || at.Reason != EndVanished {
		t.Fatal(at, err)
	}
	if _, ok := mustSnapshot(t, s).Queue[task.ID]; !ok {
		t.Fatal("the vanished task left the queue")
	}
	sawRefusals(t, &s, refusedOn(task.ID))
	readTo(t, &s, &now, RefusedAskAfter, refusedOn(task.ID))
	q := fleetQuestions(mustSnapshot(t, s))[0]
	call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: q.Choices[1]})
	sawRefusals(t, &s)
	st := mustSnapshot(t, s)
	got := st.Items[task.ID]
	if _, ok := st.Queue[task.ID]; ok || got.State != "todo" || !got.Held {
		t.Fatalf("task %s held %v, queued %v", got.State, got.Held, ok)
	}
	if why, ok := st.tx().update(st.tx().Resolution(asked.ID)).Withdrawn(); !ok || why != "the operator stopped the task" {
		t.Errorf("the held task's question: %v, %q", ok, why)
	}
	kinds := map[string]int{}
	for _, u := range st.Updates {
		if u.Item == task.ID {
			kinds[u.Kind]++
		}
	}
	if kinds[MergeWithdrawn] != 1 || kinds["held"] != 1 {
		t.Errorf("updates %v", kinds)
	}
}
