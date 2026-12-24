package control

import (
	"strings"
	"testing"
	"time"
)

// deciderRig is a task whose session asks questions the agent decides after
// ten minutes, on a clock the test moves.
type deciderRig struct {
	t    *testing.T
	s    Service
	now  time.Time
	task Item
	a    Actor
}

func newDeciderRig(t *testing.T, decider string) *deciderRig {
	t.Helper()
	r := &deciderRig{t: t, s: service(t)}
	r.now = r.s.now()
	r.s.Now = func() time.Time { return r.now }
	r.task, r.a, _ = repairing(t, r.s)
	configureWait(t, r.s, r.task.ID, Setting{Mode: "on", Wait: "10m", Decider: decider})
	return r
}

func (r *deciderRig) ask(edit func(*Request)) Update {
	r.t.Helper()
	q := suggestion(r.task.ID)
	if edit != nil {
		edit(&q)
	}
	got := call(r.t, r.s, r.a, q).Updates
	if len(got) != 1 {
		r.t.Fatalf("the question was decided at once: %+v", got)
	}
	return got[0]
}

func (r *deciderRig) turns() []DeciderTurn {
	r.t.Helper()
	if err := r.s.SweepDecisions(); err != nil {
		r.t.Fatal(err)
	}
	out, err := r.s.DeciderTurns()
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// start waits the question out and starts a run on it.
func (r *deciderRig) start(q Update) int {
	r.t.Helper()
	r.now = r.now.Add(10 * time.Minute)
	if got := r.turns(); len(got) != 1 || got[0].Question.ID != q.ID || got[0].Run != 0 || !got[0].Due.Equal(r.now) {
		r.t.Fatalf("turns once due: %+v", got)
	}
	run, err := r.s.StartDecider(q.ID, "here")
	if err != nil || run == 0 {
		r.t.Fatal(run, err)
	}
	return run
}

func (r *deciderRig) end(run int, o DeciderOutcome) {
	r.t.Helper()
	if err := r.s.EndDecider(run, o); err != nil {
		r.t.Fatal(err)
	}
}

// decision is what resolved q, empty while it is open.
func (r *deciderRig) decision(q Update) Update {
	r.t.Helper()
	var out Update
	if err := r.s.Store.Read(r.t.Context(), func(tx *Tx) error { out = tx.update(tx.Resolution(q.ID)); return nil }); err != nil {
		r.t.Fatal(err)
	}
	return out
}

// notices are the messages to the operator that say text.
func (r *deciderRig) notices(text string) int {
	n := 0
	for _, u := range call(r.t, r.s, op, Request{Op: "updates", ID: r.task.ID}).Updates {
		if u.Recipient == "operator" && u.Kind == "say" && strings.Contains(u.Body, text) {
			n++
		}
	}
	return n
}

func TestTheAgentsAnswerIsTheDecision(t *testing.T) {
	t.Parallel()
	r := newDeciderRig(t, DeciderAgent)
	q := r.ask(nil)
	if got := r.turns(); len(got) != 0 {
		t.Fatalf("due before the wait: %+v", got)
	}
	run := r.start(q)
	if again, err := r.s.StartDecider(q.ID, "there"); err != nil || again != 0 {
		t.Fatal("a second run started", again, err)
	}
	if got := r.turns(); len(got) != 1 || got[0].Run != run {
		t.Fatalf("turns while it runs: %+v", got)
	}
	if itemOf(t, r.s, r.task.ID).State != "needs-human" {
		t.Error("the task did not wait for the decider")
	}
	r.end(run, DeciderOutcome{Decision: "Two", Reason: "simpler", Undo: "one line"})
	if d := r.decision(q); d.Kind != "decision" || d.Author != "agent" || d.Body != "Two" || d.Reason != "simpler" || d.Undo != "one line" {
		t.Fatalf("decision: %+v", d)
	}
	if itemOf(t, r.s, r.task.ID).State != "running" || len(r.turns()) != 0 {
		t.Error("the task did not go on")
	}
	r.end(run, DeciderOutcome{Decision: "One"})
	if d := r.decision(q); d.Body != "Two" {
		t.Error("a run ended twice", d)
	}
	listed := call(t, r.s, op, Request{Op: "decisions"}).Decisions
	if len(listed) != 1 || listed[0].Author != "agent" || listed[0].Question == nil {
		t.Errorf("decisions: %+v", listed)
	}
}

func TestADeciderThatFailsLeavesTheRecommendation(t *testing.T) {
	t.Parallel()
	r := newDeciderRig(t, DeciderAgent)
	q := r.ask(nil)
	r.end(r.start(q), DeciderOutcome{Failed: "it crashed"})
	if d := r.decision(q); d.Author != DeciderRecommendation || d.Body != "One" || !strings.Contains(d.Reason, "it crashed") || d.Undo != "Edit code" {
		t.Fatalf("decision: %+v", d)
	}
}

// With no recommendation the agent decides, whichever decider is set; when
// it cannot, the question waits for the operator and no other run starts.
func TestAQuestionWithNoRecommendationGoesToTheAgent(t *testing.T) {
	t.Parallel()
	r := newDeciderRig(t, DeciderRecommendation)
	bare := func(q *Request) { q.Recommended = nil }
	q := r.ask(bare)
	r.end(r.start(q), DeciderOutcome{Decision: "Two", Reason: "simpler"})
	if d := r.decision(q); d.Author != "agent" || d.Body != "Two" {
		t.Fatalf("decision: %+v", d)
	}
	q = r.ask(bare)
	r.end(r.start(q), DeciderOutcome{Failed: "it crashed"})
	r.now = r.now.Add(24 * time.Hour)
	if d := r.decision(q); d.ID != 0 || len(r.turns()) != 0 || r.notices("waits for you") != 1 {
		t.Fatalf("after the failure: %+v, turns %+v", d, r.turns())
	}
	call(t, r.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "Two"})
}

func TestAHandedBackQuestionWaitsForTheOperator(t *testing.T) {
	t.Parallel()
	r := newDeciderRig(t, DeciderAgent)
	q := r.ask(nil)
	r.end(r.start(q), DeciderOutcome{HandBack: true, Reason: "it deletes data"})
	r.now = r.now.Add(24 * time.Hour)
	configureWait(t, r.s, r.task.ID, Setting{Mode: "on", Wait: "0", Decider: DeciderRecommendation})
	if d := r.decision(q); d.ID != 0 || len(r.turns()) != 0 || r.notices("handed it back") != 1 {
		t.Fatalf("after the hand-back: %+v, turns %+v", d, r.turns())
	}
	reject(t, r.s, op, Request{Op: "decide", ReplyTo: q.ID, Body: "Two", DecisionWhy: "simple", Undo: "change"}, 403)
	call(t, r.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "Two"})
	if d := r.decision(q); d.Kind != "resolved" {
		t.Error(d)
	}
}

// The operator's answer while the decider runs wins, and the run's own
// changes nothing.
func TestAnAnswerWhileTheDeciderRunsWins(t *testing.T) {
	t.Parallel()
	r := newDeciderRig(t, DeciderAgent)
	q := r.ask(nil)
	run := r.start(q)
	call(t, r.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "One"})
	r.end(run, DeciderOutcome{Decision: "Two"})
	r.end(run, DeciderOutcome{Failed: "late"})
	if d := r.decision(q); d.Kind != "resolved" || d.Body != "One" || len(r.turns()) != 0 {
		t.Fatalf("decision: %+v", d)
	}
}

// A run is dropped when the operator speaks or turns the mode off under it,
// or its process was lost, and another starts once the question is due.
func TestARunIsDroppedWhenItsQuestionMovesOn(t *testing.T) {
	t.Parallel()
	for name, move := range map[string]func(r *deciderRig, q Update) DeciderOutcome{
		"chat": func(r *deciderRig, q Update) DeciderOutcome {
			call(r.t, r.s, op, Request{Op: "reply", ReplyTo: q.ID, Body: "Why not Two?"})
			return DeciderOutcome{Decision: "Two"}
		},
		"off": func(r *deciderRig, q Update) DeciderOutcome {
			configureWait(r.t, r.s, r.task.ID, Setting{Mode: "off"})
			return DeciderOutcome{Failed: "it crashed"}
		},
		"lost": func(*deciderRig, Update) DeciderOutcome { return DeciderOutcome{Dropped: "restarted"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newDeciderRig(t, DeciderAgent)
			q := r.ask(nil)
			run := r.start(q)
			r.now = r.now.Add(time.Minute)
			r.end(run, move(r, q))
			if d := r.decision(q); d.ID != 0 {
				t.Fatalf("decided: %+v", d)
			}
			if got := len(r.turns()); (got == 1) != (name == "lost") {
				t.Fatalf("%d turns at once", got)
			}
			configureWait(t, r.s, r.task.ID, Setting{Mode: "on"})
			r.now = r.now.Add(15 * time.Minute)
			if got := r.turns(); len(got) != 1 || got[0].Run != 0 {
				t.Fatalf("turns later: %+v", got)
			}
			if again, err := r.s.StartDecider(q.ID, "here"); err != nil || again <= run {
				t.Fatal(again, err)
			}
		})
	}
}

// The agent is never given a question that is reserved, or whose mode is off.
func TestTheAgentGetsNoReservedQuestion(t *testing.T) {
	t.Parallel()
	r := newDeciderRig(t, DeciderAgent)
	for _, edit := range []func(*Request){
		func(q *Request) { q.Class = "security" }, func(q *Request) { q.Class = "data" }, func(q *Request) { q.Class = "" },
		func(q *Request) { q.Reserved = "hands" }, func(q *Request) { q.Reserved = "red-merge" },
	} {
		q := r.ask(edit)
		r.now = r.now.Add(time.Hour)
		run, err := r.s.StartDecider(q.ID, "here")
		if got := r.turns(); len(got) != 0 || run != 0 || err != nil {
			t.Errorf("%s %s: %+v, run %d, %v", q.Class, q.Reserved, got, run, err)
		}
		call(t, r.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "One"})
	}
}
