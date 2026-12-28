package control

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// openSession opens the session of in, and is its credential's actor.
func openSession(t *testing.T, s Service, in Item) (Actor, Attempt) {
	t.Helper()
	call(t, s, op, Request{Op: OpSessionOpen, ID: in.ID})
	return reserveOn(t, s, in, "devbox")
}

func reserveOn(t *testing.T, s Service, in Item, host string) (Actor, Attempt) {
	t.Helper()
	if err := s.ReserveSession(in.ID, "devbox", host, "claude", "c1"); err != nil {
		t.Fatal(err)
	}
	id := itemOf(t, s, in.ID).Attempt
	o, err := s.BeginOpening(id, false, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.Authenticate(o.Credential, "the-operator's")
	if err != nil || a.Role != "worker" || a.Attempt != id {
		t.Fatalf("the credential is %+v's: %v", a, err)
	}
	return a, o.Attempt
}

// The session of an initiative runs only its rights: every other operation
// the server has is refused to it, whatever it names.
func TestEveryOperationButItsRightsIsRefusedToAnInitiativesSession(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	mine := newIdea(t, s, in, "Mine")
	a, _ := openSession(t, s, in)
	before := itemOf(t, s, in.ID)
	served := append(servedOps(t), OpObservationSubmit, OpObservationRead, "incident-open")
	// What a right may name is tried one by one in the tests below.
	allowed := func(name, id string) bool {
		if slices.Contains([]string{OpHostQuiet, OpHostQuietEnd, OpHostQuietShow}, name) {
			return true // its ID names a host
		}
		return sessionRights[name] != nil && (id != other.ID && id != plan.ID || id == plan.ID && name == "updates")
	}
	for _, name := range served {
		for _, id := range []string{"", in.ID, other.ID, plan.ID, mine.ID, repo.ID} {
			if allowed(name, id) {
				continue
			}
			r := Request{Op: name, ID: id, Key: Secret(), Body: "It says"}
			if name == OpSessionAttach {
				r.Session = &SessionSource{Conversation: "c9", Dir: "/w", Host: "devbox", Harness: "claude"}
			}
			if out, err := s.Execute(a, r); err == nil {
				t.Errorf("the session may %s %q: %+v", name, id, out)
			}
		}
	}
	if len(sessionRights) != 36 {
		t.Errorf("it has %d rights: test and document each", len(sessionRights))
	}
	for _, name := range slices.Sorted(maps.Keys(sessionRights)) {
		if !slices.Contains(served, name) {
			t.Errorf("the rights name %s, which is no operation", name)
		}
	}
	if got := itemOf(t, s, in.ID); got.Version != before.Version || got.State != before.State {
		t.Errorf("a refused operation changed the initiative: %+v", got)
	}
	if got := call(t, s, a, Request{Op: "updates", ID: plan.ID}).Updates; len(got) != 0 {
		t.Errorf("it reads another plan's thread: %+v", got)
	}
}

func TestAnInitiativesSessionKeepsItsOwnRecords(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)

	edited := call(t, s, a, Request{Op: "edit", ID: in.ID, Version: 1, Set: []string{"body"}, Item: Item{Body: "A better brief"}}).Item
	if edited.Body != "A better brief" || edited.Attempt != a.Attempt {
		t.Errorf("its brief: %+v", edited)
	}
	for field, r := range map[string]Request{
		"title": {Set: []string{"title"}, Item: Item{Title: "Mine"}}, "host": {Set: []string{"host"}, Item: Item{Host: "mac"}},
		"both": {Set: []string{"body", "host"}, Item: Item{Body: "x", Host: "mac"}},
	} {
		r.Op, r.ID, r.Version = "edit", in.ID, edited.Version
		reject(t, s, a, r, 403)
		if field == "host" && itemOf(t, s, in.ID).Host != "" {
			t.Error("the host changed")
		}
	}
	// It may read every brief, and record, close and say.
	if got := call(t, s, a, Request{Op: OpBrief, ID: in.ID, Version: 1}).Initiative.Brief.Body; got != in.Body {
		t.Errorf("the first brief: %q", got)
	}
	for _, name := range []string{OpLoad, OpOutcomes} {
		call(t, s, a, Request{Op: name, ID: in.ID})
	}
	f := call(t, s, a, Request{Op: OpFinding, ID: in.ID, Body: "It is slow"}).Initiative.Findings[0]
	if f.Item != in.ID {
		t.Errorf("whose finding: %+v", f)
	}
	call(t, s, a, Request{Op: OpFindingClose, ID: in.ID, After: f.ID})
	call(t, s, a, Request{Op: "say", ID: in.ID, Body: "Done", Recipient: "operator"})
	call(t, s, a, Request{Op: KindStep, ID: in.ID, Body: "Reading"})
	if got := call(t, s, a, Request{Op: "updates", ID: in.ID}).Updates; len(got) < 4 {
		t.Errorf("its thread: %+v", got)
	}
	call(t, s, a, Request{Op: "pane-input", Body: "What the operator typed"})
	reject(t, s, a, Request{Op: "ask", ID: in.ID, Body: "May I?"}, 403)
}

// newPlanIn is a plan of in, by a.
func newPlanIn(t *testing.T, s Service, a Actor, in Item, idea bool) Item {
	t.Helper()
	return *call(t, s, a, Request{Op: "create", Item: Item{Kind: "plan", Repo: in.Repo, Word: "next", Title: "Next", Body: "What it does", Initiative: &InitiativeLink{ID: in.ID, Idea: idea}}}).Item
}

func TestAnInitiativesSessionChangesOnlyItsUnapprovedPlans(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, foreign := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)

	idea, plan := newPlanIn(t, s, a, in, true), newPlanIn(t, s, a, in, false)
	card := call(t, s, a, Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Word: "card", Title: "Card", Body: "Build it"}}).Item
	card = call(t, s, a, Request{Op: "edit", ID: card.ID, Version: card.Version, Set: []string{"body"}, Item: Item{Body: "Build it well"}}).Item
	if card.Body != "Build it well" {
		t.Errorf("the card: %+v", card)
	}
	link := func(id string, l InitiativeLink, fields ...string) Request {
		r := linking(id, l, fields...)
		r.Version = itemOf(t, s, id).Version
		return r
	}
	call(t, s, a, link(plan.ID, InitiativeLink{Order: 1}, fieldOrder))
	if got := orderOf(t, s, in.ID); got != inOrder(plan, idea) {
		t.Errorf("the order is %s", got)
	}
	if got := len(call(t, s, a, Request{Op: "plan-view", ID: plan.ID}).Items); got != 3 {
		t.Errorf("its plan's view has %d items", got)
	}

	refuse := func(what string, r Request) {
		t.Helper()
		t.Log(what)
		reject(t, s, a, r, 403)
	}
	refuse("move a plan out", link(plan.ID, InitiativeLink{}, fieldInitiative))
	refuse("move a plan to another", link(plan.ID, InitiativeLink{ID: other.ID}, fieldInitiative))
	refuse("take a plan in", link(foreign.ID, InitiativeLink{ID: in.ID}, fieldInitiative))
	refuse("move a card", Request{Op: "edit", ID: card.ID, Version: card.Version, Set: []string{"plan"}, Item: Item{Plan: foreign.ID}})
	refuse("a plan of no initiative", Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Loose", Body: "x"}})
	refuse("a plan of another", Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Loose", Body: "x", Initiative: &InitiativeLink{ID: other.ID}}})
	refuse("a card elsewhere", Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: foreign.ID, Title: "Card", Body: "x"}})
	refuse("an initiative", Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: repo.ID, Title: "Mine"}})
	refuse("an API key", Request{Op: "edit", ID: card.ID, Version: card.Version, Set: []string{"api_key_name"}, Item: Item{APIKeyName: "k"}})
	refuse("an API key, unnamed", Request{Op: "edit", ID: card.ID, Version: card.Version, Item: Item{Title: "Card", APIKeyName: "k"}})
	refuse("no API key", Request{Op: "edit", ID: card.ID, Version: card.Version, Set: []string{"api_key_name"}})
	refuse("a pin", Request{Op: "edit", ID: card.ID, Version: card.Version, Set: []string{"harness"}, Item: Item{Harness: "claude"}, PinReason: "I like it"})
	refuse("a priority", Request{Op: "edit", ID: card.ID, Version: card.Version, Set: []string{}, Item: Item{Priority: "P0"}})
	refuse("drop elsewhere", Request{Op: "drop", IDs: []string{idea.ID, foreign.ID}})
	refuse("approve", Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	refuse("delete", Request{Op: "delete", ID: plan.ID})

	asked := call(t, s, op, Request{Op: "ask", ID: idea.ID, Body: "Is it worth it?"}).Updates[0]
	call(t, s, a, Request{Op: "drop", ID: idea.ID})
	if got := call(t, s, op, Request{Op: "updates", ID: idea.ID}).Updates; !slices.ContainsFunc(got, func(u Update) bool {
		return u.ReplyTo == asked.ID && strings.Contains(u.Body, "the session of "+in.ID+" dropped the plan")
	}) {
		t.Errorf("who dropped it: %+v", got)
	}
	if got := itemOf(t, s, idea.ID); got.State != StateCancelled || got.Dropped.By != a.Name {
		t.Errorf("the dropped idea: %+v", got)
	}
	refuse("reopen", Request{Op: "reopen", ID: idea.ID})

	approve(t, s, itemOf(t, s, plan.ID))
	for what, r := range map[string]Request{
		"edit": {Op: "edit", Set: []string{"body"}, Item: Item{Body: "x"}}, "drop": {Op: "drop"},
		"card": {Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Card", Body: "x"}},
	} {
		if r.Op != "create" {
			r.ID, r.Version = plan.ID, itemOf(t, s, plan.ID).Version
		}
		refuse(what+" an approved plan", r)
	}
	refuse("drop a card of one", Request{Op: "drop", ID: card.ID})
}

// The session records how a plan of its initiative ended, and changes nothing
// else of it.
func TestAnInitiativesSessionRecordsHowItsPlansEnded(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, foreign := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	plan, theirs := newPlanIn(t, s, op, in, false), newPlanIn(t, s, op, other, false)
	outcome := InitiativeLink{Result: "Twice as fast", Lesson: "Measure first"}
	record := func(id string) Request {
		r := linking(id, outcome, fieldResult, fieldLesson)
		r.Version = itemOf(t, s, id).Version
		return r
	}
	approve(t, s, plan)
	reject(t, s, a, record(plan.ID), 409) // it has not ended
	for _, p := range []Item{plan, theirs, foreign} {
		call(t, s, op, Request{Op: "drop", ID: p.ID, Body: "Done another way"})
	}
	for _, id := range []string{theirs.ID, foreign.ID} {
		reject(t, s, a, record(id), 403)
	}
	for what, change := range map[string]func(r *Request){
		"the body":          func(r *Request) { r.Set, r.Item.Body = append(r.Set, "body"), "x" },
		"its order":         func(r *Request) { r.Set, r.Item.Initiative.Order = append(r.Set, fieldOrder), 1 },
		"its initiative":    func(r *Request) { r.Set, r.Item.Initiative.ID = append(r.Set, fieldInitiative), other.ID },
		"an unnamed field":  func(r *Request) { r.Item.APIKeyName = "k" },
		"no field by name":  func(r *Request) { r.Set = nil },
		"a harness, pinned": func(r *Request) { r.PinReason = "I like it" },
	} {
		r := record(plan.ID)
		change(&r)
		t.Log(what)
		reject(t, s, a, r, 403)
	}
	if got := call(t, s, a, record(plan.ID)).Item.Initiative; got.Result != outcome.Result || got.Lesson != outcome.Lesson {
		t.Errorf("how it ended: %+v", got)
	}
}

// The session stops its approved plans, and runs only one it stopped, which
// then waits on what it waited on before.
func TestAnInitiativesSessionResumesOnlyThePlanItStopped(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, foreign := repoPlan(t, s)
	approve(t, s, foreign)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	plan := newPlanIn(t, s, a, in, false)
	approve(t, s, plan)
	run, stop := Request{Op: "run", ID: plan.ID}, Request{Op: "stop", ID: plan.ID, Body: "The approach is wrong"}

	reject(t, s, a, run, 403) // the operator has not run it
	reject(t, s, a, stop, 409)
	runPlan(t, s, plan.ID)
	reject(t, s, a, Request{Op: "stop", ID: plan.ID}, 400) // it says why
	reject(t, s, a, Request{Op: "stop", ID: foreign.ID, Body: "x"}, 403)
	call(t, s, a, stop)
	told := func() (n int) {
		for _, u := range call(t, s, op, Request{Op: "updates", ID: plan.ID}).Updates {
			if u.Recipient == "operator" && strings.Contains(u.Body, "The approach is wrong") {
				n++
			}
		}
		return n
	}
	if got := itemOf(t, s, plan.ID); got.Coordinating || got.SessionStop == nil || told() != 1 {
		t.Errorf("stopped: %+v, told %d times", got, told())
	}
	reject(t, s, a, Request{Op: "run", ID: plan.ID, Item: Item{After: []string{foreign.ID}}}, 403)
	call(t, s, a, run)
	if got := itemOf(t, s, plan.ID); !got.Coordinating || got.SessionStop != nil {
		t.Errorf("running again: %+v", got)
	}

	call(t, s, a, stop)
	call(t, s, op, Request{Op: "stop", ID: plan.ID}) // the operator's word is the last
	reject(t, s, a, run, 403)
	reject(t, s, a, stop, 409)

	runPlan(t, s, plan.ID, foreign.ID)
	call(t, s, a, stop)
	if got := itemOf(t, s, plan.ID); len(got.After) != 0 {
		t.Errorf("a stopped plan waits on %v", got.After)
	}
	call(t, s, a, run)
	if got := itemOf(t, s, plan.ID); got.Coordinating || !slices.Equal(got.After, []string{foreign.ID}) {
		t.Errorf("a plan that waited runs at once: %+v", got)
	}
}

// A plan the session stopped is the operator's to start once they dropped or
// approved it again, whatever they did in between.
func TestADropEndsTheSessionsRightToRunAPlan(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	plan := newPlanIn(t, s, a, in, false)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	call(t, s, a, Request{Op: "stop", ID: plan.ID, Body: "Wait"})
	call(t, s, op, Request{Op: "drop", ID: plan.ID})
	call(t, s, op, Request{Op: "reopen", ID: plan.ID})
	if got := itemOf(t, s, plan.ID); got.SessionStop != nil {
		t.Errorf("reopened: %+v", got.SessionStop)
	}
	reject(t, s, a, Request{Op: "run", ID: plan.ID}, 403)

	// A drop called off while it waited for a launch counts as well.
	task := newTask(t, s, repo.ID, plan.ID)
	runPlan(t, s, plan.ID)
	dispatch(t, s, task)
	call(t, s, a, Request{Op: "stop", ID: plan.ID, Body: "Wait"})
	call(t, s, op, Request{Op: "drop", ID: plan.ID})
	if got := itemOf(t, s, plan.ID); got.Dropped == nil || !got.Dropped.Pending {
		t.Errorf("the drop does not wait: %+v", got)
	}
	call(t, s, op, Request{Op: "reopen", ID: plan.ID})
	reject(t, s, a, Request{Op: "run", ID: plan.ID}, 403)
}

// ask is refused to the session, and no other operation carries a question or
// a recipient in its place.
func TestTheSessionAsksThroughNoOtherOperation(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	draft, running := newPlanIn(t, s, a, in, false), newPlanIn(t, s, a, in, false)
	approve(t, s, running)
	runPlan(t, s, running.ID)
	for what, r := range map[string]Request{
		"create": {Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Word: "x", Title: "X", Body: "x", Initiative: &InitiativeLink{ID: in.ID}}},
		"edit":   {Op: "edit", ID: draft.ID, Version: draft.Version, Set: []string{"body"}, Item: Item{Body: "May I?"}},
		"drop":   {Op: "drop", ID: draft.ID, Body: "x"}, "stop": {Op: "stop", ID: running.ID, Body: "May I?"}, "run": {Op: "run", ID: running.ID},
		"finding": {Op: OpFinding, ID: in.ID, Body: "x"}, "step": {Op: KindStep, ID: in.ID, Body: "x"},
	} {
		t.Log(what)
		for _, field := range []func(*Request){func(r *Request) { r.Recipient = "operator" }, func(r *Request) { r.RequiresReply = true },
			func(r *Request) { r.ReplyTo = 1 }, func(r *Request) { r.Parts = Parts{Lead: "x"} }} {
			q := r
			field(&q)
			reject(t, s, a, q, 403)
		}
	}
	if got := call(t, s, op, Request{Op: "inbox"}).Updates; len(got) != 0 {
		t.Errorf("the inbox: %+v", got)
	}
}

func TestCreationTakesNoFieldOfTheServers(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	card := Item{Kind: "plan", Repo: repo.ID, Word: "x", Title: "X", Body: "x", Initiative: &InitiativeLink{ID: in.ID}}
	for what, set := range map[string]func(*Item){
		"stopped at": func(i *Item) { i.StoppedAt = s.now() }, "PR": func(i *Item) { i.PR = "https://example.test/1" },
		"slug": func(i *Item) { i.Slug = "o/r" }, "remote": func(i *Item) { i.Remote = "x" },
	} {
		i := card
		set(&i)
		t.Log(what)
		reject(t, s, a, Request{Op: "create", Item: i}, 403)
		reject(t, s, op, Request{Op: "create", Item: i}, 400)
	}
	for what, set := range map[string]func(*Item){
		"priority": func(i *Item) { i.Priority = "P0" }, "harness": func(i *Item) { i.Harness = "claude" }, "key": func(i *Item) { i.APIKeyName = "k" },
		"delivery": func(i *Item) { i.Delivery = "plan" }, "gates": func(i *Item) { i.Gates = &GateContract{} }, "one-shot": func(i *Item) { i.OneShot = true },
	} {
		i := card
		set(&i)
		t.Log(what)
		reject(t, s, a, Request{Op: "create", Item: i}, 403)
	}
}

// The sessions of the initiative's plans see it, but not its session: that
// may name the operator's own conversation.
func TestAPlansSessionDoesNotSeeTheInitiativesSession(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	call(t, s, op, linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative))
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, itemOf(t, s, plan.ID))
	runPlan(t, s, plan.ID)
	worker, _ := dispatch(t, s, task)
	own, _ := openSession(t, s, in)
	planning := startPlanning(t, s, own, in, newIdea(t, s, in, "Sibling"))
	if err := s.PlanningAddress(planning.Attempt, "https://apps.example/private"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []Actor{op, own, planning, worker} {
		visible := a != worker
		v := show(t, s, a, in.ID)
		if (len(v.Planning) == 1) != visible {
			t.Fatalf("planning view for %s: %+v", a.Name, v.Planning)
		}
		updates := call(t, s, a, Request{Op: "updates", ID: in.ID}).Updates
		if slices.ContainsFunc(updates, func(u Update) bool { return strings.Contains(u.Body, "https://apps.example/private") }) != visible {
			t.Errorf("planning notice visibility for %s", a.Name)
		}
	}
	if show(t, s, worker, in.ID).Kept != nil {
		t.Error("a task's session sees the initiative's")
	}
	if show(t, s, own, in.ID).Kept == nil || show(t, s, op, in.ID).Kept == nil {
		t.Error("the session is not shown to itself or the operator")
	}
}

// Files and measurements are its own initiative's: it manages those, but only
// the operator restores a hidden file.
func TestAnInitiativesSessionKeepsItsFilesAndMeasurements(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	call(t, s, op, putFileRequest(other.ID, "theirs", []byte("x")))
	call(t, s, op, Request{Op: OpMeasureAdd, ID: other.ID, Measure: &Measurement{Name: "wall", Value: "9", Unit: "s"}})
	rights := func(id string) []Request {
		file, wall := &InitiativeFileRequest{Name: "theirs"}, &Measurement{Name: "wall", Value: "9", Unit: "s"}
		return []Request{putFileRequest(id, "theirs", []byte("y")), {Op: OpFileGet, ID: id, File: file}, {Op: OpFileList, ID: id},
			{Op: OpMeasureAdd, ID: id, Measure: wall}, {Op: OpMeasureTarget, ID: id, Measure: wall}, {Op: OpMeasureList, ID: id}, {Op: OpFileRemove, ID: id, File: file}}
	}
	for _, r := range rights(in.ID) {
		call(t, s, a, r)
	}
	for _, r := range rights(other.ID) {
		reject(t, s, a, r, 403)
	}
	reject(t, s, a, Request{Op: OpFileRestore, ID: in.ID, File: &InitiativeFileRequest{Name: "theirs"}}, 403)
	if v := show(t, s, a, in.ID); v.FileBytes != 1 || len(v.Measures) != 1 || v.Kept == nil {
		t.Errorf("it is shown %+v", v)
	}
	if v := show(t, s, op, other.ID); v.FileBytes != 1 || len(call(t, s, op, Request{Op: OpFileList, ID: other.ID}).Files) != 1 {
		t.Errorf("the other's records changed: %+v", v)
	}
}
