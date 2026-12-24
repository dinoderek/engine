package control

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"
)

// heldAfter fails the test unless task still waits on question.
func heldAfter(t *testing.T, s Service, task string, question int, after string) {
	t.Helper()
	st := mustSnapshot(t, s)
	if st.Items[task].State != "needs-human" || OwnQuestion(st.tx(), task) != question {
		t.Fatalf("after %s: task %s, open question %d; want it held by %d", after, st.Items[task].State, OwnQuestion(st.tx(), task), question)
	}
}

func TestChatKeepsTheTaskHeldAndAnsweredRestoresItOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, question, priv := paneSession(t, s)
	for _, text := range []string{"What machine?", "Tell me more. Why do we need to run every test?"} {
		out := call(t, s, worker, vouched(priv, worker.Attempt, text, s.now()))
		if len(out.Updates) != 1 || out.Updates[0].Kind != KindPaneMessage || out.Updates[0].Body != text || out.Updates[0].ReplyTo != question.ID {
			t.Fatalf("updates %+v, want %q as chat about question %d", out.Updates, text, question.ID)
		}
		heldAfter(t, s, task.ID, question.ID, text)
	}
	said := call(t, s, worker, vouched(priv, worker.Attempt, "Sure, do it,\nbut on devbox.", s.now())).Updates[0]
	heldAfter(t, s, task.ID, question.ID, "the operator's own words")
	record := Request{Op: "answered", Key: "once", ReplyTo: question.ID, Body: "Approve, on devbox", Quote: "do it, but on devbox."}
	out := call(t, s, worker, record)
	got := out.Updates[0]
	if got.Kind != "resolved" || got.Author != "operator" || got.ReplyTo != question.ID || got.Item != task.ID ||
		!strings.HasPrefix(got.Body, "Approve, on devbox\n") || !strings.Contains(got.Body, "“…do it, but on devbox.”") ||
		got.Quote == nil || *got.Quote != (PaneQuote{Text: record.Quote, Message: said.ID, Attempt: worker.Attempt}) {
		t.Fatalf("resolution %+v, want the operator's, with its quote", got)
	}
	if len(out.Updates) != 2 || out.Updates[1].Kind != "state" {
		t.Fatalf("updates %+v, want the resolution and one restored state", out.Updates)
	}
	call(t, s, worker, record) // a retry
	st, restored := mustSnapshot(t, s), 0
	for _, u := range st.Updates {
		if u.ID > got.ID && u.Kind == "state" {
			restored++
		}
	}
	if st.Items[task.ID].State != "running" || restored != 1 {
		t.Errorf("task %s, restored %d times; want it running, once", st.Items[task.ID].State, restored)
	}
	record.Key = "again"
	_, err := s.Execute(worker, record)
	refusedAs(t, err, question.ID, got.ID)
}

func TestAnsweredRefusesAQuoteNoVouchedMessageHolds(t *testing.T) {
	t.Parallel()
	const words = "Go ahead with it"
	for name, post := range map[string]func(Service, ed25519.PrivateKey, string) Request{
		"an invented quote": func(s Service, k ed25519.PrivateKey, a string) Request {
			return vouched(k, a, "What does it cost?", s.now())
		},
		"typed before the question": func(s Service, k ed25519.PrivateKey, a string) Request {
			return vouched(k, a, words, s.now().Add(-time.Minute))
		},
		"typed at an unknown time": func(_ Service, k ed25519.PrivateKey, a string) Request {
			return vouched(k, a, words, time.Time{})
		},
		"unsigned": func(s Service, _ ed25519.PrivateKey, _ string) Request {
			return Request{Op: "pane-input", Body: words, Pane: &PaneInput{Transcript: true, At: s.now()}}
		},
		"missing from the transcript": func(s Service, k ed25519.PrivateKey, a string) Request {
			r := vouched(k, a, words, s.now())
			r.Pane.Transcript = false
			return r
		},
		"a harness command": func(s Service, k ed25519.PrivateKey, a string) Request {
			return vouched(k, a, "/btw "+words, s.now())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, worker, question, priv := paneSession(t, s)
			call(t, s, worker, post(s, priv, worker.Attempt))
			_, err := s.Execute(worker, Request{Op: "answered", Key: Secret(), ReplyTo: question.ID, Body: "Approve", Quote: words})
			var p *Problem
			if !errors.As(err, &p) || p.Status != 409 || p.Reason != ReasonNoQuote {
				t.Fatalf("answered: %v, want a 409 %s", err, ReasonNoQuote)
			}
			heldAfter(t, s, task.ID, question.ID, "the refusal")
		})
	}
}

func TestAnsweredRefusesAMessageRecordedJustBeforeTheQuestion(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, first, priv := paneSession(t, s)
	const words = "Go ahead with it"
	call(t, s, worker, vouched(priv, worker.Attempt, words, s.now()))
	call(t, s, op, Request{Op: "resolve", ReplyTo: first.ID, Body: "Approve"})
	asked := s.now().Add(20 * time.Second) // within the clock skew
	s.Now = func() time.Time { return asked }
	question := call(t, s, worker, approveOrReject(task.ID, "Drop the table?")).Updates[0]
	reject(t, s, worker, Request{Op: "answered", ReplyTo: question.ID, Body: "Approve", Quote: words}, 409)
	heldAfter(t, s, task.ID, question.ID, "a quote from before the question")
}

func TestAnsweredIsForTheSessionsOwnQuestion(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, question, priv := paneSession(t, s)
	theirs := call(t, s, op, approveOrReject(task.ID, "Ship it?")).Updates[0]
	say := call(t, s, worker, vouched(priv, worker.Attempt, "Do both", s.now())).Updates[0]
	answered := func(id int) Request {
		return Request{Op: "answered", ReplyTo: id, Body: "Approve", Quote: "Do both"}
	}
	reject(t, s, worker, answered(theirs.ID), 403)
	reject(t, s, op, answered(question.ID), 403)
	reject(t, s, coordinatorActor, answered(question.ID), 403)
	reject(t, s, worker, answered(say.ID), 404)
	reject(t, s, worker, Request{Op: "answered", ReplyTo: question.ID, Body: "Approve"}, 400)
	reject(t, s, worker, Request{Op: "answered", ReplyTo: question.ID, Quote: "Do both"}, 400)
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Body: "Done", Quote: "Do both"}, 400)
	heldAfter(t, s, task.ID, question.ID, "every refusal")
}

func TestAReplyThatStartsWithAPathIsChatThatCanBeQuoted(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, question, priv := paneSession(t, s)
	if u := call(t, s, worker, vouched(priv, worker.Attempt, "/tmp/x is fine", s.now())).Updates[0]; u.Kind != KindPaneMessage || u.ReplyTo != question.ID {
		t.Fatalf("got %+v, want chat about question %d", u, question.ID)
	}
	call(t, s, worker, Request{Op: "answered", ReplyTo: question.ID, Body: "Approve, in /tmp/x", Quote: "/tmp/x is fine"})
	if got := mustSnapshot(t, s).Items[task.ID].State; got != "running" {
		t.Errorf("task %s", got)
	}
}

func TestAnsweredResolvesTheQuestionTheTaskAskedOnItsPlan(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, first, priv := paneSession(t, s)
	call(t, s, op, Request{Op: "resolve", ReplyTo: first.ID, Body: "Approve"})
	question := call(t, s, worker, Request{Op: "ask", ID: task.Plan, Body: "The unit lane is red on main"}).Updates[0]
	if u := call(t, s, worker, vouched(priv, worker.Attempt, "Merge main, I fixed it", s.now())).Updates[0]; u.Item != task.ID || u.ReplyTo != 0 {
		t.Errorf("chat %+v, want it in the task's thread, replying to nothing there", u)
	}
	heldAfter(t, s, task.ID, question.ID, "chat about a question with no choices")
	out := call(t, s, worker, Request{Op: "answered", ReplyTo: question.ID, Body: "Merge main in", Quote: "Merge main, I fixed it"})
	if out.Updates[0].Item != task.Plan || mustSnapshot(t, s).Items[task.ID].State != "running" {
		t.Errorf("resolution %+v; want it on the plan, and the task running", out.Updates[0])
	}
}

func TestAnExactChoicePicksFromALaterQuestionButABareYesDoesNot(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, first, priv := paneSession(t, s)
	yes := 0
	later := call(t, s, worker, Request{Op: "ask", ID: task.ID, Body: "Which host?", Choices: []string{"devbox", "mac", "lab"}, Recommended: &yes}).Updates[0]
	if u := call(t, s, worker, vouched(priv, worker.Attempt, "3", s.now())).Updates[0]; u.Kind != KindPaneMessage || u.ReplyTo != first.ID {
		t.Errorf("a number the first question lacks gave %+v, want chat about it", u)
	}
	if u := call(t, s, worker, vouched(priv, worker.Attempt, "mac", s.now())).Updates[0]; u.Kind != KindPaneAnswer || u.ReplyTo != later.ID {
		t.Errorf("the later question's choice gave %+v, want it to answer %d", u, later.ID)
	}
	heldAfter(t, s, task.ID, first.ID, "the later question's answer")
	for _, choices := range [][]string{{"Yes", "No"}, {"2", "4"}} {
		call(t, s, worker, Request{Op: "ask", ID: task.ID, Body: "Delete the backups?", Choices: choices})
	}
	if u := call(t, s, worker, vouched(priv, worker.Attempt, "4", s.now())).Updates[0]; u.Kind != KindPaneMessage {
		t.Errorf("a number that is a later question's choice gave %+v, want chat", u)
	}
	if u := call(t, s, worker, vouched(priv, worker.Attempt, "yes", s.now())).Updates[0]; u.ReplyTo != first.ID || u.Body != "Approve" {
		t.Errorf("a bare yes gave %+v, want the first question's recommendation", u)
	}
}

func TestPaneTextRecordsWhenTheOperatorLastSpoke(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, worker, _, priv := paneSession(t, s)
	spoke := func() time.Time { return mustSnapshot(t, s).Attempts[worker.Attempt].OperatorSpoke }
	at := s.now().Add(-10 * time.Second)
	call(t, s, worker, vouched(priv, worker.Attempt, "What machine?", at))
	if !spoke().Equal(at) {
		t.Errorf("spoke %v, want when it was typed, %v", spoke(), at)
	}
	call(t, s, worker, vouched(priv, worker.Attempt, "An older one, posted late", at.Add(-time.Minute)))
	call(t, s, worker, vouched(priv, worker.Attempt, "/compact", s.now()))
	if !spoke().Equal(at) {
		t.Errorf("a late post or a harness command moved it to %v", spoke())
	}
	call(t, s, worker, vouched(priv, worker.Attempt, "From a fast clock", s.now().Add(time.Hour)))
	if !spoke().Equal(s.now()) {
		t.Errorf("a fast clock gave %v, want now, %v", spoke(), s.now())
	}
}

func TestAnAskTellsItsSessionWhatClosesTheQuestion(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, first, _ := paneSession(t, s)
	call(t, s, op, Request{Op: "resolve", ReplyTo: first.ID, Body: "Approve"})
	for _, tc := range []struct {
		ask   Request
		wants []string
	}{
		{approveOrReject(task.ID, "Ship it?"), []string{`1 "Approve", 2 "Reject"`, "a bare yes, go, ok, approved for the recommended one", "do not act as if it were answered", "engine answered "}},
		{Request{Op: "ask", ID: task.ID, Body: "What now?"}, []string{"has no choices", "engine answered "}},
	} {
		out := call(t, s, worker, tc.ask)
		for _, want := range tc.wants {
			if !strings.Contains(out.Next, want) {
				t.Errorf("next %q lacks %q", out.Next, want)
			}
		}
	}
	if out := call(t, s, op, approveOrReject(task.ID, "Ship it?")); out.Next != "" {
		t.Errorf("the operator's ask was told %q", out.Next)
	}
}
