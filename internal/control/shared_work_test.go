package control

import (
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// clients are the world's sessions, each over the server's own API.
func (w *accessWorld) clients(t *testing.T) map[string]func(Request) (Response, error) {
	t.Helper()
	server := httptest.NewServer(Handler(w.s, "operator-secret", t.Logf))
	t.Cleanup(server.Close)
	out := map[string]func(Request) (Response, error){}
	for kind, a := range w.sessions() {
		token := Secret()
		storeWrite(t, w.s, func(tx *Tx) { tx.PutCredential(digest([]byte(token)), a) })
		c := Client{URL: server.URL, Token: token}
		out[kind] = func(r Request) (Response, error) {
			if r.Key == "" {
				r.Key = Secret()
			}
			return c.Call(t.Context(), r)
		}
	}
	return out
}

func TestSharedWorkIsClassifiedAsWork(t *testing.T) {
	t.Parallel()
	for _, name := range accessOps[accessWork] {
		if name == "say" || name == "reply" {
			continue
		}
		if !sharedWork(Request{Op: name}) {
			t.Errorf("%s bypasses repository scope", name)
		}
		if sessionRights[name] != nil {
			t.Errorf("%s is shared and has a check of its own", name)
		}
	}
}

// must is what send answers r with, which it must not refuse.
func must(t *testing.T, kind string, send func(Request) (Response, error)) func(Request) Response {
	return func(r Request) Response {
		t.Helper()
		out, err := send(r)
		if err != nil {
			t.Fatalf("%s %s by the %s session: %v", r.Op, r.ID, kind, err)
		}
		return out
	}
}

// Every kind of session plans and edits work of any plan of its repository, at
// its version, as itself, and the operator is told what it did to an approved
// one.
func TestEverySessionEditsTheWorkOfItsRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for kind, send := range w.clients(t) {
		for _, plan := range []Item{w.sibling, w.cross, w.alone} {
			w.edits(t, kind, plan, must(t, kind, send))
		}
	}
}

// edits has the session of that kind add two cards to plan and change them and
// the plan.
func (w *accessWorld) edits(t *testing.T, kind string, plan Item, do func(Request) Response) {
	t.Helper()
	told := len(toOperator(t, w.s, plan.ID))
	one := do(Request{Op: "create", Item: Item{Kind: "task", Repo: plan.Repo, Plan: plan.ID, Title: "One", Body: addedCard, Priority: "P1", Tier: "light", Requires: []string{"docker"}}}).Item
	two := do(Request{Op: "create", Item: Item{Kind: "task", Repo: plan.Repo, Plan: plan.ID, Title: "Two", Body: addedCard, Depends: []string{one.ID}}}).Item
	if one.Priority != "P1" || one.Tier != "light" || !slices.Equal(one.Requires, []string{"docker"}) || !slices.Equal(two.Depends, []string{one.ID}) {
		t.Errorf("the %s session added %+v, %+v", kind, one, two)
	}
	got := do(Request{Op: "edit", ID: two.ID, Version: 1, Set: []string{"title", "body", "depends", "requires", "tier"},
		Item: Item{Title: "Three", Body: addedCard + "\nMore", Requires: []string{"docker"}, Tier: "deep", Priority: "P0"}}).Item
	if got.Title != "Three" || got.Tier != "deep" || got.Priority != "P0" || len(got.Depends) != 0 || got.Version != 2 {
		t.Errorf("the %s session edited %+v", kind, got)
	}
	if got = do(Request{Op: "priority", ID: two.ID, Version: 2, Item: Item{Priority: "P2"}}).Item; got.Priority != "P2" || got.Version != 3 {
		t.Errorf("the %s session gave the priority: %+v", kind, got)
	}
	now := itemOf(t, w.s, plan.ID)
	if got = do(Request{Op: "edit", ID: plan.ID, Version: now.Version, Set: []string{"body"}, Item: Item{Body: "By the " + kind}}).Item; got.ApprovedVersion != now.ApprovedVersion || got.State != now.State {
		t.Errorf("the edit of %s changed its approval: %+v", plan.ID, got)
	}
	if u := lastUpdate(t, w.s, two.ID); u.Author != w.sessions()[kind].Name || u.Kind != "priority" {
		t.Errorf("the update names another author: %+v", u)
	}
	var leads []string
	for _, u := range toOperator(t, w.s, plan.ID)[told:] {
		leads = append(leads, u.Lead)
	}
	all := strings.Join(leads, "\n")
	if len(leads) != 5 || !strings.Contains(all, "added "+one.ID+" to "+plan.ID) || !strings.Contains(all, "edited "+two.ID+" of "+plan.ID) || !strings.Contains(all, "edited "+plan.ID+".") {
		t.Errorf("the operator is told of the %s session:\n%s", kind, all)
	}
}

// Every kind of session starts plans and initiatives and keeps the content of
// any initiative of its repository.
func TestEverySessionManagesTheInitiativesOfItsRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for kind, send := range w.clients(t) {
		do := must(t, kind, send)
		made := do(Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: w.plan.Repo, Word: "goal", Title: "Of the " + kind, Body: "Why"}}).Item
		for _, in := range []string{made.ID, w.other.ID, w.in.ID} {
			version := itemOf(t, w.s, in).Version
			got := do(Request{Op: "edit", ID: in, Version: version, Set: []string{"title", "body"}, Item: Item{Title: "By the " + kind, Body: "Brief of the " + kind}}).Item
			if got.Title != "By the "+kind || got.Version != version+1 {
				t.Errorf("the %s session edited %+v", kind, got)
			}
			f := do(Request{Op: OpFinding, ID: in, Body: "It is slow"}).Initiative.Findings[0]
			do(Request{Op: OpFindingClose, ID: in, After: f.ID})
			do(Request{Op: OpRules, ID: in, Body: "None"})
			page := 0
			if p := pageAt(t, w.s, op, in, 0); p != nil {
				page = p.Version
			}
			do(setPage(in, page, "docs/"+in+".md", "Read by the "+kind))
			file := &InitiativeFileRequest{Name: "raw-" + kind}
			do(putFileRequest(in, file.Name, []byte("x")))
			do(Request{Op: OpFileRemove, ID: in, File: file})
			do(Request{Op: OpFileRestore, ID: in, File: file})
			m := &Measurement{Name: "wall", Value: "9", Unit: "s"}
			do(Request{Op: OpMeasureAdd, ID: in, Measure: m})
			do(Request{Op: OpMeasureTarget, ID: in, Measure: m})

			idea := do(Request{Op: "create", Item: Item{Kind: "plan", Repo: w.plan.Repo, Title: "Later", Body: "x", Priority: "P0", Initiative: &InitiativeLink{ID: in, Idea: true}}}).Item
			if idea.Initiative == nil || !idea.Initiative.Idea || idea.Priority != "P0" || idea.State != "prepare" {
				t.Errorf("the idea of the %s session: %+v", kind, idea)
			}
			first := linking(idea.ID, InitiativeLink{Order: 1}, fieldOrder, fieldIdea)
			first.Version = idea.Version
			if got := do(first).Item.Initiative; got.Order != 1 || got.Idea {
				t.Errorf("the %s session put it at %+v", kind, got)
			}
			call(t, w.s, op, Request{Op: "drop", ID: idea.ID})
			ended := linking(idea.ID, InitiativeLink{Result: "Twice as fast", Lesson: "Measure"}, fieldResult, fieldLesson)
			ended.Version = itemOf(t, w.s, idea.ID).Version
			if got := do(ended).Item.Initiative; got.Result != "Twice as fast" || got.Lesson != "Measure" {
				t.Errorf("the %s session recorded %+v", kind, got)
			}
		}
	}
}

// protected is a card with a pin and a key, one with an agreed override, and
// what a session may not do to either or to what its repository shares.
func (w *accessWorld) protected(t *testing.T) (pinned, agreed Item, refused map[string]Request) {
	t.Helper()
	pinned = *call(t, w.s, op, Request{Op: "create", PinReason: "It is mine", Item: Item{Kind: "task", Repo: w.plan.Repo, Plan: w.alone.ID, Title: "Pinned", Body: addedCard, Harness: "claude", APIKeyName: "team"}}).Item
	agreed = *call(t, w.s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: w.plan.Repo, Plan: w.cross.ID, Title: "Agreed", Body: addedCard + "\n## Overrides\nSkip the slow lane"}}).Item
	edit := func(it Item, to Item, fields ...string) Request {
		return Request{Op: "edit", ID: it.ID, Version: it.Version, Set: fields, Item: to}
	}
	whole := Item{Title: "Whole", Body: addedCard}
	withKey, withPin := whole, whole
	withKey.APIKeyName, withPin.Harness = "team", "claude"
	repo := itemOf(t, w.s, w.plan.Repo)
	pin := edit(w.single, Item{Harness: "codex"}, "harness")
	pin.PinReason = "I like it"
	create := func(change func(*Item)) Request {
		i := Item{Kind: "task", Repo: w.plan.Repo, Plan: w.alone.ID, Title: "New", Body: addedCard}
		change(&i)
		return Request{Op: "create", Item: i}
	}
	return pinned, agreed, map[string]Request{
		"clear the pin": edit(pinned, Item{}, "harness"), "clear the key": edit(pinned, Item{}, "api_key_name"), "name the same key": edit(pinned, Item{APIKeyName: "team"}, "api_key_name"),
		"title and pin": edit(pinned, Item{Title: "Mine", Harness: "codex"}, "title", "harness"), "whole card without either": edit(pinned, whole),
		"whole card without the pin": edit(pinned, withKey), "whole card without the key": edit(pinned, withPin), "a pin with a reason": pin,
		"take the override out": edit(agreed, Item{Body: addedCard}, "body"), "whole card without the override": edit(agreed, whole),
		"another override": edit(w.single, Item{Body: agreed.Body}, "body"), "an override on the plan": edit(w.alone, Item{Body: "x\n## Overrides\nSkip"}, "body"),
		"a new card with an override": create(func(i *Item) { i.Body = agreed.Body }), "a new card with a pin": create(func(i *Item) { i.Harness = "claude" }),
		"a new card with a key": create(func(i *Item) { i.APIKeyName = "team" }), "a new plan's gates": create(func(i *Item) { i.Kind, i.Plan, i.Gates = "plan", "", &testGates }),
		"a new repository": {Op: "create", Item: Item{Kind: "repo", Title: "x", Slug: "o/x", Remote: "r"}},
		"set its status":   {Op: KindOverride, ID: w.single.ID, State: "done", Body: "x"}, "restore": {Op: "restore", ID: w.single.ID},
		"a new one-shot": {Op: "do", Item: Item{Repo: w.plan.Repo, Title: "x", Body: addedCard}}, "approve": {Op: "approve", ID: w.farPlan.ID, Version: 1},
		"the session's host":   {Op: "edit", ID: w.other.ID, Version: 1, Set: []string{"title", fieldHost}, Item: Item{Title: "x", Host: "mac"}},
		"the repository":       {Op: "edit", ID: repo.ID, Version: repo.Version, Item: Item{Requires: []string{"docker"}}},
		"the default delivery": {Op: "delivery", ID: repo.ID, Version: repo.Version, Item: Item{Delivery: DeliveryPlan}},
		"the gates":            {Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &testGates}},
		"finish an idea":       {Op: OpPlanFinish, ID: w.idea.ID, Item: Item{PR: externalPR(repo.Slug), Initiative: &InitiativeLink{Result: "x", Lesson: "y"}}},
		"ask with an edit":     {Op: "edit", ID: w.single.ID, Version: w.single.Version, Set: []string{"title"}, Item: Item{Title: "x"}, Recipient: "operator", RequiresReply: true},
	}
}

func TestNoSessionChangesWhatOnlyTheOperatorDecides(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	w.s.CheckAPIKey = func(string, string) error { return nil }
	pinned, agreed, refused := w.protected(t)
	before := mustSnapshot(t, w.s)
	for kind, a := range w.sessions() {
		for what, r := range refused {
			if got := refusedWith(t, w.s, a, r); got != 403 {
				t.Errorf("%s by the %s session: HTTP %d", what, kind, got)
			}
		}
	}
	if after := mustSnapshot(t, w.s); !reflect.DeepEqual(before.Items, after.Items) || len(before.Updates) != len(after.Updates) {
		t.Error("a refused change left a mark")
	}
	// What is beside them changes, and they stay.
	for _, a := range w.sessions() {
		now := itemOf(t, w.s, pinned.ID)
		got := call(t, w.s, a, Request{Op: "edit", ID: pinned.ID, Version: now.Version, Set: []string{"title"}, Item: Item{Title: "By " + a.Name}}).Item
		whole := call(t, w.s, a, Request{Op: "edit", ID: pinned.ID, Version: got.Version, Item: Item{Title: "Whole", Body: addedCard, Harness: "claude", APIKeyName: "team", Tier: "deep"}}).Item
		if whole.Harness != "claude" || whole.PinReason != pinned.PinReason || whole.APIKeyName != "team" || whole.Tier != "deep" {
			t.Errorf("the pinned card: %+v", whole)
		}
		now = itemOf(t, w.s, agreed.ID)
		if got := call(t, w.s, a, Request{Op: "edit", ID: agreed.ID, Version: now.Version, Item: Item{Title: "By " + a.Name, Body: now.Body}}).Item; got.Body != agreed.Body {
			t.Errorf("the agreed card: %+v", got)
		}
	}
}

// A request that names anything of another repository changes nothing, wherever
// it names it.
func TestNoSessionWritesToAnotherRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	name := itemOf(t, w.s, w.farTask.ID).Name
	task := func(change func(*Item)) Request {
		i := Item{Kind: "task", Repo: w.plan.Repo, Plan: w.alone.ID, Title: "New", Body: addedCard}
		change(&i)
		return Request{Op: "create", Item: i}
	}
	relink := linking(w.cross.ID, InitiativeLink{ID: w.far.ID}, fieldInitiative)
	relink.Version = itemOf(t, w.s, w.cross.ID).Version
	refused := []Request{
		{Op: "edit", ID: w.farTask.ID, Version: 1, Set: []string{"title"}, Item: Item{Title: "x"}}, {Op: "edit", ID: name, Version: 1, Set: []string{"title"}, Item: Item{Title: "x"}},
		{Op: "edit", ID: w.far.ID, Version: 1, Set: []string{"title"}, Item: Item{Title: "x"}}, {Op: "edit", ID: "t9999", Version: 1, Set: []string{"title"}, Item: Item{Title: "x"}},
		{Op: "edit", ID: w.single.ID, Version: w.single.Version, Set: []string{"depends"}, Item: Item{Depends: []string{w.farTask.ID}}}, relink,
		{Op: "priority", ID: w.farPlan.ID, Version: 1, Item: Item{Priority: "P0"}},
		{Op: "conversion-preview", ID: w.farPlan.ID}, {Op: "delivery", ID: w.farPlan.ID, Version: 1, Item: Item{Delivery: DeliveryPlan}}, {Op: "delivery", ID: w.farPlan.Repo, Version: 1, Item: Item{Delivery: DeliveryPlan}},
		{Op: "create", Item: Item{Kind: "plan", Repo: w.farPlan.Repo, Title: "x"}}, {Op: "create", Item: Item{Kind: KindInitiative, Repo: w.farPlan.Repo, Title: "x"}},
		{Op: "create", Item: Item{Kind: "plan", Repo: w.plan.Repo, Title: "x", Initiative: &InitiativeLink{ID: w.far.ID}}},
		task(func(i *Item) { i.Repo, i.Plan = w.farPlan.Repo, w.farPlan.ID }), task(func(i *Item) { i.Plan = w.farPlan.ID }), task(func(i *Item) { i.Depends = []string{w.farTask.ID} }),
		{Op: "run", ID: w.farPlan.ID}, {Op: "run", ID: w.alone.ID, Item: Item{After: []string{w.farTask.ID}}}, {Op: "stop", ID: w.farPlan.ID, Body: "x"}, {Op: "task-stop", ID: w.farTask.ID, Body: "x"},
		{Op: "task-resume", ID: w.farTask.ID}, {Op: "task-move", ID: w.farTask.ID, Body: "x", Move: &MoveRequest{Host: "spare"}}, {Op: "task-wait", ID: w.farTask.ID, Version: 1, Item: Item{After: []string{w.single.ID}}},
		{Op: "task-wait", ID: w.single.ID, Version: 1, Item: Item{After: []string{w.farTask.ID}}}, {Op: "state", ID: w.farTask.ID, Version: 1, State: "todo"}, {Op: "reopen", ID: w.farTask.ID},
		{Op: "drop", IDs: []string{w.single.ID, w.farTask.ID}, Body: "x"}, {Op: "cancel", ID: w.farPlan.ID, Body: "x"}, {Op: "task-cancel", ID: w.farTask.ID, Body: "x"}, {Op: "say", ID: w.farTask.ID, Body: "x"}, {Op: "say", ID: w.far.ID, Body: "x"},
		{Op: "edit", ID: w.single.ID, Version: w.single.Version, Set: []string{"plan"}, Item: Item{Plan: w.farPlan.ID}}, {Op: "edit", ID: w.farTask.ID, Version: 1, Set: []string{"plan"}, Item: Item{Plan: w.alone.ID}}, {Op: "edit", ID: w.farTask.ID, Version: 1, Set: []string{"alone"}},
		{Op: OpFinding, ID: w.far.ID, Body: "x"}, {Op: OpRules, ID: w.far.ID, Body: "x"}, setPage(w.far.ID, 0, "docs/x.md", "x"), putFileRequest(w.far.ID, "raw", []byte("x")),
		{Op: OpFileRestore, ID: w.far.ID, File: &InitiativeFileRequest{Name: "raw"}}, {Op: OpMeasureAdd, ID: w.far.ID, Measure: &Measurement{Name: "wall", Value: "9", Unit: "s"}},
	}
	before := mustSnapshot(t, w.s)
	for kind, a := range w.sessions() {
		for _, r := range refused {
			if got := refusedWith(t, w.s, a, r); got != 403 {
				t.Errorf("%s %s by the %s session: HTTP %d", r.Op, Encode(r.Item), kind, got)
			}
		}
	}
	if after := mustSnapshot(t, w.s); !reflect.DeepEqual(before.Items, after.Items) || len(before.Updates) != len(after.Updates) {
		t.Error("a refused change left a mark")
	}
}

// A card at work takes an ordinary edit from any session, and its execution
// goes on.
func TestASessionEditsACardAtWork(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	live, worker := working(t, w.s, w.strange)
	later := w.s.now().Add(time.Minute)
	w.s.Now = func() time.Time { return later }
	for kind, a := range w.sessions() {
		for _, id := range []string{live.ID, w.own.ID} {
			now := itemOf(t, w.s, id)
			got := call(t, w.s, a, Request{Op: "edit", ID: id, Version: now.Version, Set: []string{"body"}, Item: Item{Body: addedCard + "\nBy the " + kind}}).Item
			if got.State != "running" || got.Attempt != now.Attempt || got.Version != now.Version+1 {
				t.Errorf("the %s session edited %+v", kind, got)
			}
			if got := refusedWith(t, w.s, a, Request{Op: "edit", ID: id, Version: now.Version, Set: []string{"title"}, Item: Item{Title: "Late"}}); got != 409 {
				t.Errorf("an edit over a version it did not read: HTTP %d", got)
			}
			for _, r := range []Request{{Op: "edit", Set: []string{"title"}, Item: Item{Title: "Late"}}, {Op: "priority", Item: Item{Priority: "P0"}}} {
				r.ID = id
				if got := refusedWith(t, w.s, a, r); got != 409 {
					t.Errorf("%s without a version: HTTP %d", r.Op, got)
				}
			}
		}
	}
	inTx(t, w.s, func(tx *Tx) {
		if first, last := tx.PendingRange(tx.item(live.ID), tx.attempt(worker.Attempt)); first == 0 || last <= first {
			t.Errorf("its session is not told of the edits: %d to %d", first, last)
		}
	})
}

// What keeps a valid change from being made is said as it is.
func TestASessionIsToldWhyWorkTakesNoChange(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	finish(t, w.s, w.sibling.ID)
	for _, id := range []string{w.alone.ID, w.other.ID} {
		call(t, w.s, op, Request{Op: "delete", ID: id})
	}
	edit := func(id string) Request {
		return Request{Op: "edit", ID: id, Version: itemOf(t, w.s, id).Version, Set: []string{"title"}, Item: Item{Title: "Late"}}
	}
	raise := edit(w.near.ID)
	raise.Op, raise.Set, raise.Item = "priority", nil, Item{Priority: "P0"}
	for kind, a := range w.sessions() {
		for _, c := range []struct {
			r   Request
			why string
		}{{edit(w.sibling.ID), w.sibling.ID + " is done"}, {edit(w.near.ID), w.sibling.ID + " is done"}, {raise, w.sibling.ID + " is done"},
			{edit(w.alone.ID), w.alone.ID + " is deleted"}, {edit(w.single.ID), w.single.ID + " is deleted"}, {edit(w.other.ID), w.other.ID + " is deleted"}} {
			c.r.Key = Secret()
			_, err := w.s.Execute(a, c.r)
			if got := problemText(t, err, 409); !strings.Contains(got, c.why) {
				t.Errorf("the %s session is told %q, want %q", kind, got, c.why)
			}
		}
	}
}

// An ended session changes nothing, though its credential was good.
func TestAnEndedSessionSharesNoWork(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	sessions := w.sessions()
	storeWrite(t, w.s, func(tx *Tx) {
		for _, a := range sessions {
			changeAttempt(tx, a.Attempt, func(at *Attempt) { at.State = "ended" })
		}
	})
	for kind, a := range sessions {
		for _, r := range []Request{{Op: "edit", ID: w.single.ID, Version: w.single.Version, Set: []string{"title"}, Item: Item{Title: "x"}},
			{Op: "create", Item: Item{Kind: "plan", Repo: w.plan.Repo, Title: "x"}}, {Op: OpFinding, ID: w.other.ID, Body: "x"}, {Op: "conversion-preview", ID: w.alone.ID},
			{Op: "run", ID: w.alone.ID}, {Op: "drop", ID: w.single.ID, Body: "x"}, {Op: "say", ID: w.single.ID, Body: "x"}} {
			if got := refusedWith(t, w.s, a, r); got != 403 {
				t.Errorf("%s by an ended %s session: HTTP %d", r.Op, kind, got)
			}
		}
	}
}

// The log says whose work each change was of.
func TestASharedChangeIsLoggedWithItsGroup(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	live, _ := working(t, w.s, w.strange)
	strange, single := accessTarget{"item", live.ID, w.cross.ID, w.other.ID, relationInitiative, ""}, accessTarget{"item", w.single.ID, w.alone.ID, "", relationUngrouped, ""}
	for kind, a := range w.sessions() {
		for _, c := range []struct {
			target accessTarget
			change func(*Request)
		}{
			{strange, func(r *Request) { r.Op, r.Set, r.Item.Title = "edit", []string{"title"}, "By "+a.Name }},
			{single, func(r *Request) { r.Op, r.Item.Priority = "priority", "P1" }},
		} {
			r := Request{ID: c.target.ID, Version: itemOf(t, w.s, c.target.ID).Version, Key: Secret()}
			c.change(&r)
			for _, result := range []string{accessCommitted, accessReplayed} {
				got := l.one(t, func() { call(t, w.s, a, r) })
				if got.Result != result || got.Attempt != a.Attempt || got.Access != accessWork || !slices.Equal(got.Targets, []accessTarget{c.target}) {
					t.Errorf("%s by the %s session: %s", r.Op, kind, Encode(got))
				}
			}
		}
		out := Request{Op: "create", Key: Secret(), Item: Item{Kind: "task", Repo: w.plan.Repo, Plan: w.alone.ID, Title: "New", Body: addedCard}}
		got := l.one(t, func() { call(t, w.s, a, out) })
		if !slices.ContainsFunc(got.Targets, func(at accessTarget) bool {
			return at.As == "now" && at.Plan == w.alone.ID && at.Relation == relationUngrouped
		}) {
			t.Errorf("a new card by the %s session: %s", kind, Encode(got))
		}
	}
}

// planned is the plan of the world's dispatched planner.
func (w *accessWorld) planned(t *testing.T) (id string) {
	t.Helper()
	inTx(t, w.s, func(tx *Tx) { id = tx.attempt(w.planner.Attempt).Item })
	return id
}

// A dispatched planner writes its approved plan's cards without a word to the
// operator, who is told of what else it changes there.
func TestAPlannersChangesBeyondItsCardsAreTold(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	plan := itemOf(t, w.s, w.planned(t))
	told := 0
	expect := func(what string, says ...string) {
		t.Helper()
		notices := toOperator(t, w.s, plan.ID)[told:]
		told += len(notices)
		if len(notices) != len(says) {
			t.Fatalf("%s: the operator is told %+v", what, notices)
		}
		for i, say := range says {
			if !strings.Contains(notices[i].Lead+notices[i].Detail, say) {
				t.Errorf("%s: the operator is told %+v, want %q", what, notices[i], say)
			}
		}
	}
	change := func(op, id string, set []string, to Item) Item {
		t.Helper()
		return *call(t, w.s, w.planner, Request{Op: op, ID: id, Version: itemOf(t, w.s, id).Version, Set: set, Item: to}).Item
	}
	expect("the approval")
	card := *call(t, w.s, w.planner, Request{Op: "create", Item: Item{Kind: "task", Repo: plan.Repo, Plan: plan.ID, Title: "One", Body: addedCard}}).Item
	change("edit", card.ID, []string{"title", "body", "tier"}, Item{Title: "Two", Body: addedCard + "\nMore", Tier: "deep"})
	expect("its card writing")
	call(t, w.s, w.planner, Request{Op: "create", Item: Item{Kind: "task", Repo: plan.Repo, Plan: plan.ID, Title: "Soon", Body: addedCard, Priority: "P0"}})
	expect("a new card's priority", "Its priority is P0.")
	change("edit", plan.ID, []string{"title", "body"}, Item{Title: "Another plan", Body: "Something else"})
	expect("an edit of the plan", "edited "+plan.ID+".Changed: title, text")
	change("priority", plan.ID, nil, Item{Priority: "P0"})
	expect("the plan's priority", "Changed: priority")
	change("priority", card.ID, nil, Item{Priority: "P1"})
	expect("a card's priority", "edited "+card.ID+" of "+plan.ID)
	live, _ := working(t, w.s, itemOf(t, w.s, card.ID))
	change("edit", live.ID, []string{"title"}, Item{Title: "At work"})
	expect("an edit of a card at work", "edited "+card.ID+" of "+plan.ID)
}

// A planner's own cards may take an override of the plan, and one that another
// wrote keeps what it has.
func TestAPlannerKeepsTheOverridesOthersWrote(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	plan := itemOf(t, w.s, w.planned(t))
	agreed := addedCard + "\n## Overrides\nSkip the slow lane"
	create := func(a Actor) Item {
		return *call(t, w.s, a, Request{Op: "create", Item: Item{Kind: "task", Repo: plan.Repo, Plan: plan.ID, Title: "One", Body: agreed}}).Item
	}
	without := func(it Item) Request {
		return Request{Op: "edit", ID: it.ID, Version: it.Version, Set: []string{"body"}, Item: Item{Body: addedCard}}
	}
	theirs, own := create(op), create(w.planner)
	reject(t, w.s, w.planner, without(theirs), 403)
	if got := itemOf(t, w.s, theirs.ID); got.Body != agreed {
		t.Errorf("the operator's card: %+v", got)
	}
	call(t, w.s, w.planner, without(own))
}

// A page may not name the work its author reads, and a refusal tells nothing of
// another repository's.
func TestAPageRefusalTellsNothingOfAnotherRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for kind, a := range w.sessions() {
		_, err := w.s.Execute(a, func() Request {
			r := setPage(w.in.ID, 0, "docs/x.md", "Like "+w.far.ID+", and "+w.alone.ID)
			r.Key = Secret()
			return r
		}())
		if got := problemText(t, err, 400); strings.Contains(got, w.far.ID) || !strings.Contains(got, w.alone.ID) {
			t.Errorf("the %s session is told %q", kind, got)
		}
	}
	reject(t, w.s, op, setPage(w.in.ID, 0, "docs/x.md", "Like "+w.far.ID), 400)
	call(t, w.s, w.executor, setPage(w.in.ID, 0, "docs/x.md", "Like "+w.far.ID))
}
