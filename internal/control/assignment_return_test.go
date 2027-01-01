package control

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// noticesOn are the pointers on the thread of id, oldest first.
func noticesOn(t *testing.T, s Service, id string) (out []Update) {
	t.Helper()
	for _, u := range call(t, s, op, Request{Op: "updates", ID: id}).Updates {
		if u.Kind == KindAssignmentNotice {
			out = append(out, u)
		}
	}
	return out
}

// ends has a finish as with body, and returns as it then stands.
func ends(t *testing.T, s Service, as Assignment, body string) Assignment {
	t.Helper()
	as, a := started(t, s, as)
	return stepped(t, s, a, onIt(OpAssignmentFinish, as, body))
}

// An end points whoever asked to it, once, on their own thread: a planning
// conversation on its plan, told from the planner of one. The pointer has no
// text of the result.
func TestAnEndPointsItsRequesterToIt(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for kind, a := range w.sessions() {
		thread, role := w.ownerOf(t, a), kind
		if kind == "planning" {
			thread = w.idea.ID
		}
		as, child := started(t, w.s, spawned(t, w.s, a, "Compare the two"))
		finish := onIt(OpAssignmentFinish, as, "The second is better")
		finish.Key = "finish"
		done := stepped(t, w.s, child, finish)
		call(t, w.s, child, finish) // its answer was lost
		got := noticesOn(t, w.s, thread)
		want := AssignmentNotice{Assignment: as.ID, Version: done.Version, State: AssignmentCompleted, To: Requester{Kind: role, ID: thread}}
		if len(got) != 1 || !reflect.DeepEqual(got[0].About, &want) || got[0].Told || got[0].Author != coordinatorActor.Name {
			t.Errorf("for the %s session: %s", kind, Encode(got))
			continue
		}
		if !strings.Contains(got[0].Body, showCommand(as.ID)) || strings.Contains(got[0].Body, "better") || got[0].RequiresReply || got[0].Recipient != "" {
			t.Errorf("for the %s session: %+v", kind, got[0])
		}
	}
	// None of them was the operator's to hear of.
	if got := call(t, w.s, op, Request{Op: "inbox"}).Updates; len(got) != 0 {
		t.Errorf("the operator was asked %+v", got)
	}
}

// A later attempt of the requester is the same requester, and an older pointer
// shows by its version that it is out of date.
func TestAReturnFindsALaterAttemptAndOutdatesTheLast(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	failed := stepped(t, w.s, a, onIt(OpAssignmentFail, as, "No network"))
	call(t, w.s, op, Request{Op: "task-stop", ID: w.own.ID})
	call(t, w.s, op, Request{Op: "task-resume", ID: w.own.ID})
	_, later := working(t, w.s, itemOf(t, w.s, w.own.ID))
	if later.Attempt == w.executor.Attempt {
		t.Fatal("no later attempt")
	}
	done := ends(t, w.s, stepped(t, w.s, later, onIt(OpAssignmentRetry, failed, "")), "Found")
	got := noticesOn(t, w.s, w.own.ID)
	if len(got) != 2 || got[0].About.State != AssignmentFailed || got[0].About.Version == done.Version || got[1].About.Version != done.Version || got[1].About.To.Attempt != "" {
		t.Errorf("pointers %s to %+v", Encode(got), done)
	}
}

// The operator's own stop is no message of theirs to whoever asked for the work.
func TestAStopIsNoWordToTheRequester(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as := spawned(t, w.s, w.executor, "Find out")
	var before int
	inTx(t, w.s, func(tx *Tx) { before = tx.NewestUpdate() })
	call(t, w.s, op, Request{Op: OpAssignmentStop, ID: as.ID, Body: "Enough"})
	inTx(t, w.s, func(tx *Tx) {
		if tx.OperatorWroteAfter(w.own.ID, before) {
			t.Error("the operator wrote on the task")
		}
	})
	if got := noticesOn(t, w.s, w.own.ID); len(got) != 1 {
		t.Errorf("pointers: %s", Encode(got))
	}
}

// Without its requester a result stays with the work and the initiative it was
// for, as far as they go on, and calls for no one.
func TestAReturnWithoutARequesterStaysWithTheWork(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	none := ""
	linked := func(q *AssignmentRequest) { q.Work = []string{w.single.ID, w.near.ID} }
	byPlanning := spawned(t, w.s, w.planning, "Linked", linked)
	parent, p := started(t, w.s, spawned(t, w.s, w.executor, "Parent"))
	orphan := spawned(t, w.s, p, "Alone", func(q *AssignmentRequest) { q.Initiative = &none })
	stepped(t, w.s, p, onIt(OpAssignmentFinish, parent, "Done first"))
	call(t, w.s, w.main, Request{Op: OpPlanningClose, ID: w.idea.ID})
	call(t, w.s, op, Request{Op: "drop", ID: w.near.ID})

	ends(t, w.s, byPlanning, "Found")
	for id, want := range map[string]int{w.single.ID: 1, w.in.ID: 1, w.idea.ID: 1, w.near.ID: 0} {
		got := noticesOn(t, w.s, id)
		if len(got) != want || want == 1 && (!got[0].Told || got[0].About.To.Kind != "planning") {
			t.Errorf("on %s: %s", id, Encode(got))
		}
	}
	// A closed parent leaves its child at work, and the answer on that.
	if done := ends(t, w.s, orphan, "Found too"); done.State != AssignmentCompleted || assignmentOf(t, w.s, orphan.ID).Result.Text != "Found too" {
		t.Errorf("the orphan: %+v", done)
	}
	if got := noticesOn(t, w.s, parent.ID); len(got) != 0 {
		t.Errorf("a pointer to a closed parent: %s", Encode(got))
	}
}

// The operator hears of what they asked for, themselves or through a session
// that quotes them, and of no other end.
func TestOnlyWhatTheOperatorAskedForReturnsToThem(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	storeWrite(t, w.s, func(tx *Tx) {
		typed := func(by Actor, id, text string, vouched bool) {
			u := tx.AppendUpdate(by, Request{ID: id}, KindPaneMessage, text, w.s.now())
			u.Pane = &PaneText{Vouched: vouched, At: w.s.now()}
			tx.PutUpdate(u)
		}
		typed(w.main, w.in.ID, "Please compare the two caches today", true)
		typed(w.main, w.in.ID, "Forged words here", false)
		typed(w.planning, w.in.ID, "Typed to the planning session", true)
	})
	call(t, w.s, op, Request{Op: "say", ID: w.own.ID, Body: "Look into the slow start"})
	call(t, w.s, w.planner, Request{Op: "say", ID: w.own.ID, Body: "Written by a session"})
	call(t, w.s, op, Request{Op: "say", ID: w.in.ID, Body: "Written to the main session"})
	call(t, w.s, op, Request{Op: "say", ID: w.idea.ID, Body: "Written on the plan"})
	quoting := func(words string) func(*AssignmentRequest) { return func(q *AssignmentRequest) { q.Quote = words } }
	relayed := spawned(t, w.s, w.main, "Compare caches", quoting("compare the two  caches"))
	written := spawned(t, w.s, w.executor, "Slow start", quoting("slow start"))
	direct := spawned(t, w.s, op, "Direct", func(q *AssignmentRequest) { q.Repo = w.plan.Repo })
	if relayed.Asked == nil || relayed.Asked.Attempt != w.main.Attempt || written.Asked == nil || direct.Asked != nil || strings.Contains(Encode(relayed), "two  caches") {
		t.Errorf("relayed %s, written %s", Encode(relayed), Encode(written.Asked))
	}
	for _, words := range []string{"Typed to the planning session", "Written on the plan"} {
		if got := spawned(t, w.s, w.planning, words, quoting(words)); got.Asked == nil {
			t.Errorf("passed on by planning: %+v", got)
		}
	}
	for words, by := range map[string]Actor{"Written to the main session": w.planning, "Forged words": w.main, "Typed to the planning session": w.main, "Written by a session": w.executor, "compare the two caches": w.executor, "never said": w.main} {
		reject(t, w.s, by, spawning("x", quoting(words)), 409)
	}
	reject(t, w.s, op, spawning("x", quoting("slow start"), func(q *AssignmentRequest) { q.Repo = w.plan.Repo }), 400)

	as, a := started(t, w.s, direct)
	nested := spawned(t, w.s, a, "Nested")
	quiet := ends(t, w.s, nested, "Nested result")
	stepped(t, w.s, a, onIt(OpAssignmentFail, as, "No network"))
	for _, as := range []Assignment{relayed, written} {
		ends(t, w.s, as, "Found")
	}
	heard := func(id string) (out []Update) {
		for _, u := range call(t, w.s, op, Request{Op: "updates", ID: id}).Updates {
			if u.Recipient == "operator" {
				out = append(out, u)
			}
		}
		return out
	}
	for _, as := range []Assignment{relayed, written, direct} {
		if got := heard(as.ID); len(got) != 1 || got[0].Kind != "say" || !strings.Contains(got[0].Lead, as.ID) {
			t.Errorf("of %s the operator heard %s", as.ID, Encode(got))
		}
	}
	if got := heard(direct.ID); !strings.Contains(got[0].Next, "engine session retry "+direct.ID) {
		t.Errorf("a failure: %s", Encode(got))
	}
	if got := heard(quiet.ID); len(got) != 0 {
		t.Errorf("a nested end: %s", Encode(got))
	}
	stopped := spawned(t, w.s, op, "Stopped", func(q *AssignmentRequest) { q.Repo = w.plan.Repo })
	call(t, w.s, op, Request{Op: OpAssignmentStop, ID: stopped.ID})
	if got := heard(stopped.ID); len(got) != 0 {
		t.Errorf("their own stop: %s", Encode(got))
	}
}

// What a session hears of an assignment changes nothing of a plan, so the
// operator's words still approve it as they read it.
func TestAPointerOnAPlanKeepsTheWordsThatApproveIt(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	var before, after Update
	inTx(t, w.s, func(tx *Tx) { before = tx.planChanged(w.idea.ID) })
	ends(t, w.s, spawned(t, w.s, w.planning, "Compare"), "Found")
	inTx(t, w.s, func(tx *Tx) { after = tx.planChanged(w.idea.ID) })
	if len(noticesOn(t, w.s, w.idea.ID)) != 1 || before.ID != after.ID {
		t.Errorf("the plan last changed in %d, then in %d", before.ID, after.ID)
	}
}

// A stop is of one assignment. With its tree it is of every one below that has
// not ended, or of none.
func TestAStopTakesItsTreeOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	grown := func() (top, ended, low, queued Assignment, a Actor) {
		top, a = started(t, w.s, spawned(t, w.s, w.executor, "Top"))
		mid, m := started(t, w.s, spawned(t, w.s, a, "Middle"))
		low, _ = started(t, w.s, spawned(t, w.s, m, "Low"))
		ended = stepped(t, w.s, m, onIt(OpAssignmentFinish, mid, "Done"))
		return top, ended, low, spawned(t, w.s, a, "Queued"), a
	}
	stop := func(id string, tree bool) Request {
		return Request{Op: OpAssignmentStop, ID: id, Body: "Enough", Tree: tree}
	}

	top, mid, low, queued, _ := grown()
	if out := call(t, w.s, w.executor, stop(top.ID, false)); out.Assignment.State != AssignmentStopped || len(out.Assignments) != 0 {
		t.Errorf("a stop of one: %s", Encode(out))
	}
	if assignmentOf(t, w.s, low.ID).State != AssignmentRunning || assignmentOf(t, w.s, queued.ID).State != AssignmentQueued {
		t.Error("a stop of one took its children")
	}
	// The ones left are still within reach under what has ended.
	out := call(t, w.s, w.executor, stop(top.ID, true))
	if len(out.Assignments) != 2 || out.Assignment.State != AssignmentStopped || assignmentOf(t, w.s, mid.ID).State != AssignmentCompleted {
		t.Errorf("its tree later: %s", Encode(out))
	}
	reject(t, w.s, w.executor, stop(top.ID, true), 409)

	top, mid, low, queued, a := grown()
	r := stop(top.ID, true)
	r.Key = "own tree"
	out = call(t, w.s, a, r)
	if out.Attempt == nil || out.Attempt.ID != a.Attempt {
		t.Errorf("its own stop ended %s", Encode(out.Attempt))
	}
	if again := call(t, w.s, a, r); !reflect.DeepEqual(again, out) {
		t.Errorf("its retry: %s, then %s", Encode(out), Encode(again))
	}
	for _, as := range []Assignment{top, low, queued} {
		if got := assignmentOf(t, w.s, as.ID); got.State != AssignmentStopped || got.Reason != "Enough" {
			t.Errorf("%+v", got)
		}
	}
	// The lowest stopped first, so its pointer is where its requester reads it.
	if got := noticesOn(t, w.s, top.ID); !slices.ContainsFunc(got, func(u Update) bool { return u.About.Assignment == queued.ID }) {
		t.Errorf("%s lacks the pointer to %s: %s", top.ID, queued.ID, Encode(got))
	}
	for _, id := range []string{w.own.ID, w.in.ID} {
		for _, u := range noticesOn(t, w.s, id) {
			if u.About.Assignment == queued.ID {
				t.Errorf("%s has the pointer to a child: %s", id, Encode(u))
			}
		}
	}
	// One below may stop all above it, and itself: its retry finds the reply.
	top, l := started(t, w.s, spawned(t, w.s, w.executor, "Top again"))
	_, c := started(t, w.s, spawned(t, w.s, l, "Child"))
	r = stop(top.ID, true)
	r.Key = "from below"
	call(t, w.s, c, r)
	call(t, w.s, c, r)
	reject(t, w.s, c, Request{Op: "get", ID: w.own.ID}, 403)
	for name, r := range map[string]Request{"a tree": {Op: OpAssignmentRetry, ID: top.ID, Version: 1, Tree: true}, "a wait": {Op: OpAssignmentCheckpoint, ID: top.ID, Body: "x", WaitFor: []string{"s1"}}} {
		if got := refusedWith(t, w.s, op, r); got != 400 {
			t.Errorf("%s elsewhere: HTTP %d", name, got)
		}
	}
	if slices.Contains(history(t, w.s, mid.ID), OpAssignmentStop) {
		t.Error("an ended one was stopped")
	}
}

// A stop is for good, of what failed too: no retry brings back any of a tree.
func TestAStopClosesWhatFailed(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	top, a := started(t, w.s, spawned(t, w.s, w.executor, "Top"))
	low, l := started(t, w.s, spawned(t, w.s, a, "Low"))
	q := asking(t, w.s, l, low, Request{Body: "May I?", Class: "security"})
	stepped(t, w.s, l, onIt(OpAssignmentFail, low, "No network"))
	out := call(t, w.s, op, Request{Op: OpAssignmentStop, ID: top.ID, Tree: true})
	if len(out.Assignments) != 1 || out.Assignments[0].ID != low.ID || out.Assignments[0].State != AssignmentStopped {
		t.Errorf("the tree: %s", Encode(out))
	}
	if got := call(t, w.s, op, Request{Op: "inbox"}).Updates; len(got) != 0 {
		t.Errorf("question %d is still open: %s", q.ID, Encode(got))
	}
	alone, b := started(t, w.s, spawned(t, w.s, w.executor, "Alone"))
	stepped(t, w.s, b, onIt(OpAssignmentFail, alone, "No network"))
	call(t, w.s, w.executor, Request{Op: OpAssignmentStop, ID: alone.ID, Body: "Not worth it"})
	for _, id := range []string{low.ID, alone.ID} {
		now := assignmentOf(t, w.s, id)
		reject(t, w.s, w.executor, onIt(OpAssignmentRetry, now, ""), 409)
		reject(t, w.s, w.executor, Request{Op: OpAssignmentStop, ID: id, Body: "Again"}, 409)
	}
}

// A session never hands on the problem it was itself given.
func TestADelegationIsNotPassedOnUnchanged(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	_, a := started(t, w.s, spawned(t, w.s, w.executor, "Find the cause"))
	_, b := started(t, w.s, spawned(t, w.s, a, "Read the log"))
	reject(t, w.s, a, spawning("find  the CAUSE "), 409)
	reject(t, w.s, b, spawning("Find the cause"), 409)
	spawned(t, w.s, b, "Find the cause", func(q *AssignmentRequest) { q.Role = RolePlanning })
	spawned(t, w.s, w.executor, "Find the cause")
}
