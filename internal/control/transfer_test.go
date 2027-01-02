package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// moves is a card's edit to another plan, or, for none, to one of its own.
func (w *accessWorld) moves(t *testing.T, card, plan string) Request {
	t.Helper()
	r := Request{Op: "edit", ID: card, Version: itemOf(t, w.s, card).Version, Set: []string{"plan"}, Item: Item{Plan: plan}}
	if plan == "" {
		r.Set = []string{"alone"}
	}
	return r
}

func (w *accessWorld) links(t *testing.T, plan, initiative string) Request {
	t.Helper()
	r := linking(plan, InitiativeLink{ID: initiative}, fieldInitiative)
	r.Version = itemOf(t, w.s, plan).Version
	return r
}

// Every kind of session moves a card at work between plans, starts it on its
// own and takes plans between initiatives. The card's own session ends, and no
// other.
func TestEverySessionMovesCardsAndPlans(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"initiative", "planning", "planner", "executor"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			w := fleetWorld(t)
			w.movesCard(t, w.sessions()[kind])
			w.movesPlan(t, w.sessions()[kind])
			w.alive(t)
		})
	}
}

func (w *accessWorld) movesCard(t *testing.T, a Actor) {
	t.Helper()
	live, _ := working(t, w.s, w.strange)
	out := call(t, w.s, a, w.moves(t, live.ID, w.alone.ID))
	if got := out.Item; got.Plan != w.alone.ID || got.State != "todo" || got.Body != live.Body {
		t.Fatalf("moved: %+v", got)
	}
	inTx(t, w.s, func(tx *Tx) {
		if at := tx.attempt(live.Attempt); at.Reason != EndStopped || at.Director != tx.director(a.Name) {
			t.Errorf("its session: %+v", at)
		}
	})
	if u := latestOf(t, w.s, live.ID, planMoved); u.Author != a.Name {
		t.Errorf("who moved it: %+v", u)
	}
	if got := toOperator(t, w.s, w.alone.ID); len(got) != 1 || !strings.Contains(got[0].Lead, " moved "+live.ID+" from "+w.cross.ID+" to "+w.alone.ID) {
		t.Errorf("the operator is told %+v", got)
	}
	own := itemOf(t, w.s, call(t, w.s, a, w.moves(t, live.ID, "")).Item.Plan)
	if !own.OneShot || !own.Coordinating || own.ApprovedVersion == 0 {
		t.Errorf("alone: %+v", own)
	}
	if u := latestOf(t, w.s, own.ID, "approve"); strings.Contains(u.Body, "Operator") || u.Author != a.Name {
		t.Errorf("the approval claims the operator: %+v", u)
	}
}

func (w *accessWorld) movesPlan(t *testing.T, a Actor) {
	t.Helper()
	for _, to := range []string{w.in.ID, w.other.ID, ""} {
		got := call(t, w.s, a, w.links(t, w.cross.ID, to)).Item
		if is := got.Initiative; to == "" && is != nil || to != "" && is.ID != to || got.ApprovedVersion != w.cross.ApprovedVersion {
			t.Errorf("the plan in %q: %+v", to, got)
		}
	}
	if got := toOperator(t, w.s, w.cross.ID); !strings.Contains(got[len(got)-1].Lead, "from "+w.other.ID+" to no initiative") {
		t.Errorf("the operator is told %+v", got[len(got)-1])
	}
}

// A session's change of plan starts nothing unapproved, and neither adds,
// changes nor loses an override that the operator agreed.
func TestATransferKeepsApprovalsAndOverrides(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	const agreed = addedCard + "\n## Overrides\nSkip the slow lane"
	card := func(plan, body string) string {
		return call(t, w.s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: w.plan.Repo, Plan: plan, Title: "Card " + Secret()[:4], Body: body}}).Item.ID
	}
	draft := newPlan(t, w.s, w.plan.Repo, DeliveryTask)
	plain, risky, kept := card(draft.ID, addedCard), card(draft.ID, agreed), card(w.cross.ID, agreed)
	storeWrite(t, w.s, func(tx *Tx) { changeItem(tx, w.cross.ID, func(p *Item) { p.State = "planned" }) })
	stripped := w.moves(t, kept, w.alone.ID)
	stripped.Set, stripped.Item.Body = []string{"plan", "body"}, addedCard
	added := w.moves(t, plain, w.alone.ID)
	added.Set, added.Item.Body = []string{"plan", "body"}, agreed
	untouched(t, w.s, func() {
		for what, r := range map[string]Request{
			"start an unapproved card": w.moves(t, plain, ""), "bring an override in": w.moves(t, risky, w.alone.ID), "add one on the way": added,
			"take one off on the way": stripped, "take one where it can go": w.moves(t, kept, draft.ID),
		} {
			t.Log(what)
			reject(t, w.s, w.executor, r, 403)
		}
	})
	call(t, w.s, w.executor, w.moves(t, plain, w.alone.ID)) // as if it were added there
	if got := call(t, w.s, w.executor, w.moves(t, kept, w.alone.ID)).Item; got.Body != agreed {
		t.Errorf("the override is lost: %+v", got)
	}
	call(t, w.s, op, Request{Op: "drop", ID: w.sibling.ID})
	reject(t, w.s, w.executor, w.moves(t, w.single.ID, w.sibling.ID), 409)
}

// A move that waits for a launch is made as the session that asked, though it
// has ended since, and checked again at both ends.
func TestASessionsPendingMoveIsCheckedAgain(t *testing.T) {
	t.Parallel()
	for what, change := range map[string]func(*accessWorld, Actor){
		"": func(*accessWorld, Actor) {},
		"a question": func(w *accessWorld, worker Actor) {
			call(t, w.s, worker, Request{Op: "ask", ID: w.strange.ID, Body: "Which way?"})
		},
		"its plan stopped":     func(w *accessWorld, _ Actor) { call(t, w.s, op, Request{Op: "stop", ID: w.cross.ID}) },
		"the other plan ended": func(w *accessWorld, _ Actor) { call(t, w.s, op, Request{Op: "drop", ID: w.alone.ID}) },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := fleetWorld(t)
			l := &accessLog{}
			w.s.Logf = l.logf
			runPlan(t, w.s, w.cross.ID)
			worker, out := dispatch(t, w.s, w.strange)
			call(t, w.s, w.executor, w.moves(t, w.strange.ID, w.alone.ID))
			if got := itemOf(t, w.s, w.strange.ID); got.PlanMove == nil || got.PlanMove.By != w.executor.Name || got.Plan != w.cross.ID {
				t.Fatalf("not pending: %+v", got)
			}
			reject(t, w.s, w.planner, Request{Op: "drop", ID: w.strange.ID, Body: "x"}, 409)
			launched(t, w.s, out.Attempt.ID)
			change(w, worker)
			call(t, w.s, op, Request{Op: "task-stop", ID: w.own.ID})
			l.taken(t)
			applyDrops(t, w.s)
			got, lines := itemOf(t, w.s, w.strange.ID), l.taken(t)
			if moved := got.Plan == w.alone.ID; got.PlanMove != nil || moved != (what == "") || len(lines) != 1 || (lines[0].Result == accessCommitted) != moved || lines[0].Attempt != w.executor.Attempt {
				t.Fatalf("applied: %+v, logged %s", got, Encode(lines))
			}
			told := toOperator(t, w.s, w.strange.ID)
			if what != "" {
				if asksStill(t, w.s, w.strange.ID) != (what == "a question") || !strings.HasPrefix(told[len(told)-1].Lead, "Could not move "+w.strange.ID) {
					t.Errorf("refused late: %+v", told)
				}
				return
			}
			if u := latestOf(t, w.s, w.strange.ID, planMoved); u.Author != w.executor.Name {
				t.Errorf("who moved it: %+v", u)
			}
			want := []accessTarget{{"item", w.strange.ID, w.cross.ID, w.other.ID, relationInitiative, ""}, {"to", w.alone.ID, w.alone.ID, "", relationUngrouped, ""}, {"now", w.strange.ID, w.alone.ID, "", relationUngrouped, ""}}
			if !slices.Equal(lines[0].Targets, want) {
				t.Errorf("logged %s", Encode(lines[0]))
			}
		})
	}
}

func asksStill(t *testing.T, s Service, id string) (open bool) {
	t.Helper()
	inTx(t, s, func(tx *Tx) { open = OwnQuestion(tx, id) > 0 })
	return open
}

// A session's drop that waited, of a task or its plan, is called off with all
// that went with it when a task asked the operator something meanwhile.
func TestAPendingDropLeavesALaterQuestion(t *testing.T) {
	t.Parallel()
	for _, asks := range []bool{false, true} {
		for _, whole := range []bool{false, true} {
			w := fleetWorld(t)
			dropped, beside := w.strange, newTask(t, w.s, w.plan.Repo, w.cross.ID)
			if whole {
				dropped = w.cross
			}
			worker, out := dispatch(t, w.s, w.strange)
			call(t, w.s, w.executor, Request{Op: "drop", ID: dropped.ID, Body: "Not needed"})
			launched(t, w.s, out.Attempt.ID)
			if asks {
				call(t, w.s, worker, Request{Op: "ask", ID: w.strange.ID, Body: "Which way?"})
			}
			applyDrops(t, w.s)
			got := itemOf(t, w.s, dropped.ID)
			if (got.State == StateCancelled) == asks || (got.Dropped == nil) != asks || asksStill(t, w.s, w.strange.ID) != asks {
				t.Errorf("asks %v: %+v", asks, got)
			}
			if other := itemOf(t, w.s, beside.ID); (other.State == StateCancelled) != (whole && !asks) {
				t.Errorf("asks %v, whole %v: its sibling is %+v", asks, whole, other)
			}
			if told := toOperator(t, w.s, dropped.ID); asks && !strings.Contains(told[len(told)-1].Lead, "was not dropped, as the session of "+w.own.ID) {
				t.Errorf("the operator is told %+v", told)
			}
		}
	}
}

// A card starts nowhere while a question on its plan holds it, nor once the
// operator took the plan's approval back.
func TestATransferStartsNothingHeldBack(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	_, worker := working(t, w.s, w.strange)
	idle := newTask(t, w.s, w.plan.Repo, w.cross.ID)
	asked := call(t, w.s, worker, Request{Op: "ask", ID: w.cross.ID, Body: "Which way?"}).Updates[0]
	reject(t, w.s, w.executor, w.moves(t, idle.ID, ""), 409)
	reject(t, w.s, w.executor, w.moves(t, idle.ID, w.alone.ID), 409)
	call(t, w.s, op, Request{Op: "resolve", ReplyTo: asked.ID, Body: "This one"})
	call(t, w.s, w.executor, w.moves(t, idle.ID, w.alone.ID))
	call(t, w.s, op, overrideTo(w.alone.ID, "prepare"))
	reject(t, w.s, w.executor, w.moves(t, idle.ID, ""), 403)
}

// The waits of a one-shot that a session made, or had a plan wait on, are
// sessions' to lift, also once its card is in a plan again.
func TestASessionsWaitsStayTheirs(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	card := *call(t, w.s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: w.plan.Repo, Plan: w.cross.ID, Title: "Last", Body: addedCard, Depends: []string{w.strange.ID}}}).Item
	own := call(t, w.s, w.executor, w.moves(t, card.ID, "")).Item.Plan
	if got := itemOf(t, w.s, own); !slices.Equal(got.After, []string{w.strange.ID}) || !slices.Equal(got.SessionAfter, got.After) {
		t.Fatalf("alone: %+v", got)
	}
	for _, id := range []string{w.sibling.ID, w.alone.ID} {
		call(t, w.s, w.executor, Request{Op: "run", ID: id, Item: Item{After: []string{own}}})
	}
	call(t, w.s, w.executor, stopPlan(w.alone.ID))
	call(t, w.s, w.planner, w.moves(t, card.ID, w.cross.ID))
	stop := itemOf(t, w.s, w.alone.ID).SessionStop
	for _, waits := range [][]string{itemOf(t, w.s, w.sibling.ID).After, itemOf(t, w.s, w.sibling.ID).SessionAfter, stop.After, stop.SessionAfter} {
		if !slices.Equal(waits, []string{card.ID}) {
			t.Errorf("a wait on the one-shot is now %v", waits)
		}
	}
	call(t, w.s, w.planner, Request{Op: "run", ID: w.sibling.ID})
}

// A recovery hold follows the task without granting any rights.
func TestTransferPreservesRecoveryHolds(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	storeWrite(t, w.s, func(tx *Tx) {
		changeItem(tx, w.strange.ID, func(it *Item) { it.Held, it.HeldBy = true, HeldByRecovery })
	})
	call(t, w.s, w.executor, w.links(t, w.cross.ID, w.in.ID))
	call(t, w.s, w.executor, w.moves(t, w.strange.ID, w.alone.ID))
	if task := itemOf(t, w.s, w.strange.ID); !task.Held || task.HeldBy != HeldByRecovery {
		t.Errorf("transfer lost recovery hold: %+v", task)
	}
}

func TestNoTransferGivesAnInitiativesRights(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	working(t, w.s, w.strange)
	call(t, w.s, op, Request{Op: "task-move", ID: w.strange.ID, Move: &MoveRequest{Host: "devbox"}})
	working(t, w.s, itemOf(t, w.s, w.strange.ID)) // it started there
	for kind, a := range w.sessions() {
		for _, r := range []Request{w.links(t, w.cross.ID, w.in.ID), w.moves(t, w.strange.ID, w.sibling.ID)} {
			if got := refusedWith(t, w.s, a, r); got != 403 {
				t.Errorf("%s by the %s session: HTTP %d", r.Op, kind, got)
			}
		}
	}
	// Nor does a drop, after which it could come back there.
	call(t, w.s, w.main, Request{Op: "drop", ID: w.strange.ID, Body: "x"})
	reject(t, w.s, w.main, w.links(t, w.cross.ID, w.in.ID), 403)
	call(t, w.s, w.main, Request{Op: "reopen", ID: w.strange.ID})
	call(t, w.s, w.executor, w.moves(t, w.strange.ID, w.alone.ID)) // to no initiative
}

// The hold that a session set at the operator's word, on the plan it prepares
// too, stays with that session when another moves the task before its refused
// dispatch ends.
func TestAMoveKeepsWhoSetAHold(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	runPlan(t, w.s, w.cross.ID)
	_, out := dispatch(t, w.s, w.strange)
	version, err := w.s.CheckDispatch(w.strange.ID, out.Attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	refuse(t, w.s, Refusal{Attempt: out.Attempt.ID, Version: version, Reason: "the worktree is locked", Cause: "transient"})
	call(t, w.s, op, Request{Op: "say", ID: w.idea.ID, Body: "Stop the other one"})
	call(t, w.s, w.planning, Request{Op: "task-stop", ID: w.strange.ID, Body: "x"})
	call(t, w.s, w.planner, w.moves(t, w.strange.ID, w.alone.ID))
	resume := Request{Op: "task-resume", ID: w.strange.ID}
	reject(t, w.s, w.planner, resume, 403)
	call(t, w.s, w.planning, resume)
}

// Which initiative a plan is in decides what its sessions read and who may
// approve it, so a change of it gives neither away.
func TestARelinkGrantsNothingElse(t *testing.T) {
	t.Parallel()
	w := fleetWorld(t)
	reject(t, w.s, w.executor, w.links(t, w.plan.ID, w.other.ID), 403)
	reject(t, w.s, w.planner, w.links(t, w.planned(t), w.other.ID), 403)
	for _, a := range w.sessions() { // it would close the conversation
		reject(t, w.s, a, w.links(t, w.idea.ID, w.other.ID), 409)
	}
	call(t, w.s, w.executor, w.links(t, w.plan.ID, w.in.ID)) // no change

	// What was typed before a plan came is no word on it.
	c := newRoundCase(t)
	draft := newPlan(t, c.s, c.repo.ID, DeliveryTask)
	newTask(t, c.s, c.repo.ID, draft.ID)
	beside := newIdea(t, c.s, c.in, "Beside")
	other := startPlanning(t, c.s, c.a, c.in, beside)
	c.pass(time.Minute)
	c.say("Yes, start it", *c.now)
	c.pass(time.Minute)
	in := linking(draft.ID, InitiativeLink{ID: c.in.ID}, fieldInitiative)
	in.Version = draft.Version
	call(t, c.s, other, in)
	ok := quoting(draft.ID, "Yes, start it")
	reject(t, c.s, c.a, ok, 409)
	c.pass(time.Minute)
	c.say("Yes, start it", *c.now)
	c.pass(time.Minute)
	order := linking(draft.ID, InitiativeLink{Order: 1}, fieldOrder)
	order.Version = itemOf(t, c.s, draft.ID).Version
	call(t, c.s, other, order) // says nothing else than it did
	if got := call(t, c.s, c.a, ok).Item; got.ApprovedVersion == 0 {
		t.Errorf("approved: %+v", got)
	}
}
