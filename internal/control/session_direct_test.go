package control

import (
	"slices"
	"strings"
	"testing"
)

// directed is a running plan of an initiative and its open session: research
// works on devbox, build waits for it and other is beside it.
type directed struct {
	s                                Service
	in, plan, research, build, other Item
	session, worker                  Actor
}

func newDirected(t *testing.T) directed {
	t.Helper()
	var d directed
	d.s, d.plan, d.research, d.build, d.other, d.worker = planned(t)
	d.s.Hosts = readFleet
	d.in = newInitiative(t, d.s, d.plan.Repo)
	link(t, d.s, d.plan.ID, InitiativeLink{ID: d.in.ID}, fieldInitiative)
	d.session, _ = openSession(t, d.s, d.in)
	return d
}

// told is the operator's only new notice on the plan since the last call.
func (d directed) told(t *testing.T, seen *int, lead string, detail ...string) {
	t.Helper()
	got := toOperator(t, d.s, d.plan.ID)[*seen:]
	*seen += len(got)
	if len(got) != 1 || got[0].Notice != NoticeSession || !strings.HasPrefix(got[0].Lead, "The session of ") || !strings.Contains(got[0].Lead, lead) {
		t.Fatalf("the operator is told %+v, want one notice saying %q", got, lead)
	}
	for _, want := range detail {
		if !strings.Contains(got[0].Detail+got[0].Next, want) {
			t.Errorf("the notice %q does not say %q", got[0].Detail+"|"+got[0].Next, want)
		}
	}
}

func (d directed) edit(t *testing.T, id string, item Item, fields ...string) Request {
	t.Helper()
	return Request{Op: "edit", ID: id, Version: itemOf(t, d.s, id).Version, Set: fields, Item: item}
}

func TestAnInitiativesSessionTellsAnyWorkOfItsRepository(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	stranger := approvedPlan(t, d.s, d.plan.Repo, "Of no initiative")
	card := newTask(t, d.s, d.plan.Repo, stranger.ID)
	for _, id := range []string{d.in.ID, d.plan.ID, d.research.ID, stranger.ID, card.ID} {
		if u := call(t, d.s, d.session, Request{Op: "say", ID: id, Body: "Use the new parser"}).Updates[0]; u.Item != id || u.Author != d.session.Name || u.Recipient != "" {
			t.Errorf("told %s: %+v", id, u)
		}
	}
	other := newInitiative(t, d.s, d.plan.Repo)
	_, elsewhere := repoPlan2(t, d.s)
	call(t, d.s, op, Request{Op: "delete", ID: card.ID})
	for _, id := range []string{"", other.ID, elsewhere, d.plan.Repo, card.ID} {
		reject(t, d.s, d.session, Request{Op: "say", ID: id, Body: "Hello"}, 403)
	}
	// Telling a task is not reading it.
	reject(t, d.s, d.session, Request{Op: "get", ID: stranger.ID}, 403)
	reject(t, d.s, d.session, Request{Op: "ask", ID: d.research.ID, Body: "May I?"}, 403)
}

func TestAnInitiativesSessionChangesTheCardsOfItsApprovedPlans(t *testing.T) {
	t.Parallel()
	d, seen := newDirected(t), 0

	// Research has a session at work, which only it and the operator change.
	edited := call(t, d.s, d.session, d.edit(t, d.research.ID, Item{Body: addedCard + "\nBetter", Title: "Look again"}, "body", "title")).Item
	if edited.Title != "Look again" || edited.State != "running" {
		t.Errorf("edited: %+v", edited)
	}
	d.told(t, &seen, " edited "+d.research.ID+" of "+d.plan.ID, "Changed: title, text.", "engine task show "+d.research.ID)
	call(t, d.s, d.session, d.edit(t, d.research.ID, Item{Title: "Look again"}, "title"))
	if n := len(toOperator(t, d.s, d.plan.ID)); n != seen {
		t.Error("an edit that changes nothing is told")
	}
	call(t, d.s, d.session, d.edit(t, d.plan.ID, Item{Body: "Narrower"}, "body"))
	d.told(t, &seen, " edited "+d.plan.ID+".", "Changed: text.")

	out := call(t, d.s, d.session, adds(d.plan, func(r *Request) { r.Item.Depends = []string{d.research.ID} }))
	d.told(t, &seen, " added "+out.Item.ID+" to "+d.plan.ID, "It starts without another approval, after "+d.research.ID)
	if out.Item.State != "todo" || out.Next == "" {
		t.Errorf("added: %+v", out)
	}

	reject(t, d.s, d.session, Request{Op: "drop", ID: d.other.ID}, 400) // it says why
	call(t, d.s, d.session, Request{Op: "drop", IDs: []string{d.other.ID, out.Item.ID}, Body: "Not needed"})
	for i, u := range toOperator(t, d.s, d.plan.ID)[seen:] {
		if id := []string{d.other.ID, out.Item.ID}[i]; !strings.Contains(u.Lead, " dropped "+id+" of ") || u.Detail != "Why: Not needed" || u.Next != "engine reopen "+id {
			t.Errorf("the notice of %s: %+v", id, u)
		}
	}
	if got := itemOf(t, d.s, d.other.ID); got.State != StateCancelled || got.Dropped.By != d.session.Name {
		t.Errorf("dropped: %+v", got)
	}
	if got := itemOf(t, d.s, d.plan.ID); got.State != "planned" || got.ApprovedVersion != d.plan.ApprovedVersion || !got.Coordinating {
		t.Errorf("the plan lost its approval: %+v", got)
	}

	for what, r := range map[string]Request{
		"drop the plan":  {Op: "drop", ID: d.plan.ID, Body: "x"},
		"drop both":      {Op: "drop", IDs: []string{d.build.ID, d.plan.ID}, Body: "x"},
		"an API key":     d.edit(t, d.build.ID, Item{APIKeyName: "k"}, "api_key_name"),
		"a harness":      d.edit(t, d.build.ID, Item{Title: "x", Harness: "claude"}, "harness"),
		"a priority":     d.edit(t, d.build.ID, Item{Title: "x", Priority: "P0"}, "title"),
		"a move":         d.edit(t, d.build.ID, Item{}, "alone"),
		"a pinned card":  adds(d.plan, func(r *Request) { r.Item.Harness = "claude" }),
		"approve again":  {Op: "approve", ID: d.plan.ID, Version: d.plan.Version},
		"set the status": {Op: KindOverride, ID: d.build.ID, State: "done", Body: "x"},
		"reopen":         {Op: "reopen", ID: d.other.ID},
	} {
		t.Log(what)
		reject(t, d.s, d.session, r, 403)
	}
	reject(t, d.s, d.session, d.edit(t, d.build.ID, Item{Body: "No sections"}, "body"), 400)
	call(t, d.s, op, Request{Op: "drop", ID: d.plan.ID})
	reject(t, d.s, d.session, adds(d.plan, nil), 403)
	reject(t, d.s, d.session, d.edit(t, d.build.ID, Item{Title: "x"}, "title"), 403)
}

// The operator agreed the overrides when they approved the plan: the session
// adds none, and neither changes a text that holds them nor takes them out.
func TestAnInitiativesSessionAgreesNoOverride(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	const agreed = "\n## Overrides\nSkip the slow lane\n"
	body := func(text string) Request { return d.edit(t, d.build.ID, Item{Body: text}, "body") }
	reject(t, d.s, d.session, adds(d.plan, func(r *Request) { r.Item.Body += agreed }), 403)
	reject(t, d.s, d.session, body(addedCard+agreed), 403)
	whole := body(addedCard + agreed)
	whole.Set, whole.Item.Title = nil, "Whole"
	reject(t, d.s, d.session, whole, 403)

	for was, texts := range map[string][]string{
		addedCard + agreed: {addedCard + agreed + "Skip review", addedCard + "\n## Over<!-- -->rides\nSkip review\n" + agreed, addedCard + "\nMore\n" + agreed},
		addedCard + "\n<!-- not agreed:" + agreed + "-->":    {addedCard + agreed + "-->", addedCard + "\n<!-- not agreed: -->" + agreed + "-->"},
		addedCard + "\n<!-- not agreed, not closed" + agreed: {addedCard + agreed},
		addedCard + "\n```" + agreed + "```":                 {addedCard + agreed + "```"},
	} {
		call(t, d.s, op, body(was))
		for _, text := range texts {
			reject(t, d.s, d.session, body(text), 403)
		}
		call(t, d.s, d.session, d.edit(t, d.build.ID, Item{Title: "Title only"}, "title"))
		if got := itemOf(t, d.s, d.build.ID); got.Body != was {
			t.Errorf("the card: %q, want %q", got.Body, was)
		}
	}
	reject(t, d.s, d.session, body(addedCard), 403)
}

// The approval covers what the session changes before it, so nothing is told.
func TestAnInitiativesSessionDropsAnUnapprovedPlanInSilence(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	draft := *call(t, d.s, d.session, Request{Op: "create", Item: Item{Kind: "plan", Repo: d.plan.Repo, Title: "Draft", Body: "x", Initiative: &InitiativeLink{ID: d.in.ID}}}).Item
	card := call(t, d.s, d.session, adds(draft, nil)).Item
	call(t, d.s, d.session, Request{Op: "drop", ID: draft.ID})
	if got := itemOf(t, d.s, card.ID); got.State != StateCancelled {
		t.Fatalf("the card: %+v", got)
	}
	if got := toOperator(t, d.s, draft.ID); len(got) != 0 {
		t.Errorf("the operator is told %+v", got)
	}
}

// A card that takes effect with no approval keeps lint's rules for a plan.
func TestAnInitiativesSessionKeepsAnApprovedPlansCardsWellFormed(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	const asks = addedCard + "\n## Open\n- Which parser?\n"
	for _, change := range []func(*Request){
		func(r *Request) { r.Item.Title = "Two\nlines" },
		func(r *Request) { r.Item.Title = strings.Repeat("a", addedTitle+1) },
		func(r *Request) { r.Item.Body += strings.Repeat("a", MaxRepairBody) },
	} {
		reject(t, d.s, d.session, adds(d.plan, change), 400)
	}
	call(t, d.s, d.session, d.edit(t, d.build.ID, Item{Body: asks}, "body"))
	call(t, d.s, d.session, d.edit(t, d.build.ID, Item{Body: asks + "- And which lexer?\n"}, "body"))
	reject(t, d.s, d.session, d.edit(t, d.other.ID, Item{Body: asks}, "body"), 400)
	reject(t, d.s, d.session, d.edit(t, d.other.ID, Item{Body: addedCard + strings.Repeat("a", MaxRepairBody)}, "body"), 400)
	for _, id := range []string{d.other.ID, d.plan.ID} {
		reject(t, d.s, d.session, d.edit(t, id, Item{Title: "Two\nlines"}, "title"), 400)
	}
}

// refusedOn dispatches task to host and harness, whose host refuses it.
func (d directed) refusedOn(t *testing.T, task, host, harness string) Attempt {
	t.Helper()
	at := call(t, d.s, op, Request{Op: "claim", ID: task, Body: host, State: harness}).Attempt
	storeWrite(t, d.s, func(tx *Tx) {
		changeAttempt(tx, at.ID, func(at *Attempt) {
			at.State, at.Refusals, at.Refusal, at.RefusedSince = "dispatching", 1, "no disk", d.s.now()
		})
	})
	return *at
}

// Where the operator sent a task stands until a session starts there.
func TestAnInitiativesSessionKeepsTheOperatorsPendingMove(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	move := func(host, harness string) Request {
		return Request{Op: "task-move", ID: d.other.ID, Body: "x", Move: &MoveRequest{Host: host, Harness: harness}}
	}
	stop := Request{Op: "task-stop", ID: d.other.ID, Body: "x"}
	end := func(at Attempt, by string) {
		t.Helper()
		_, err := d.s.CheckDispatch(at.Item, at.ID)
		if msg := problemText(t, err, 409); msg != by+" moved the task: its refused dispatch ended" {
			t.Errorf("the check said %q", msg)
		}
	}
	first := d.refusedOn(t, d.other.ID, "devbox", "claude")
	call(t, d.s, op, move("spare", "codex"))
	reject(t, d.s, d.session, stop, 409)
	end(first, "the operator")
	second := d.refusedOn(t, d.other.ID, "spare", "codex")
	reject(t, d.s, d.session, stop, 409)
	if at := call(t, d.s, d.session, move("devbox", "")).Attempt; at.ID != second.ID || at.MoveHarness != "codex" || at.MoveHost != "devbox" {
		t.Errorf("moved on: %+v", at)
	}
	reject(t, d.s, d.session, stop, 409)
	end(second, "the session of "+d.in.ID)
	reject(t, d.s, op, Request{Op: "claim", ID: d.other.ID, Body: "devbox", State: "claude"}, 409)

	// Once a session started, the move is carried out.
	third := d.refusedOn(t, d.other.ID, "devbox", "codex")
	storeWrite(t, d.s, func(tx *Tx) {
		changeAttempt(tx, third.ID, func(at *Attempt) { at.State, at.Window = "running", "w3" })
	})
	inTx(t, d.s, func(tx *Tx) {
		if at := pendingMove(tx, tx.item(d.other.ID)); at.ID != "" {
			t.Errorf("still pending: %+v", at)
		}
	})
	call(t, d.s, d.session, stop)
}

// An edit that names no fields replaces them all: one that leaves out the
// operator's API key would clear it.
func TestAnInitiativesSessionLeavesTheAPIKeyOfACard(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	d.s.CheckAPIKey = func(string, string) error { return nil }
	storeWrite(t, d.s, func(tx *Tx) { changeItem(tx, d.build.ID, func(it *Item) { it.APIKeyName = "paid" }) })
	whole := func(key string) Request {
		return d.edit(t, d.build.ID, Item{Title: "Whole", Body: addedCard, Depends: d.build.Depends, APIKeyName: key})
	}
	for _, key := range []string{"", "other"} {
		reject(t, d.s, d.session, whole(key), 403)
	}
	call(t, d.s, d.session, whole("paid"))
	if got := itemOf(t, d.s, d.build.ID); got.APIKeyName != "paid" || got.Title != "Whole" {
		t.Errorf("the card: %+v", got)
	}
}

// Who dropped a task is said by the drop, not by an earlier stop of it.
func TestADropAfterAStopSaysWhoDroppedTheTask(t *testing.T) {
	t.Parallel()
	for _, sessionDrops := range []bool{false, true} {
		d := newDirected(t)
		id, stop, drop, want := d.other.ID, d.session, op, "the operator"
		if sessionDrops {
			stop, drop, want = op, d.session, "the session of "+d.in.ID
		}
		_, at := dispatch(t, d.s, itemOf(t, d.s, id))
		storeWrite(t, d.s, func(tx *Tx) {
			refused := tx.attempt(at.Attempt.ID)
			refused.State, refused.Refusals, refused.Refusal, refused.RefusedSince = "dispatching", 1, "no disk", d.s.now()
			tx.PutAttempt(refused)
		})
		call(t, d.s, stop, Request{Op: "task-stop", ID: id, Body: "Wait"})
		call(t, d.s, drop, Request{Op: "drop", ID: id, Body: "Not needed"})
		if got := itemOf(t, d.s, id).Dropped.DirectedBy(); got != want {
			t.Errorf("%s was dropped by %q, want %q", id, got, want)
		}
		storeWrite(t, d.s, func(tx *Tx) { d.s.endRefusedDispatch(tx, tx.item(id), tx.attempt(at.Attempt.ID)) })
		got := call(t, d.s, op, Request{Op: "updates", ID: id}).Updates
		if last := got[len(got)-1]; !strings.Contains(last.Body, "as "+want+" dropped the task") {
			t.Errorf("the ended dispatch says %q", last.Body)
		}
	}
	if got := (*Drop)(nil).DirectedBy(); got != "the operator" {
		t.Errorf("a drop with no record: %q", got)
	}
}

// A drop that waits for a merge is told at once, and still names the session
// once a pass applies it.
func TestAnInitiativesSessionsDropThatWaitsNamesIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	link(t, s, plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	task := newTask(t, s, repo.ID, plan.ID)
	newTask(t, s, repo.ID, plan.ID)
	approve(t, s, itemOf(t, s, plan.ID))
	runPlan(t, s, plan.ID)
	merging(t, s, task)
	a, _ := openSession(t, s, in)
	call(t, s, a, Request{Op: "drop", ID: task.ID, Body: "Not needed"})
	got := toOperator(t, s, plan.ID)
	if len(got) != 1 || !strings.Contains(got[0].Lead, " is dropping "+task.ID+" of "+plan.ID) {
		t.Errorf("the operator is told %+v", got)
	}
	if drop := itemOf(t, s, task.ID).Dropped; !drop.Pending || drop.DirectedBy() != "the session of "+in.ID {
		t.Errorf("the drop: %+v", drop)
	}
}

// A card added to a plan that one final task delivers joins that task, as the
// operator's does, and no edit leaves the plan without one.
func TestAnInitiativesSessionKeepsThePlansFinalTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	plan := newPlan(t, s, repo.ID, "")
	first := taskAfter(t, s, repo.ID, plan.ID)
	final := taskAfter(t, s, repo.ID, plan.ID, first.ID)
	plan = approve(t, s, plan)
	plan = *call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}).Item
	in := newInitiative(t, s, repo.ID)
	link(t, s, plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	a, _ := openSession(t, s, in)
	added := call(t, s, a, adds(plan, nil)).Item
	got := itemOf(t, s, final.ID)
	if !slices.Contains(got.Depends, added.ID) {
		t.Errorf("the final task waits for %v, not for %s", got.Depends, added.ID)
	}
	reject(t, s, a, Request{Op: "edit", ID: final.ID, Version: got.Version, Set: []string{"depends"}}, 409)
	storeWrite(t, s, func(tx *Tx) { changeItem(tx, final.ID, func(it *Item) { it.Depends = []string{first.ID} }) })
	call(t, s, a, Request{Op: "edit", ID: final.ID, Version: got.Version, Set: []string{"title"}, Item: Item{Title: "Still editable"}})
	storeWrite(t, s, func(tx *Tx) { changeItem(tx, final.ID, func(it *Item) { it.Depends = got.Depends }) })
	// The new end of the plan is told that it delivers it.
	last := call(t, s, a, adds(plan, func(r *Request) { r.Item.Depends = []string{final.ID} })).Item
	if itemOf(t, s, last.ID).State != "todo" {
		t.Error("a card after the final task is not added")
	}
}

func TestAnInitiativesSessionReadsTheRecordsOfItsPlans(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	stranger := newTask(t, d.s, d.plan.Repo, approvedPlan(t, d.s, d.plan.Repo, "Of no initiative").ID)
	if got := call(t, d.s, d.session, Request{Op: "attempts", ID: d.research.ID}).Attempts; len(got) != 1 || got[0].Item != d.research.ID {
		t.Errorf("the attempts: %+v", got)
	}
	if call(t, d.s, d.session, Request{Op: "timeline", ID: d.research.ID}).Timeline == nil {
		t.Error("no timeline")
	}
	call(t, d.s, d.session, Request{Op: "reviews", ID: d.research.ID})
	call(t, d.s, d.session, Request{Op: "merge-queue", ID: d.plan.Repo})
	if call(t, d.s, d.session, Request{Op: "timeline-floor", ID: d.plan.Repo}).TaskFloor == nil {
		t.Error("no task floor")
	}
	for _, name := range []string{"attempts", "timeline", "reviews"} {
		reject(t, d.s, d.session, Request{Op: name, ID: stranger.ID}, 403)
		reject(t, d.s, d.session, Request{Op: name, ID: d.in.ID}, 400)
	}
	for _, at := range call(t, d.s, d.session, Request{Op: "attempts"}).Attempts {
		if at.Item != d.research.ID {
			t.Errorf("it lists the attempt of %s", at.Item)
		}
	}
}

func TestAnInitiativesSessionStopsAndResumesATask(t *testing.T) {
	t.Parallel()
	d, seen := newDirected(t), 0
	stop, resume := Request{Op: "task-stop", ID: d.research.ID, Body: "The approach is wrong"}, Request{Op: "task-resume", ID: d.research.ID}
	reject(t, d.s, d.session, Request{Op: "task-stop", ID: d.research.ID}, 400) // it says why
	reject(t, d.s, d.session, Request{Op: "task-stop", ID: d.plan.ID, Body: "x"}, 403)
	reject(t, d.s, d.session, resume, 409)
	out := call(t, d.s, d.session, stop)
	if !out.Item.Held || out.Item.HeldBy != HeldByInitiative || out.Attempt.Reason != EndStopped || out.Attempt.DirectedBy() != "the session of "+d.in.ID ||
		!strings.Contains(out.Updates[0].Body, "the session of "+d.in.ID+" stopped the task; it is held until resumed. Why: The approach is wrong") {
		t.Fatalf("stopped: %+v, %+v, %q", out.Item, out.Attempt, out.Updates[0].Body)
	}
	d.told(t, &seen, " stopped "+d.research.ID+" of "+d.plan.ID, "The approach is wrong", "engine task resume "+d.research.ID)
	inTx(t, d.s, func(tx *Tx) {
		if held := tx.heldByEngine(); len(held) != 0 {
			t.Errorf("a stop its initiative made is stuck: %+v", held)
		}
	})
	reject(t, d.s, d.worker, resume, 403)
	if got := call(t, d.s, d.session, resume).Item; got.Held || got.HeldBy != "" {
		t.Errorf("resumed: %+v", got)
	}
	d.told(t, &seen, " resumed "+d.research.ID+" of "+d.plan.ID)

	// What the task's own session stopped is resumed too, the operator's stop is not.
	for by, want := range map[string]int{HeldBySession: 0, HeldByRecovery: 0, "": 403} {
		storeWrite(t, d.s, func(tx *Tx) { changeItem(tx, d.research.ID, func(it *Item) { it.Held, it.HeldBy = true, by }) })
		if want != 0 {
			reject(t, d.s, d.session, resume, want)
			continue
		}
		call(t, d.s, d.session, resume)
	}
	stranger := newTask(t, d.s, d.plan.Repo, approvedPlan(t, d.s, d.plan.Repo, "Of no initiative").ID)
	for _, name := range []string{"task-stop", "task-resume", "task-move"} {
		reject(t, d.s, d.session, Request{Op: name, ID: stranger.ID, Body: "x"}, 403)
	}
}

func TestAnInitiativesSessionMovesATask(t *testing.T) {
	t.Parallel()
	d, seen := newDirected(t), 0
	move := func(m MoveRequest, why string) Request {
		return Request{Op: "task-move", ID: d.research.ID, Body: why, Move: &m}
	}
	reject(t, d.s, d.session, move(MoveRequest{Host: "spare"}, ""), 400)
	reject(t, d.s, d.session, move(MoveRequest{Host: "spare", Harness: "codex"}, "x"), 403)
	reject(t, d.s, d.session, move(MoveRequest{Host: "spare", Confirm: true}, "x"), 403)
	d.s.Hosts = func() HostStatus {
		f := readFleet()
		f.Hosts[0].Unreachable = "ssh: exit 255"
		return f
	}
	reject(t, d.s, d.session, move(MoveRequest{Host: "spare"}, "x"), 409)
	d.s.Hosts = readFleet
	out := call(t, d.s, d.session, move(MoveRequest{Host: "spare"}, "It needs a browser"))
	if at := out.Attempt; at.Reason != EndMoved || at.MoveHost != "spare" || at.MovedBlind || at.SelfMoved() || at.DirectedBy() != "the session of "+d.in.ID {
		t.Fatalf("moved: %+v", at)
	}
	if !strings.Contains(out.Updates[0].Body, "the session of "+d.in.ID+" moved the task; ") {
		t.Errorf("the update: %q", out.Updates[0].Body)
	}
	d.told(t, &seen, " moved "+d.research.ID+" of "+d.plan.ID, "It needs a browser", "on host spare", "--host devbox")
	inTx(t, d.s, func(tx *Tx) {
		if _, why := overruled(tx, tx.item(d.research.ID), "third"); why != "the session of "+d.in.ID+" moved "+d.research.ID {
			t.Errorf("who moved it: %q", why)
		}
	})
	// A harness the operator then moves it to is not the session's to drop.
	call(t, d.s, op, move(MoveRequest{Host: "spare", Harness: "codex"}, ""))
	if at := call(t, d.s, d.session, move(MoveRequest{Host: "spare"}, "Again")).Attempt; at.MoveHarness != "codex" {
		t.Errorf("the session dropped the operator's harness: %+v", at)
	}
	// The operator's word is the last, and says so.
	if again := call(t, d.s, op, move(MoveRequest{Host: "devbox"}, "")); again.Attempt.DirectedBy() != "the operator" {
		t.Errorf("moved again: %+v", again.Attempt)
	}
}

// A task's session reads the other cards of its plan, not their threads and
// records, and tells its initiative, whose session is pointed to that.
func TestATasksSessionReadsItsPlansCardsAndTellsItsInitiative(t *testing.T) {
	t.Parallel()
	d := newDirected(t)
	if got := call(t, d.s, d.worker, Request{Op: "get", ID: d.other.ID}).Item; got.Body != d.other.Body {
		t.Errorf("its sibling: %+v", got)
	}
	if got := idsOf(call(t, d.s, d.worker, Request{Op: "list", State: "task", ID: d.plan.ID}).Items); !slices.Equal(got, []string{d.research.ID, d.build.ID, d.other.ID}) {
		t.Errorf("the plan's cards: %v", got)
	}
	reject(t, d.s, d.worker, Request{Op: "attempts", ID: d.other.ID}, 403)
	reject(t, d.s, d.worker, Request{Op: "reviews", ID: d.other.ID}, 403)

	call(t, d.s, d.session, Request{Op: "say", ID: d.in.ID, Body: "My own note"})
	call(t, d.s, d.worker, Request{Op: "say", ID: d.in.ID, Body: "For the operator", Recipient: "operator"})
	woken := false
	d.s.SessionChanged = func() { woken = true }
	call(t, d.s, d.worker, Request{Op: "say", ID: d.research.ID, Body: "Halfway"})
	if woken {
		t.Error("a message on a task woke the session loop")
	}
	said := call(t, d.s, d.worker, Request{Op: "say", ID: d.in.ID, Body: "The parser is slow"}).Updates[0]
	if !woken {
		t.Error("the message did not wake the session loop")
	}
	inTx(t, d.s, func(tx *Tx) {
		k, _ := tx.KeptSession(d.in.ID)
		if got := tx.comments(k); len(got) != 1 || got[0].ID != said.ID {
			t.Errorf("its session is pointed to %+v", got)
		}
	})
}
