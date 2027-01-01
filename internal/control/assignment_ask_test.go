package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// asking is the one update that an ask r on as by a made.
func asking(t *testing.T, s Service, a Actor, as Assignment, r Request) Update {
	t.Helper()
	r.Op, r.ID = "ask", as.ID
	return call(t, s, a, r).Updates[0]
}

// A question goes to whoever asked for the work, holds none of it, and is
// neither in the operator's inbox nor anything that a default settles.
func TestAQuestionGoesToTheRequesterFirst(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	out := call(t, w.s, a, Request{Op: "ask", ID: strings.ToUpper(as.ID), Body: "Which version?", Choices: []string{"One", "Two"}, Undo: "One setting"})
	q := out.Updates[0]
	if q.Kind != KindAssignmentQuestion || q.Recipient != RecipientRequester || q.Item != as.ID || !q.RequiresReply || q.Undo != "One setting" || !strings.Contains(out.Next, w.own.ID) {
		t.Errorf("asked %s, next %q", Encode(q), out.Next)
	}
	got := noticesOn(t, w.s, w.own.ID)
	if len(got) != 1 || got[0].About.Question != q.ID || got[0].About.Assignment != as.ID || got[0].Told || got[0].RequiresReply {
		t.Errorf("its requester has %s", Encode(got))
	}
	if inbox := call(t, w.s, op, Request{Op: "inbox"}).Updates; len(inbox) != 0 || itemOf(t, w.s, w.own.ID).State != "running" {
		t.Errorf("the operator has %s, the task is %s", Encode(inbox), itemOf(t, w.s, w.own.ID).State)
	}
	inTx(t, w.s, func(tx *Tx) {
		for u := range tx.openAsks() {
			t.Errorf("a default could settle %+v", u)
		}
		// A pick typed in its own pane is no answer to it either.
		if on, choice := paneQuestion(tx, a, as.ID, "One", w.s.now()); on.ID != 0 || choice != "" {
			t.Errorf("a pane picks %q of %d", choice, on.ID)
		}
	})

	// It cannot answer itself. A session's answer is that session's word.
	reject(t, w.s, a, Request{Op: "reply", ReplyTo: q.ID, Body: "One"}, 403)
	answer := call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "Two"}).Updates[0]
	if answer.Kind != "reply" || answer.Author != w.executor.Name || answer.Item != as.ID {
		t.Errorf("answered %+v", answer)
	}
	inTx(t, w.s, func(tx *Tx) {
		if tx.answer(q) != answer.ID || tx.Resolution(q.ID) != 0 {
			t.Error("the reply is no answer, or counts as the operator's decision")
		}
	})
}

// Only a human settles a hard stop, and an answer is theirs to give when no one
// else is there.
func TestAHardStopGoesToTheOperator(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	direct, d := started(t, w.s, spawned(t, w.s, op, "Direct", func(q *AssignmentRequest) { q.Repo = w.plan.Repo }))
	ended, e := started(t, w.s, spawned(t, w.s, w.planning, "Left"))
	call(t, w.s, w.main, Request{Op: OpPlanningClose, ID: w.idea.ID})
	for name, c := range map[string]struct {
		as Assignment
		by Actor
		r  Request
	}{
		"a hard stop":          {as, a, Request{Body: "Delete the data?", Class: "data"}},
		"a reserved one":       {as, a, Request{Body: "Merge on red?", Reserved: "red-merge"}},
		"one it sends there":   {as, a, Request{Body: "Which do you want?", Recipient: "operator"}},
		"one of their own":     {direct, d, Request{Body: "Which?"}},
		"a closed requester's": {ended, e, Request{Body: "Which?"}},
	} {
		q := asking(t, w.s, c.by, c.as, c.r)
		if q.Kind != "ask" || q.Recipient != "operator" {
			t.Errorf("%s: %+v", name, q)
		}
		if got := call(t, w.s, op, Request{Op: "inbox"}).Updates; len(got) != 1 || got[0].ID != q.ID {
			t.Errorf("%s: the inbox has %s", name, Encode(got))
		}
		if got := call(t, w.s, op, Request{Op: "summary"}).Summary; !strings.Contains(Encode(got), q.Body) {
			t.Errorf("%s: the summary lacks it", name)
		}
		call(t, w.s, op, Request{Op: "overview"})
		if got := refusedWith(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "Yes"}); got != 403 {
			t.Errorf("%s answered by a session: HTTP %d", name, got)
		}
		reject(t, w.s, c.by, Request{Op: "resolve", ReplyTo: q.ID, Body: "Yes"}, 403)
		call(t, w.s, op, Request{Op: "reply", ReplyTo: q.ID, Body: "Looking"})
		inTx(t, w.s, func(tx *Tx) {
			if tx.answer(q) != 0 {
				t.Errorf("%s: a remark decided it", name)
			}
		})
		call(t, w.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "No"})
		inTx(t, w.s, func(tx *Tx) {
			if tx.answer(q) == 0 {
				t.Errorf("%s: the decision is no answer", name)
			}
		})
	}
	// A session asks on its own assignment only.
	reject(t, w.s, w.executor, Request{Op: "ask", ID: as.ID, Body: "Well?"}, 403)
	reject(t, w.s, a, Request{Op: "ask", ID: as.ID}, 400)
}

// An end leaves no question open, unless the assignment can be tried again.
func TestAnEndWithdrawsWhatItAsked(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for _, c := range []struct {
		end  string
		open bool
	}{{OpAssignmentFinish, false}, {OpAssignmentFail, true}} {
		as, a := started(t, w.s, spawned(t, w.s, w.executor, c.end))
		clarify, human := asking(t, w.s, a, as, Request{Body: "Which?"}), asking(t, w.s, a, as, Request{Body: "May I?", Class: "security"})
		stepped(t, w.s, a, onIt(c.end, as, "Over"))
		inTx(t, w.s, func(tx *Tx) {
			for _, q := range []Update{clarify, human} {
				if open := tx.answer(q) == 0; open != c.open {
					t.Errorf("after %s, question %d is open: %v", c.end, q.ID, open)
				}
			}
		})
		if got := refusedWith(t, w.s, w.executor, Request{Op: "reply", ReplyTo: clarify.ID, Body: "One"}); (got == 0) != c.open {
			t.Errorf("a reply after %s: HTTP %d", c.end, got)
		}
		if got := refusedWith(t, w.s, w.executor, Request{Op: "say", ID: as.ID, Body: "More"}); (got == 0) != c.open {
			t.Errorf("a message after %s: HTTP %d", c.end, got)
		}
	}
}

// An answered question stays so through its session's end, in every read.
func TestAnEndKeepsWhatWasAnswered(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for _, end := range []string{OpAssignmentFinish, OpAssignmentStop} {
		as, a := started(t, w.s, spawned(t, w.s, w.executor, end))
		q, open := asking(t, w.s, a, as, Request{Body: "Which?"}), asking(t, w.s, a, as, Request{Body: "And then?"})
		call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "The first"})
		second := call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "No, the second"}).Updates[0]
		stepped(t, w.s, a, onIt(end, as, "Over"))
		out := call(t, w.s, op, Request{Op: "updates", ID: as.ID})
		want := QuestionStatus{ID: q.ID, State: "resolved", Replies: 2, Resolution: second.ID}
		if len(out.Questions) != 2 || out.Questions[0] != want || out.Questions[1].ID != open.ID || !out.Questions[1].Withdrawn {
			t.Errorf("after %s: %+v, want %+v", end, out.Questions, want)
		}
		for _, u := range out.Updates {
			if _, withdrawn := u.Withdrawn(); withdrawn && u.ReplyTo == q.ID {
				t.Errorf("after %s the answered question is withdrawn", end)
			}
		}
		i := slices.IndexFunc(contextBy(t, w.s, op, as.ID).Questions, func(c ContextQuestion) bool { return c.ID == q.ID })
		if got := contextBy(t, w.s, op, as.ID).Questions[i]; got.Answer != second.ID || got.Answered != "No, the second" || got.Answers != 2 {
			t.Errorf("after %s the context has %+v", end, got)
		}
	}
}

// What the operator decides of a question that a session answered is its answer
// in every read, and the last.
func TestTheOperatorsDecisionIsOverASessionsAnswer(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	for name, decide := range map[string]func(q Update) Update{
		"resolved": func(q Update) Update {
			return call(t, w.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "No: two"}).Updates[0]
		},
		"typed in its pane": func(q Update) Update {
			storeWrite(t, w.s, func(tx *Tx) {
				u := tx.AppendUpdate(a, Request{ID: as.ID}, KindPaneMessage, "No, take two then", w.s.now())
				u.Pane = &PaneText{Vouched: true, At: w.s.now()}
				tx.PutUpdate(u)
			})
			return call(t, w.s, a, Request{Op: "answered", ReplyTo: q.ID, Body: "No: two", Quote: "take two"}).Updates[0]
		},
	} {
		q := asking(t, w.s, a, as, Request{Body: "Which, " + name + "?"})
		call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "One"})
		decision := decide(q)
		got := contextBy(t, w.s, w.executor, as.ID).Questions[0]
		if got.ID != q.ID || got.Answer != decision.ID || got.Answered != "No: two" || got.Answers != 2 {
			t.Errorf("%s: the context has %+v, decided in %s", name, got, Encode(decision))
		}
		status := call(t, w.s, op, Request{Op: "updates", ID: as.ID}).Questions
		if last := status[len(status)-1]; last.Resolution != decision.ID || last.Replies != 1 || last.Withdrawn {
			t.Errorf("%s: the status is %+v", name, last)
		}
		reject(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "One after all"}, 409)
	}
}

// An answer that changes after the end is the operator's alone to change, and
// whoever asked for the work hears of it.
func TestAnAnswerChangedAfterTheEndReachesTheRequester(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for _, by := range []string{"reply", "resolve"} {
		as, a := started(t, w.s, spawned(t, w.s, w.executor, by))
		q := asking(t, w.s, a, as, Request{Body: "Which?"})
		call(t, w.s, op, Request{Op: "reply", ReplyTo: q.ID, Body: "One"})
		stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "Found"))
		before := len(noticesOn(t, w.s, w.own.ID))
		reject(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "Three"}, 409)
		u := call(t, w.s, op, Request{Op: by, ReplyTo: q.ID, Body: "Two"}).Updates[0]
		got := noticesOn(t, w.s, w.own.ID)[before:]
		if len(got) != 1 || got[0].About.Correction != u.ID || got[0].About.Assignment != as.ID {
			t.Errorf("after a %s: %s", by, Encode(got))
		}
	}
}

// What the operator picks in the session's pane is their word, not the session's.
func TestAPickInThePaneIsTheOperators(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	q := asking(t, w.s, a, as, Request{Body: "May I?", Class: "security", Choices: []string{"Yes", "No"}})
	storeWrite(t, w.s, func(tx *Tx) { tx.AppendUpdate(a, Request{ID: as.ID, ReplyTo: q.ID}, KindPaneAnswer, "No", w.s.now()) })
	if got := contextBy(t, w.s, a, as.ID).Questions[0]; got.By != op.Name || got.Answered != "No" || len(got.Choices) != 2 {
		t.Errorf("its own session reads %+v", got)
	}
	if got := contextBy(t, w.s, w.executor, as.ID).Questions[0]; got.By != "" || got.Answered != "" || got.Answer == 0 {
		t.Errorf("another session reads %+v", got)
	}
}

// A repository that decides without the operator does not decide for them here.
func TestNoSettingSettlesAnAssignmentsQuestion(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	call(t, w.s, op, Request{Op: "unattended", ID: w.plan.Repo, Version: itemOf(t, w.s, w.plan.Repo).Version, Setting: &Setting{Mode: "on", Wait: "0s"}})
	first := 0
	r := Request{Body: "Which?", Class: "product", Choices: []string{"One", "Two"}, Recommended: &first, Undo: "An edit"}
	q := asking(t, w.s, a, as, r)
	if err := w.s.SweepDecisions(); err != nil {
		t.Fatal(err)
	}
	if got := call(t, w.s, op, Request{Op: "inbox"}).Updates; len(got) != 1 || got[0].ID != q.ID {
		t.Errorf("the inbox has %s", Encode(got))
	}
	// The same question of a task's is settled at once.
	r.Op, r.ID = "ask", w.own.ID
	if got := call(t, w.s, w.executor, r).Updates; len(got) < 2 || got[1].Kind != "decision" {
		t.Errorf("of a task: %s", Encode(got))
	}
}

// The operator's reply holds over any session's, before and after it.
func TestTheOperatorsReplyIsOverASessionsAnswer(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	q := asking(t, w.s, a, as, Request{Body: "Which?"})
	call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "One"})
	theirs := call(t, w.s, op, Request{Op: "reply", ReplyTo: q.ID, Body: "Two"}).Updates[0]
	call(t, w.s, w.planner, Request{Op: "reply", ReplyTo: q.ID, Body: "Three"})
	got := contextBy(t, w.s, a, as.ID)
	if len(got.Questions) != 1 || got.Questions[0].Answer != theirs.ID || got.Questions[0].By != op.Name || got.Questions[0].Answers != 3 || len(got.Messages) != 0 {
		t.Errorf("the context: %s", Encode(got))
	}
	if status := call(t, w.s, op, Request{Op: "updates", ID: as.ID}).Questions; status[0].Resolution != theirs.ID {
		t.Errorf("the status: %+v", status)
	}
}

// What the operator puts in place of a decision, or of a ruling, is what a fresh
// reader finds, and the decision is listed with the assignment's repository.
func TestAnOverturnCorrectsAnAssignment(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	q := asking(t, w.s, a, as, Request{Body: "Which?", Class: "product"})
	call(t, w.s, op, Request{Op: "reply", ReplyTo: q.ID, Body: "Looking into it"})
	d := call(t, w.s, op, Request{Op: "decide", ReplyTo: q.ID, Body: "One", DecisionWhy: "Simple", Undo: "An edit"}).Updates[0]
	if got := contextBy(t, w.s, a, as.ID); got.Questions[0].Answered != "One" || len(got.Messages) != 1 || got.Messages[0].Text != "Looking into it" {
		t.Errorf("decided: %s", Encode(got))
	}
	ruling := call(t, w.s, a, Request{Op: "say", ID: as.ID, Recipient: "operator", Body: "A digest\n\nRuling (risk: review): Keep both"}).Updates[0]
	for _, id := range []string{w.plan.Repo, w.farPlan.Repo} {
		got := call(t, w.s, op, Request{Op: "decisions", Item: Item{Repo: id}}).Decisions
		if want := map[bool]int{true: 2}[id == w.plan.Repo]; len(got) != want {
			t.Errorf("decisions of %s: %s", id, Encode(got))
		}
	}
	for _, c := range []struct {
		of   int
		body string
	}{{d.ID, "Two instead"}, {ruling.ID, "Keep the first"}} {
		out := call(t, w.s, op, Request{Op: "overturn", ReplyTo: c.of, Body: c.body}).Updates
		if len(out) != 1 || out[0].Item != as.ID {
			t.Errorf("overturned %d: %s", c.of, Encode(out))
		}
	}
	got := contextBy(t, w.s, a, as.ID)
	if got.Questions[0].Answered != "Two instead" || got.Questions[0].By != op.Name || got.Messages[0].Text != "Keep the first" || len(got.Messages) != 2 {
		t.Errorf("overturned: %s", Encode(got))
	}
	if as := assignmentOf(t, w.s, as.ID); as.State != AssignmentRunning {
		t.Errorf("an overturn left it %s", as.State)
	}
	if got := noticesOn(t, w.s, w.own.ID); len(got) != 0 {
		t.Errorf("its session knows, and its requester has %s", Encode(got))
	}

	// After the end no session of its own reads the correction: its requester does.
	late := asking(t, w.s, a, as, Request{Body: "And then?", Class: "product"})
	d = call(t, w.s, op, Request{Op: "decide", ReplyTo: late.ID, Body: "Stop there", DecisionWhy: "Simple", Undo: "An edit"}).Updates[0]
	stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "Found"))
	u := call(t, w.s, op, Request{Op: "overturn", ReplyTo: d.ID, Body: "Go further"}).Updates[0]
	back := noticesOn(t, w.s, w.own.ID)
	if len(back) != 2 || back[1].About.Correction != u.ID || back[1].Told || !strings.Contains(back[1].Body, "Go further") {
		t.Errorf("its requester has %s", Encode(back))
	}
}

// Whoever asked is gone once nothing starts them again: a planner whose plan has
// its tasks, and a conversation that the operator closed.
func TestARequesterThatHandedOffIsGone(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	plan := w.ownerOf(t, w.planner)
	for name, c := range map[string]struct {
		by    Actor
		leave func()
	}{
		"planner": {w.planner, func() {
			newTask(t, w.s, w.plan.Repo, plan)
			storeWrite(t, w.s, func(tx *Tx) {
				item := tx.item(plan)
				item.State = "planned"
				tx.PutItem(item)
			})
			if got := contextBy(t, w.s, op, spawned(t, w.s, w.planner, "Still there").ID); got.RequesterGone {
				t.Error("a planner at work on a planned plan is gone")
			}
			storeWrite(t, w.s, func(tx *Tx) {
				at := tx.attempt(w.planner.Attempt)
				at.State = "ended"
				tx.PutAttempt(at)
			})
		}},
		"initiative": {w.main, func() { call(t, w.s, op, Request{Op: OpSessionClose, ID: w.in.ID}) }},
	} {
		as, a := started(t, w.s, spawned(t, w.s, c.by, "For the "+name, func(q *AssignmentRequest) { q.Work = []string{w.single.ID} }))
		early := asking(t, w.s, a, as, Request{Body: "Which?"})
		c.leave()
		if got := contextBy(t, w.s, a, as.ID); early.Kind != KindAssignmentQuestion || !got.RequesterGone {
			t.Errorf("the %s is not gone: %s", name, Encode(got))
		}
		wait := Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version, WaitFor: []string{fmt.Sprint(early.ID)}}
		if got := call(t, w.s, a, wait).Settled; !slices.Equal(got, wait.WaitFor) {
			t.Errorf("a wait for the %s: settled %v", name, got)
		}
		late := asking(t, w.s, a, as, Request{Body: "Which then?"})
		if late.Recipient != "operator" {
			t.Errorf("after the %s left: %+v", name, late)
		}
		wait.WaitFor = []string{fmt.Sprint(late.ID)}
		if as = stepped(t, w.s, a, wait); as.State != AssignmentWaiting {
			t.Errorf("a wait for the operator: %+v", as)
		}
		stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "Found"))
		if got := noticesOn(t, w.s, w.single.ID); !slices.ContainsFunc(got, func(u Update) bool { return u.About.Assignment == as.ID && u.Told }) {
			t.Errorf("the work it was for lacks the %s's pointer: %s", name, Encode(got))
		}
	}
}

// Every session of the repository writes to an assignment, and none of another.
func TestAnAssignmentTakesMessages(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as := spawned(t, w.s, w.executor, "Find out")
	far := spawned(t, w.s, op, "Far", func(q *AssignmentRequest) { q.Repo = w.farPlan.Repo })
	for kind, a := range w.sessions() {
		u := call(t, w.s, a, Request{Op: "say", ID: as.ID, Body: "From " + kind}).Updates[0]
		if u.Item != as.ID || u.Author != a.Name {
			t.Errorf("by the %s session: %+v", kind, u)
		}
		reject(t, w.s, a, Request{Op: "say", ID: far.ID, Body: "x"}, 403)
	}
	reject(t, w.s, op, Request{Op: "say", ID: "s999", Body: "x"}, 404)
}

// The notice of a question holds while its asker goes on, until the answer.
// A requester that ends leaves no one to answer, so nothing waits for that, and
// the question can go to the operator.
func TestAQuestionOutlivesItsNoticeAndItsRequester(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	parent, p := started(t, w.s, spawned(t, w.s, w.executor, "Parent"))
	as, a := started(t, w.s, spawned(t, w.s, p, "Child"))
	early, late := asking(t, w.s, a, as, Request{Body: "Which?"}), asking(t, w.s, a, as, Request{Body: "How deep?"})
	as = stepped(t, w.s, a, Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version, WaitFor: []string{fmt.Sprint(early.ID)}})
	got := noticesOn(t, w.s, parent.ID)
	if len(got) != 2 || got[0].About.Question != early.ID || got[0].About.Version == as.Version || !strings.Contains(got[0].Body, "Which?") {
		t.Errorf("the notices: %s", Encode(got))
	}
	inTx(t, w.s, func(tx *Tx) {
		if tx.answer(early) != 0 || tx.unheard(as, early) {
			t.Error("a question went with the version it was asked at")
		}
	})
	if got := contextBy(t, w.s, a, as.ID); got.RequesterGone || len(got.Settled) != 0 {
		t.Errorf("its requester is there: %s", Encode(got))
	}

	stepped(t, w.s, p, onIt(OpAssignmentFinish, parent, "Done without it"))
	if got := contextBy(t, w.s, a, as.ID); !got.RequesterGone || !slices.Equal(got.Settled, as.WaitFor) || got.Questions[0].Answer != 0 {
		t.Errorf("its requester is gone: %s", Encode(got))
	}
	as = stepped(t, w.s, a, onIt(OpAssignmentResume, as, ""))
	again := call(t, w.s, a, Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version, WaitFor: []string{fmt.Sprint(late.ID)}})
	if !slices.Equal(again.Settled, []string{fmt.Sprint(late.ID)}) || again.Assignment.State != AssignmentRunning {
		t.Errorf("a wait for no one: %s", Encode(again))
	}
	human := asking(t, w.s, a, as, Request{Body: "How deep?"})
	if human.Recipient != "operator" {
		t.Errorf("asked again: %+v", human)
	}
	as = stepped(t, w.s, a, Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version, WaitFor: []string{fmt.Sprint(human.ID)}})
	if as.State != AssignmentWaiting {
		t.Errorf("a wait for the operator: %+v", as)
	}
	// Whoever reads it can still answer.
	call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: early.ID, Body: "The first"})
	inTx(t, w.s, func(tx *Tx) {
		if tx.answer(early) == 0 {
			t.Error("a late answer is none")
		}
	})
}

// A wait names what it is for, and does not begin when that came first. It can
// only be for what its own session asked, so no two wait for each other.
func TestAWaitKnowsWhatCameFirst(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Parent"))
	one, two := spawned(t, w.s, a, "One"), spawned(t, w.s, a, "Two")
	q := asking(t, w.s, a, as, Request{Body: "Which?"})
	wait := func(refs ...string) Request {
		return Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version, WaitFor: refs}
	}
	got := call(t, w.s, a, wait(strings.ToUpper(one.ID), fmt.Sprint(q.ID)))
	if as = *got.Assignment; as.State != AssignmentWaiting || !slices.Equal(as.WaitFor, []string{one.ID, fmt.Sprint(q.ID)}) || !strings.Contains(as.Reason, one.ID) || len(got.Settled) != 0 {
		t.Fatalf("it waits: %s", Encode(got))
	}
	settled := func() []string { return call(t, w.s, a, Request{Op: OpAssignmentShow, ID: as.ID}).Context.Settled }
	if got := settled(); len(got) != 0 {
		t.Errorf("settled before anything came: %v", got)
	}
	call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: "The first"})
	_, c := started(t, w.s, one)
	asking(t, w.s, c, one, Request{Body: "How deep?"})
	if got := settled(); !slices.Equal(got, as.WaitFor) {
		t.Errorf("settled: %v", got)
	}
	as = stepped(t, w.s, a, onIt(OpAssignmentResume, as, ""))
	if as.State != AssignmentRunning || as.WaitFor != nil {
		t.Errorf("it resumed as %+v", as)
	}
	// The answer, a child's question and a child's end each came before.
	ends(t, w.s, two, "Found")
	for _, ref := range []string{fmt.Sprint(q.ID), one.ID, two.ID} {
		r := wait(ref)
		r.Key = "wait " + ref
		got := call(t, w.s, a, r)
		if !slices.Equal(got.Settled, []string{ref}) || !reflect.DeepEqual(got.Assignment, &as) {
			t.Errorf("a wait for %s: %s", ref, Encode(got))
		}
		if again := call(t, w.s, a, r); !reflect.DeepEqual(again, got) {
			t.Errorf("its retry: %s", Encode(again))
		}
	}
	child, k := started(t, w.s, spawned(t, w.s, a, "Three"))
	for name, ref := range map[string]string{"itself": child.ID, "its parent": as.ID, "its sibling": one.ID, "another's question": fmt.Sprint(q.ID), "a task": w.own.ID, "none there": "s999", "nothing": ""} {
		if got := refusedWith(t, w.s, k, Request{Op: OpAssignmentWait, ID: child.ID, Version: child.Version, WaitFor: []string{ref}}); got != 400 {
			t.Errorf("a wait for %s: HTTP %d", name, got)
		}
	}
	if got := refusedWith(t, w.s, k, Request{Op: OpAssignmentWait, ID: child.ID, Version: child.Version, WaitFor: make([]string, assignmentWorkMax+1)}); got != 400 {
		t.Errorf("a wait for too much: HTTP %d", got)
	}
}
