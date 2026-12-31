package control

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// fleetWorld is an access world on a fleet whose plans the sessions have yet
// to run.
func fleetWorld(t *testing.T) *accessWorld {
	t.Helper()
	w := newAccessWorld(t)
	w.s.Hosts = readFleet
	return w
}

// another is a session of another kind than kind.
func (w *accessWorld) another(kind string) Actor {
	if kind == "executor" {
		return w.planner
	}
	return w.executor
}

// alive reports whether every session of the world still runs.
func (w *accessWorld) alive(t *testing.T) {
	t.Helper()
	for kind, a := range w.sessions() {
		call(t, w.s, a, Request{Op: "get", ID: w.plan.ID})
		inTx(t, w.s, func(tx *Tx) {
			if at := tx.attempt(a.Attempt); at.State == "ended" {
				t.Errorf("the %s session ended: %+v", kind, at)
			}
		})
	}
}

// untouched runs do, which must change no item and write no update.
func untouched(t *testing.T, s Service, do func()) {
	t.Helper()
	before := mustSnapshot(t, s)
	do()
	if after := mustSnapshot(t, s); !reflect.DeepEqual(before.Items, after.Items) || !reflect.DeepEqual(before.Attempts, after.Attempts) || len(before.Updates) != len(after.Updates) {
		t.Error("a refused request left a mark")
	}
}

// Every kind of session runs a plan of its own group, of another and of none,
// and directs its task, which another session goes on from. Its own execution,
// and every other, runs on.
func TestEverySessionCoordinatesTheWorkOfItsRepository(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"initiative", "planning", "planner", "executor"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			w := fleetWorld(t)
			for _, task := range []Item{w.next, w.near, w.strange, w.single} {
				w.directs(t, kind, task)
			}
			w.alive(t)
		})
	}
}

func (w *accessWorld) directs(t *testing.T, kind string, task Item) {
	t.Helper()
	a, b := w.sessions()[kind], w.another(kind)
	by := func(u Update, a Actor) {
		t.Helper()
		if u.Author != a.Name {
			t.Errorf("an update of %s names %s, want %s: %+v", task.ID, u.Author, a.Name, u)
		}
	}
	if got := call(t, w.s, a, Request{Op: "run", ID: task.Plan}).Item; !got.Coordinating {
		t.Fatalf("not run: %+v", got)
	}
	by(latestOf(t, w.s, task.Plan, "run"), a)
	upstream := newTask(t, w.s, task.Repo, task.Plan)
	working(t, w.s, itemOf(t, w.s, task.ID))
	out := call(t, w.s, a, Request{Op: "task-stop", ID: task.ID, Body: "It is wrong"})
	if !out.Item.Held || out.Item.HeldBy != HeldByInitiative || out.Attempt.Reason != EndStopped || out.Attempt.Director == "" {
		t.Fatalf("stopped: %+v, %+v", out.Item, out.Attempt)
	}
	by(out.Updates[0], a)
	if got := call(t, w.s, b, Request{Op: "task-resume", ID: task.ID}).Item; got.Held {
		t.Fatalf("resumed: %+v", got)
	}
	working(t, w.s, itemOf(t, w.s, task.ID))
	if got := call(t, w.s, a, Request{Op: "task-move", ID: task.ID, Body: "It needs a browser", Move: &MoveRequest{Host: "spare"}}).Attempt; got.MoveHost != "spare" || got.Director == "" || got.SelfMoved() {
		t.Fatalf("moved: %+v", got)
	}
	storeWrite(t, w.s, func(tx *Tx) {
		changeAttempt(tx, itemOf(t, w.s, task.ID).Attempt, func(at *Attempt) { at.State, at.Reason, at.MoveHost = "running", "", "" })
	})
	wait := Request{Op: "task-wait", ID: task.ID, Version: itemOf(t, w.s, task.ID).Version, Item: Item{After: []string{upstream.ID}}}
	if got := call(t, w.s, a, wait); got.Attempt.Reason != EndWaiting || !slices.Contains(got.Item.Depends, upstream.ID) {
		t.Fatalf("waits: %+v", got)
	}
	reject(t, w.s, a, Request{Op: "drop", ID: task.ID}, 400) // it says why
	call(t, w.s, a, Request{Op: "drop", IDs: []string{task.ID, upstream.ID}, Body: "Not needed"})
	if got := itemOf(t, w.s, task.ID); got.State != StateCancelled || got.Dropped.By != a.Name || got.Dropped.Director == "" {
		t.Fatalf("dropped: %+v", got)
	}
	call(t, w.s, b, Request{Op: "reopen", IDs: []string{upstream.ID, task.ID}})
	by(latestOf(t, w.s, task.ID, "reopened"), b)
	if kind == "executor" && task.Plan == w.plan.ID {
		a = w.main // a stop of its own plan would end it
	}
	call(t, w.s, a, Request{Op: "stop", ID: task.Plan, Body: "Wait"})
	if got := call(t, w.s, b, Request{Op: "run", ID: task.Plan}).Item; !got.Coordinating || got.SessionStop != nil {
		t.Fatalf("run again: %+v", got)
	}
	var leads []string
	for _, u := range toOperator(t, w.s, task.Plan) {
		if u.Notice == NoticeSession {
			leads = append(leads, u.Lead)
		}
	}
	for _, want := range []string{" ran " + task.Plan, " stopped " + task.ID, " resumed " + task.ID, " moved " + task.ID, " made " + task.ID, " dropped " + task.ID, " reopened " + task.ID, " stopped plan " + task.Plan} {
		if !strings.Contains(strings.Join(leads, "\n"), want) {
			t.Errorf("the operator is not told %q:\n%s", want, strings.Join(leads, "\n"))
		}
	}
}

// A session drops an approved plan, which keeps its approval, by either name
// of the operation, and another brings it back.
func TestADroppedPlanComesBackToAnySession(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	for _, r := range []Request{{Op: "drop", ID: w.cross.ID, Body: "x"}, {Op: "cancel", ID: w.cross.ID, Body: "x"}} {
		call(t, w.s, w.executor, Request{Op: "run", ID: w.cross.ID, Item: Item{After: []string{w.next.ID}}})
		call(t, w.s, w.executor, r)
		if got := toOperator(t, w.s, w.cross.ID); !strings.Contains(got[len(got)-1].Lead, " dropped "+w.cross.ID+".") {
			t.Errorf("the operator is told %+v", got[len(got)-1])
		}
		call(t, w.s, w.planner, Request{Op: "reopen", ID: w.cross.ID})
		got := itemOf(t, w.s, w.cross.ID)
		if got.State != "approved" || got.ApprovedVersion == 0 || got.Coordinating || itemOf(t, w.s, w.strange.ID).State != "todo" {
			t.Fatalf("reopened: %+v", got)
		}
		// It goes on as it was: waiting.
		if got = *call(t, w.s, w.planner, Request{Op: "run", ID: w.cross.ID}).Item; got.Coordinating || !slices.Equal(got.After, []string{w.next.ID}) {
			t.Fatalf("run: %+v", got)
		}
		call(t, w.s, w.planner, Request{Op: "run", ID: w.cross.ID}) // the wait is a session's to lift
		call(t, w.s, w.executor, Request{Op: "stop", ID: w.cross.ID, Body: "x"})
		call(t, w.s, w.executor, Request{Op: "run", ID: w.cross.ID})
		call(t, w.s, w.executor, Request{Op: "stop", ID: w.cross.ID, Body: "x"})
	}
	call(t, w.s, w.executor, Request{Op: "task-cancel", ID: w.single.ID, Body: "x"})
	if got := itemOf(t, w.s, w.single.ID); got.State != StateCancelled {
		t.Errorf("cancelled: %+v", got)
	}
	w.alive(t)
}

// What the operator stopped, dropped, made wait or set by hand stays so,
// whichever way a session comes at it.
func TestNoSessionUndoesWhatTheOperatorHolds(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	runPlan(t, w.s, w.cross.ID)
	working(t, w.s, w.strange)
	call(t, w.s, op, Request{Op: "task-stop", ID: w.strange.ID})
	call(t, w.s, op, Request{Op: "stop", ID: w.cross.ID})
	runPlan(t, w.s, w.sibling.ID, w.next.ID)
	call(t, w.s, op, Request{Op: "drop", ID: w.single.ID})
	failed := newTask(t, w.s, w.plan.Repo, w.alone.ID)
	call(t, w.s, op, overrideTo(failed.ID, "failed"))
	edit := func(id string, item Item, field string) Request {
		return Request{Op: "edit", ID: id, Version: itemOf(t, w.s, id).Version, Set: []string{field}, Item: item}
	}
	retry := Request{Op: "state", ID: failed.ID, Version: itemOf(t, w.s, failed.ID).Version, State: "todo"}
	draft := newTask(t, w.s, w.plan.Repo, newPlan(t, w.s, w.plan.Repo, DeliveryTask).ID)
	for kind, a := range w.sessions() {
		untouched(t, w.s, func() {
			for what, r := range map[string]Request{
				"run what they stopped":     {Op: "run", ID: w.cross.ID},
				"have it wait instead":      {Op: "run", ID: w.cross.ID, Item: Item{After: []string{w.next.ID}}},
				"resume what they stopped":  {Op: "task-resume", ID: w.strange.ID},
				"start it elsewhere":        edit(w.strange.ID, Item{Plan: w.alone.ID}, "plan"),
				"start it alone":            edit(w.strange.ID, Item{}, "alone"),
				"lift their wait":           {Op: "run", ID: w.sibling.ID},
				"wait on another":           {Op: "run", ID: w.sibling.ID, Item: Item{After: []string{w.own.ID}}},
				"move out of their wait":    edit(w.near.ID, Item{Plan: w.alone.ID}, "plan"),
				"reopen what they dropped":  {Op: "reopen", ID: w.single.ID},
				"retry what they failed":    retry,
				"drop and so retry it":      {Op: "drop", ID: failed.ID, Body: "x"},
				"drop its plan and so on":   {Op: "drop", ID: w.alone.ID, Body: "x"},
				"move and so retry it":      edit(failed.ID, Item{Plan: w.plan.ID}, "plan"),
				"start an unapproved card":  edit(draft.ID, Item{}, "alone"),
				"run an unapproved plan":    {Op: "run", ID: draft.Plan},
				"reopen all, theirs and no": {Op: "reopen", IDs: []string{w.single.ID, w.strange.ID}},
			} {
				if got := refusedWith(t, w.s, a, r); got != 403 && got != 409 {
					t.Errorf("%s by the %s session: HTTP %d", what, kind, got)
				}
			}
		})
	}
	// Nor does a session's stop from before what they set by hand open it.
	runPlan(t, w.s, w.plan.ID)
	call(t, w.s, w.main, stopPlan(w.plan.ID))
	call(t, w.s, op, overrideTo(w.plan.ID, "prepare"))
	call(t, w.s, op, overrideTo(w.plan.ID, "planned"))
	reject(t, w.s, w.planner, Request{Op: "run", ID: w.plan.ID}, 403)
	// Dropped and brought back, by sessions, their holds still stand.
	for _, plan := range []Item{w.cross, w.sibling} {
		call(t, w.s, w.executor, Request{Op: "drop", ID: plan.ID, Body: "x"})
		call(t, w.s, w.planner, Request{Op: "reopen", ID: plan.ID})
	}
	if got := itemOf(t, w.s, w.strange.ID); !got.Held || got.HeldBy != "" {
		t.Errorf("their hold is lost: %+v", got)
	}
	reject(t, w.s, w.executor, Request{Op: "task-resume", ID: w.strange.ID}, 403)
	reject(t, w.s, w.executor, Request{Op: "run", ID: w.cross.ID}, 403)
	if got := call(t, w.s, w.executor, Request{Op: "run", ID: w.sibling.ID}).Item; got.Coordinating || !slices.Equal(got.After, []string{w.next.ID}) || len(got.SessionAfter) != 0 {
		t.Errorf("their wait is lost: %+v", got)
	}
	// A session adds to their wait, and takes only that back.
	both := Request{Op: "run", ID: w.sibling.ID, Item: Item{After: []string{w.next.ID, w.own.ID}}}
	if got := call(t, w.s, w.executor, both).Item; !slices.Equal(got.SessionAfter, []string{w.own.ID}) {
		t.Errorf("the waits: %+v", got)
	}
	both.Item.After = []string{w.next.ID}
	call(t, w.s, w.planner, both)
	reject(t, w.s, w.planner, Request{Op: "run", ID: w.sibling.ID}, 403)
}

// A plan that its task's session stopped at the operator's word is theirs to
// start, and one it stopped by itself any session's.
func TestAStopAtTheOperatorsWordIsTheirs(t *testing.T) {
	t.Parallel()
	for _, asked := range []bool{false, true} {
		w := fleetWorld(t)
		runPlan(t, w.s, w.plan.ID)
		want := 0
		if asked {
			call(t, w.s, op, Request{Op: "say", ID: w.own.ID, Body: "Stop there"})
			want = 403
		}
		call(t, w.s, w.executor, stopPlan(w.plan.ID))
		for _, r := range []Request{{Op: "run", ID: w.plan.ID}, {Op: "task-resume", ID: w.own.ID}} {
			if got := refusedWith(t, w.s, w.planner, r); got != want {
				t.Errorf("asked %v: %s gives HTTP %d, want %d", asked, r.Op, got, want)
			}
		}
		reject(t, w.s, w.executor, Request{Op: "run", ID: w.plan.ID}, 403) // its credential ended
	}
}

// What a session stopped or dropped just after the operator spoke to it, they
// or that session bring back, and what the operator took over, only they.
func TestWhatASessionDoesAtTheOperatorsWordIsNotOthersToUndo(t *testing.T) {
	t.Parallel()
	for _, spoke := range []bool{false, true} {
		w := fleetWorld(t)
		runPlan(t, w.s, w.cross.ID)
		working(t, w.s, w.strange)
		runPlan(t, w.s, w.sibling.ID)
		if spoke {
			storeWrite(t, w.s, func(tx *Tx) {
				changeAttempt(tx, w.main.Attempt, func(at *Attempt) { at.OperatorSpoke = w.s.now() })
			})
		}
		for _, r := range []Request{{Op: "task-stop", ID: w.strange.ID, Body: "x"}, stopPlan(w.cross.ID), stopPlan(w.sibling.ID), {Op: "drop", ID: w.single.ID, Body: "x"}} {
			call(t, w.s, w.main, r)
		}
		undo := []Request{{Op: "task-resume", ID: w.strange.ID}, {Op: "run", ID: w.cross.ID}, w.moves(t, w.near.ID, w.alone.ID), {Op: "run", ID: w.sibling.ID}, {Op: "reopen", ID: w.single.ID}}
		for _, r := range undo {
			want := 0
			if spoke {
				want = 403
			}
			if got := refusedWith(t, w.s, w.planning, r); got != want {
				t.Errorf("spoke %v: %s by another session gives HTTP %d", spoke, r.Op, got)
			}
			if spoke {
				call(t, w.s, w.main, r)
			}
		}
	}
	w := fleetWorld(t)
	runPlan(t, w.s, w.cross.ID)
	working(t, w.s, w.strange)
	call(t, w.s, w.main, Request{Op: "task-stop", ID: w.strange.ID, Body: "x"})
	call(t, w.s, op, Request{Op: "task-stop", ID: w.strange.ID, Body: "Leave it"})
	reject(t, w.s, w.main, Request{Op: "task-resume", ID: w.strange.ID}, 403)
	reject(t, w.s, op, Request{Op: "task-stop", ID: w.strange.ID}, 409)
}

// Two sessions' stops of one plan leave what the operator had it wait on.
func TestASecondStopKeepsTheWaits(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	runPlan(t, w.s, w.plan.ID, w.strange.ID)
	call(t, w.s, w.main, stopPlan(w.plan.ID))
	call(t, w.s, w.executor, stopPlan(w.plan.ID))
	if got := call(t, w.s, w.planner, Request{Op: "run", ID: w.plan.ID}).Item; got.Coordinating || !slices.Equal(got.After, []string{w.strange.ID}) {
		t.Errorf("run: %+v", got)
	}
}

// A question to the operator, and a hard stop, outlive every session's change
// of the task that waits on it, in a batch and with its plan too.
func TestNoSessionLosesAQuestion(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	runPlan(t, w.s, w.cross.ID)
	task, worker := working(t, w.s, w.strange)
	asked := call(t, w.s, worker, Request{Op: "ask", ID: task.ID, Body: "Delete the data?", Class: "security"}).Updates[0]
	refused := func() []Request {
		v := itemOf(t, w.s, task.ID).Version
		return []Request{{Op: "task-stop", ID: task.ID, Body: "x"}, {Op: "drop", ID: task.ID, Body: "x"}, {Op: "task-cancel", ID: task.ID, Body: "x"}, {Op: "drop", ID: w.cross.ID, Body: "x"},
			{Op: "drop", IDs: []string{w.single.ID, task.ID}, Body: "x"}, {Op: "task-wait", ID: task.ID, Version: v, Item: Item{After: []string{w.next.ID}}},
			{Op: "edit", ID: task.ID, Version: v, Set: []string{"plan"}, Item: Item{Plan: w.alone.ID}}, {Op: "state", ID: task.ID, Version: v, State: "running"}, {Op: "state", ID: task.ID, Version: v, State: "todo"}}
	}
	for kind, a := range w.sessions() {
		untouched(t, w.s, func() {
			for _, r := range append(refused(), Request{Op: "resolve", ReplyTo: asked.ID, Body: "Yes"}, Request{Op: "reply", ReplyTo: asked.ID, Body: "Yes"},
				Request{Op: "answered", ReplyTo: asked.ID, Body: "Yes", Quote: "Yes"}, Request{Op: "decide", ReplyTo: asked.ID, Body: "Yes"}) {
				if got := refusedWith(t, w.s, a, r); got == 0 {
					t.Errorf("%s by the %s session", r.Op, kind)
				}
			}
		})
	}
	// A hard stop with no question is the operator's as well.
	call(t, w.s, op, Request{Op: "resolve", ReplyTo: asked.ID, Body: "No"})
	call(t, w.s, worker, Request{Op: "state", ID: task.ID, Version: itemOf(t, w.s, task.ID).Version, State: "needs-human"})
	for _, r := range refused() {
		if got := refusedWith(t, w.s, w.executor, r); got == 0 {
			t.Errorf("%s at a hard stop", r.Op)
		}
	}
}

// Where the operator sent a task stands against every session but that of its
// initiative, also through a stop, a drop and another plan.
func TestNoSessionRedirectsTheOperatorsMove(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	runPlan(t, w.s, w.cross.ID)
	working(t, w.s, w.strange)
	call(t, w.s, op, Request{Op: "task-move", ID: w.strange.ID, Move: &MoveRequest{Host: "spare"}})
	move := Request{Op: "task-move", ID: w.strange.ID, Body: "x", Move: &MoveRequest{Host: "devbox"}}
	version := itemOf(t, w.s, w.strange.ID).Version
	for kind, a := range w.sessions() {
		untouched(t, w.s, func() {
			for _, r := range []Request{move, {Op: "task-stop", ID: w.strange.ID, Body: "x"}, {Op: "drop", ID: w.strange.ID, Body: "x"}, {Op: "drop", ID: w.cross.ID, Body: "x"},
				{Op: "edit", ID: w.strange.ID, Version: version, Set: []string{"plan"}, Item: Item{Plan: w.alone.ID}}} {
				if got := refusedWith(t, w.s, a, r); got != 409 {
					t.Errorf("%s by the %s session: HTTP %d", r.Op, kind, got)
				}
			}
		})
	}
	theirs, _ := openSession(t, w.s, w.other)
	call(t, w.s, theirs, move)
	// Nor does a session take the plan in to undo it there.
	call(t, w.s, op, Request{Op: "task-move", ID: w.strange.ID, Move: &MoveRequest{Host: "spare"}})
	in := linking(w.cross.ID, InitiativeLink{ID: w.in.ID}, fieldInitiative)
	in.Version = itemOf(t, w.s, w.cross.ID).Version
	reject(t, w.s, w.main, in, 403)
	// Once it started there, a session stops and resumes it, but moves it nowhere.
	storeWrite(t, w.s, func(tx *Tx) {
		changeAttempt(tx, itemOf(t, w.s, w.strange.ID).Attempt, func(at *Attempt) { at.State, at.Reason, at.MoveHost = "running", "", "" })
	})
	reject(t, w.s, w.executor, move, 409)
	call(t, w.s, w.executor, Request{Op: "task-stop", ID: w.strange.ID, Body: "x"})
	call(t, w.s, w.executor, Request{Op: "task-resume", ID: w.strange.ID})
}

// Recovery's hold is not a session's stop: beside the operator, only the
// session of the task's initiative lifts it.
func TestRecoverysHoldStaysWithItsInitiative(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	storeWrite(t, w.s, func(tx *Tx) {
		changeItem(tx, w.near.ID, func(it *Item) { it.Held, it.HeldBy = true, HeldByRecovery })
	})
	resume := Request{Op: "task-resume", ID: w.near.ID}
	reject(t, w.s, w.executor, resume, 403)
	reject(t, w.s, w.planner, resume, 403)
	call(t, w.s, w.main, resume)
}

// A session ends its own execution only by the operations that say so, never
// by a change of other work that takes its own with it.
func TestNoSessionEndsItselfByAccident(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	runPlan(t, w.s, w.plan.ID)
	runPlan(t, w.s, w.cross.ID)
	drafted := w.planned(t)
	v := itemOf(t, w.s, w.own.ID).Version
	untouched(t, w.s, func() {
		for _, r := range []Request{{Op: "drop", ID: w.own.ID, Body: "x"}, {Op: "drop", ID: w.plan.ID, Body: "x"}, {Op: "cancel", ID: w.plan.ID, Body: "x"},
			{Op: "drop", IDs: []string{w.single.ID, w.own.ID}, Body: "x"}, {Op: "edit", ID: w.own.ID, Version: v, Set: []string{"alone"}},
			{Op: "edit", ID: w.own.ID, Version: v, Set: []string{"plan"}, Item: Item{Plan: w.alone.ID}}} {
			reject(t, w.s, w.executor, r, 409)
		}
		reject(t, w.s, w.planner, Request{Op: "drop", ID: drafted, Body: "x"}, 409)
		reject(t, w.s, w.planner, stopPlan(drafted), 403)
		for _, a := range []Actor{w.planner, w.executor} { // the conversation is the operator's
			reject(t, w.s, a, Request{Op: "drop", ID: w.idea.ID}, 409)
		}
	})
	call(t, w.s, w.executor, stopPlan(w.cross.ID))
	w.alive(t)
	changeItemOf := func(state string, version int) {
		storeWrite(t, w.s, func(tx *Tx) {
			changeItem(tx, w.idea.ID, func(p *Item) { p.State, p.ApprovedVersion = state, version })
		})
	}
	changeItemOf("approved", 1)
	reject(t, w.s, w.planning, Request{Op: "drop", ID: w.idea.ID, Body: "x"}, 409)
	changeItemOf("prepare", 0)
	call(t, w.s, w.main, Request{Op: "drop", ID: w.idea.ID}) // its initiative's session may
	reject(t, w.s, w.planning, Request{Op: "get", ID: w.idea.ID}, 403)
}

// Any session tries a failed task again once its session ended. No other
// change of state, and no evidence, is made for another's execution.
func TestASessionRetriesAFailedTask(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	task, worker := working(t, w.s, w.strange)
	call(t, w.s, worker, Request{Op: "state", ID: task.ID, Version: task.Version, State: "failed"})
	retry := Request{Op: "state", ID: task.ID, Version: task.Version + 1, State: "todo", Key: "again"}
	reject(t, w.s, w.executor, retry, 409)
	if err := w.s.SetAttempt(task.Attempt, "ended", ""); err != nil {
		t.Fatal(err)
	}
	proof, done := retry, retry
	proof.Item.PR, done.State = externalPR("owner/demo"), "done"
	reject(t, w.s, w.executor, proof, 403)
	reject(t, w.s, w.executor, done, 403)
	reject(t, w.s, coordinatorActor, retry, 403)
	first := call(t, w.s, w.executor, retry)
	if first.Item.State != "todo" || latestOf(t, w.s, task.ID, "state").Author != w.executor.Name {
		t.Fatalf("retried: %+v", first.Item)
	}
	if again := call(t, w.s, w.executor, retry); again.Item.Version != first.Item.Version || itemOf(t, w.s, task.ID).Version != first.Item.Version {
		t.Errorf("the replay changed it: %+v", again.Item)
	}
	if got := toOperator(t, w.s, w.cross.ID); len(got) != 1 || !strings.Contains(got[0].Lead, " retried "+task.ID) {
		t.Errorf("the operator is told %+v", got)
	}
}

// A session writes and answers on any thread of its repository as itself, and
// answers nothing for the operator or for another execution.
func TestASessionTalksAsItself(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	far := w.farTask
	for kind, a := range w.sessions() {
		for _, id := range []string{w.other.ID, w.in.ID, w.cross.ID, w.strange.ID, w.single.ID} {
			said := call(t, w.s, w.another(kind), Request{Op: "say", ID: id, Body: "Which parser?"}).Updates[0]
			got := call(t, w.s, a, Request{Op: "reply", ReplyTo: said.ID, Body: "The new one"}).Updates[0]
			if got.Author != a.Name || got.Item != id || got.ReplyTo != said.ID || got.Kind != "reply" || got.Recipient != "" {
				t.Errorf("the %s session's reply on %s: %+v", kind, id, got)
			}
		}
		mine := call(t, w.s, op, Request{Op: "say", ID: far.ID, Body: "Elsewhere"}).Updates[0]
		reject(t, w.s, a, Request{Op: "reply", ReplyTo: mine.ID, Body: "x"}, 403)
		shared := call(t, w.s, op, Request{Op: "say", ID: w.plan.Repo, Body: "To all"}).Updates[0]
		reject(t, w.s, a, Request{Op: "reply", ReplyTo: shared.ID, Body: "x"}, 403)
		reject(t, w.s, a, Request{Op: "reply", ReplyTo: mine.ID, Body: "x", Recipient: "operator"}, 403)
		reject(t, w.s, a, Request{Op: "ask", ID: w.strange.ID, Body: "May I?"}, 403)
	}
	w.alive(t)
}
