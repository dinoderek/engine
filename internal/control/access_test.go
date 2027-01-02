package control

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

// accessWorld holds the four kinds of session at work in one repository, and
// work that stands to them in every way.
type accessWorld struct {
	s                                    Service
	in, other, far                       Item // initiatives; far is of another repository
	plan, sibling, cross, alone, farPlan Item
	own, next, near, strange, single     Item // a task of each: two of plan, then sibling, cross and alone
	farTask                              Item
	idea                                 Item
	main, planning, planner, executor    Actor
	findings                             map[string]int // by initiative
}

func newAccessWorld(t *testing.T) *accessWorld {
	t.Helper()
	w := &accessWorld{s: service(t)}
	repo, plan := repoPlan(t, w.s)
	w.in, w.other = newInitiative(t, w.s, repo.ID), newInitiative(t, w.s, repo.ID)
	w.own, w.next = newTask(t, w.s, repo.ID, plan.ID), newTask(t, w.s, repo.ID, plan.ID)
	w.plan = approve(t, w.s, plan)
	link(t, w.s, plan.ID, InitiativeLink{ID: w.in.ID}, fieldInitiative)
	grown := func(title, initiative string) (Item, Item) {
		p := approvedPlan(t, w.s, repo.ID, title)
		if initiative != "" {
			link(t, w.s, p.ID, InitiativeLink{ID: initiative}, fieldInitiative)
		}
		return p, newTask(t, w.s, repo.ID, p.ID)
	}
	w.sibling, w.near = grown("Sibling", w.in.ID)
	w.cross, w.strange = grown("Cross", w.other.ID)
	w.alone, w.single = grown("Alone", "")
	repo2, plan2 := repoPlan2(t, w.s)
	w.far = newInitiative(t, w.s, repo2)
	w.farTask = newTask(t, w.s, repo2, plan2)
	w.farPlan = itemOf(t, w.s, plan2)

	w.idea = newIdea(t, w.s, w.in, "Later")
	w.main, _ = openSession(t, w.s, w.in)
	w.planning = startPlanning(t, w.s, w.main, w.in, w.idea)
	bare := approvedPlan(t, w.s, repo.ID, "To plan")
	link(t, w.s, bare.ID, InitiativeLink{ID: w.in.ID}, fieldInitiative)
	w.planner, _ = dispatch(t, w.s, bare)
	w.own, w.executor = working(t, w.s, w.own)
	return w
}

func (w *accessWorld) sessions() map[string]Actor {
	return map[string]Actor{"initiative": w.main, "planning": w.planning, "planner": w.planner, "executor": w.executor}
}

// refusedWith is the HTTP status r is refused with, or 0.
func refusedWith(t *testing.T, s Service, a Actor, r Request) int {
	t.Helper()
	if r.Key == "" {
		r.Key = Secret()
	}
	_, err := s.Execute(a, r)
	var p *Problem
	if err != nil && !errors.As(err, &p) {
		t.Fatalf("%s: %v", r.Op, err)
	}
	if p == nil {
		return 0
	}
	return p.Status
}

// everyOperation is what apply serves and what Execute answers by itself.
func everyOperation(t *testing.T) []string {
	t.Helper()
	return slices.Concat(servedOps(t), []string{OpObservationSubmit, OpObservationRead}, IncidentOps)
}

func TestEveryOperationHasOneAccessClass(t *testing.T) {
	t.Parallel()
	served := everyOperation(t)
	seen := map[string]access{}
	for class, ops := range accessOps {
		for _, name := range ops {
			if was, twice := seen[name]; twice {
				t.Errorf("%s is %s and %s", name, was, class)
			}
			seen[name] = class
			if !slices.Contains(served, name) {
				t.Errorf("%s is classified and is no operation", name)
			}
		}
	}
	for _, name := range served {
		if seen[name] == "" {
			t.Errorf("%s has no access class: add it to accessOps", name)
		}
	}
	for _, name := range accessOps[accessRead] {
		if !slices.Contains(readOps, name) {
			t.Errorf("%s is a shared read and changes records", name)
		}
		if sessionRights[name] != nil {
			t.Errorf("%s is a shared read and has a check of its own", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sessionRights)) {
		if class := seen[name]; class == accessPrivileged {
			t.Errorf("an initiative's session has a right to %s, which is %s", name, class)
		}
	}
}

// What is classified as privileged is refused to every kind of session, on its
// own work too.
func TestAPrivilegedOperationIsRefusedToEverySession(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for kind, a := range w.sessions() {
		for _, name := range accessOps[accessPrivileged] {
			for _, id := range []string{"", w.own.ID, w.plan.ID, w.in.ID} {
				if got := refusedWith(t, w.s, a, Request{Op: name, ID: id, Body: "It says"}); got != 403 && got != 400 {
					t.Errorf("%s of %q by the %s session: HTTP %d", name, id, kind, got)
				}
			}
			if got := refusedWith(t, w.s, a, Request{Op: name}); got != 403 {
				t.Errorf("%s by the %s session: HTTP %d, want 403", name, kind, got)
			}
		}
	}
}

// Directing another's work grants nothing of its execution, and deletes none.
func TestSharedWorkGrantsNoExecution(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	before := map[string]Item{}
	targets := []Item{w.near, w.strange, w.single, w.cross, w.alone}
	for _, it := range targets {
		before[it.ID] = itemOf(t, w.s, it.ID)
	}
	changes := func(kind string, a Actor, id string) {
		v := before[id].Version
		for _, r := range []Request{
			{Op: "delete", Version: v}, {Op: "state", Version: v, State: "running"}, {Op: "state", Version: v, State: "failed"}, {Op: "state", Version: v, State: "todo"},
			{Op: "ask", Body: "May I?"}, {Op: KindStep, Body: "x"}, {Op: OpTaskFinish, Version: v, Item: Item{Result: "Done"}}, {Op: "checkpoint"},
			{Op: "merge-request", Version: v}, {Op: "integrate-request", Version: v}, submitted(id, 1, reviewHead, "x"), {Op: "cleaned", Version: v},
		} {
			r.ID = id
			if got := refusedWith(t, w.s, a, r); got == 0 {
				t.Errorf("the %s session may %s %s", kind, r.Op, id)
			}
		}
	}
	for kind, a := range w.sessions() {
		for _, it := range targets {
			changes(kind, a, it.ID)
		}
	}
	for id, was := range before {
		if now := itemOf(t, w.s, id); now.Version != was.Version || now.State != was.State || now.Title != was.Title {
			t.Errorf("%s changed: %+v", id, now)
		}
	}
}

// Every session reads the ordinary work of its repository, by ID and by name,
// and nothing of another repository's.
func TestEverySessionReadsItsRepositoryAndNoOther(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	call(t, w.s, op, putFileRequest(w.other.ID, "raw", []byte("x")))
	call(t, w.s, op, putFileRequest(w.far.ID, "raw", []byte("x")))
	w.findings = map[string]int{}
	for _, id := range []string{w.other.ID, w.far.ID} {
		w.findings[id] = call(t, w.s, op, Request{Op: OpFinding, ID: id, Body: "It is slow"}).Initiative.Findings[0].ID
	}
	drainKnowledge(t, w.s.Store)
	for _, id := range []string{w.far.ID, w.farPlan.ID, w.farTask.ID} {
		call(t, w.s, op, Request{Op: "say", ID: id, Body: "Far away"})
	}
	perTask := []string{"get", "updates", "attempts", "reviews", "timeline", OpChangePreview}
	perPlan := []string{"get", "list", "updates", "attempts", "plan-view", "unattended-show", OpChangePreview}
	perInitiative := []string{"get", "updates", OpInitiative, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpFileSuperseded, OpMeasureList, OpSearch, OpFindingGet}
	for kind, a := range w.sessions() {
		for _, it := range []Item{w.next, w.near, w.strange, w.single} {
			w.reads(t, kind, it, perTask, true)
		}
		for _, it := range []Item{w.plan, w.sibling, w.cross, w.alone} {
			w.reads(t, kind, it, perPlan, true)
		}
		w.reads(t, kind, w.other, perInitiative, true)
		w.reads(t, kind, w.farTask, perTask, false)
		w.reads(t, kind, w.farPlan, perPlan, false)
		w.reads(t, kind, w.far, perInitiative, false)
		for _, name := range []string{"merge-queue", "timeline-floor"} {
			if got := refusedWith(t, w.s, a, Request{Op: name, ID: w.farPlan.Repo}); got != 403 {
				t.Errorf("%s of another repository by the %s session: HTTP %d", name, kind, got)
			}
		}
	}
}

// reads has the session of that kind run each of ops on it by its ID and its
// name, and wants an answer or, without may, none.
func (w *accessWorld) reads(t *testing.T, kind string, it Item, ops []string, may bool) {
	t.Helper()
	a := w.sessions()[kind]
	for _, name := range ops {
		for _, id := range []string{it.ID, strings.ToUpper(it.ID), itemOf(t, w.s, it.ID).Name} {
			r := Request{Op: name, ID: id, Key: Secret()}
			switch name {
			case OpChangePreview:
				r.State = "drop"
			case OpFileGet:
				r.File = &InitiativeFileRequest{Name: "raw"}
			case OpSearch:
				r.Search = &SearchRequest{Query: "slow"}
			case OpFindingGet:
				r.After = w.findings[it.ID]
			}
			got := refusedWith(t, w.s, a, r)
			ok := got == 403 || got == 404 // as one there is not
			if may {
				ok = got == 0
			} else if name == "updates" && got == 0 { // a feed is filtered, not refused
				ok = len(call(t, w.s, a, r).Updates) == 0
			}
			if !ok {
				t.Errorf("%s of %s by the %s session: HTTP %d, may it: %v", name, id, kind, got, may)
			}
		}
	}
}

// What a read returns beside its item is held to the same bound: lists, feeds
// and sums hold the session's repository, and the operator's hold all.
func TestAListOrASumHoldsTheSessionsRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	dispatch(t, w.s, approve(t, w.s, w.farPlan))
	call(t, w.s, op, Request{Op: "say", ID: w.farTask.ID, Body: "Far away"})
	call(t, w.s, op, Request{Op: "say", ID: w.strange.ID, Body: "Nearby"})
	far := []string{w.farPlan.ID, w.farPlan.Repo, w.farTask.ID, w.far.ID}
	listed := func(a Actor) (ids []string) {
		for _, state := range []string{"", "task", "plan", "repo", KindInitiative} {
			ids = append(ids, idsOf(call(t, w.s, a, Request{Op: "list", State: state}).Items)...)
		}
		for _, at := range call(t, w.s, a, Request{Op: "attempts"}).Attempts {
			ids = append(ids, at.Item)
		}
		for _, u := range call(t, w.s, a, Request{Op: "updates"}).Updates {
			ids = append(ids, u.Item)
		}
		return ids
	}
	for _, a := range []Actor{op, {Name: "coordinator", Role: "coordinator"}} {
		if got := listed(a); !slices.Contains(got, w.farTask.ID) || !slices.Contains(got, w.farPlan.ID) || !slices.Contains(got, w.far.ID) || !slices.Contains(got, w.single.ID) {
			t.Errorf("%s's lists lack some work: %v", a.Name, got)
		}
	}
	for kind, a := range w.sessions() {
		got := listed(a)
		for _, id := range far {
			if slices.Contains(got, id) {
				t.Errorf("the %s session is listed %s of another repository", kind, id)
			}
		}
		for _, it := range []Item{w.near, w.strange, w.single, w.cross, w.alone, w.other} {
			if !slices.Contains(got, it.ID) {
				t.Errorf("the %s session is not listed %s", kind, it.ID)
			}
		}
	}
}

// Nor does a wait of another repository's on a plan's delivery name that work.
func TestAWaitOfAnotherRepositoryShowsOnlyItsID(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	_, elsewhere := repoPlan2(t, s)
	plan := newPlan(t, s, repo.ID, "")
	task := taskAfter(t, s, repo.ID, plan.ID)
	taskAfter(t, s, repo.ID, plan.ID, task.ID)
	plan = approve(t, s, plan)
	call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"})
	runPlan(t, s, plan.ID)
	_, a := working(t, s, task)
	approve(t, s, itemOf(t, s, elsewhere))
	runPlan(t, s, elsewhere, plan.ID)
	name := itemOf(t, s, elsewhere).Name
	for _, r := range []Request{{Op: "get", ID: plan.ID}, {Op: "list", State: "plan"}, {Op: "plan-view", ID: plan.ID}} {
		if got := Encode(call(t, s, a, r)); !strings.Contains(got, `"item_name":"`+elsewhere+`"`) || strings.Contains(got, name) {
			t.Errorf("a session's %s: %s", r.Op, got)
		}
		if got := Encode(call(t, s, op, r)); !strings.Contains(got, `"item_name":"`+name+`"`) {
			t.Errorf("the operator's %s: %s", r.Op, got)
		}
	}
}

// Metrics and exports sum up and page through the session's repository alone,
// also when a filter names another's work.
func TestMetricsAndExportsHoldTheSessionsRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	approve(t, w.s, w.farPlan)
	for _, it := range []Item{w.strange, w.farTask} {
		it, by := working(t, w.s, it)
		call(t, w.s, by, submitted(it.ID, 1, reviewHead, fenced(VerdictApproved, "[]")))
	}
	of := func(a Actor, name string, f *ReviewFilter) (tasks []string) {
		out := call(t, w.s, a, Request{Op: name, Filter: f})
		if out.Metrics != nil {
			return make([]string, out.Metrics.Tasks)
		}
		for _, r := range out.Export.Reviews {
			tasks = append(tasks, r.Task)
		}
		for _, e := range out.Export.Events {
			tasks = append(tasks, e.Task)
		}
		slices.Sort(tasks)
		return slices.Compact(tasks)
	}
	for _, name := range []string{"review-metrics", "review-export", "timeline-export"} {
		if got := of(op, name, nil); len(got) != 2 {
			t.Errorf("the operator's %s holds %q", name, got)
		}
		for kind, a := range w.sessions() {
			if got := of(a, name, nil); len(got) != 1 || slices.Contains(got, w.farTask.ID) {
				t.Errorf("the %s session's %s holds %q", kind, name, got)
			}
			for _, f := range []ReviewFilter{{Task: w.farTask.ID}, {Plan: w.farPlan.ID}, {Repo: w.farPlan.Repo}} {
				if len(of(op, name, &f)) != 1 || len(of(a, name, &f)) != 0 {
					t.Errorf("the %s session's %s of %+v holds %q", kind, name, f, of(a, name, &f))
				}
			}
		}
	}
}

// A wait on another repository's work names it to a session by its ID alone.
func TestAWaitOnAnotherRepositoryShowsOnlyItsID(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	approve(t, w.s, w.farPlan)
	call(t, w.s, op, Request{Op: "run", ID: w.alone.ID, Item: Item{After: []string{w.farPlan.ID, w.cross.ID}}})
	name := itemOf(t, w.s, w.farPlan.ID).Name
	for kind, a := range w.sessions() {
		waits := *call(t, w.s, a, Request{Op: "get", ID: w.alone.ID}).Item
		if !slices.Equal(waits.AfterNames, []string{w.farPlan.ID, itemOf(t, w.s, w.cross.ID).Name}) || strings.Contains(Encode(waits), name) {
			t.Errorf("the %s session reads the wait %v", kind, waits.AfterNames)
		}
	}
	// So does its initiative's view, which says what a plan waits for.
	link(t, w.s, w.alone.ID, InitiativeLink{ID: w.other.ID}, fieldInitiative)
	if view := Encode(show(t, w.s, w.executor, w.other.ID)); !strings.Contains(view, "waiting on "+w.farPlan.ID+" of another repository") || strings.Contains(view, name) {
		t.Errorf("the initiative's view: %s", view)
	}
	if view := Encode(show(t, w.s, op, w.other.ID)); !strings.Contains(view, name) {
		t.Errorf("the operator's view: %s", view)
	}
	if waits := itemOf(t, w.s, w.alone.ID); !slices.Contains(waits.AfterNames, name) {
		t.Errorf("the operator reads the wait %v", waits.AfterNames)
	}
}

// A credential reads and changes nothing once its attempt has ended.
func TestAStaleCredentialReadsNothing(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	call(t, w.s, w.executor, Request{Op: "get", ID: w.strange.ID})
	call(t, w.s, op, Request{Op: "task-stop", ID: w.own.ID})
	for _, r := range []Request{{Op: "get", ID: w.own.ID}, {Op: "get", ID: w.strange.ID}, {Op: "list"}, {Op: "updates"}, {Op: "say", ID: w.own.ID, Body: "x"}} {
		if got := refusedWith(t, w.s, w.executor, r); got != 403 {
			t.Errorf("%s with an ended attempt's credential: HTTP %d", r.Op, got)
		}
	}
}

// What the server tells the operator of a conversation of theirs stays theirs
// and that session's, wherever the initiative is read.
func TestNoSessionReadsAnothersPrivateNotices(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	const secret = "https://apps.example/private"
	storeWrite(t, w.s, func(tx *Tx) {
		put := func(u Update) {
			u.ID, u.Author, u.At = tx.NewestUpdate()+1, "coordinator", w.s.now()
			tx.PutUpdate(u)
		}
		for _, kind := range []string{NoticeSession, NoticeCleanup} {
			for _, in := range []string{w.in.ID, w.other.ID} {
				put(Update{Item: in, Kind: "comment", Recipient: "operator", Notice: kind, Body: secret})
			}
		}
		put(Update{Item: w.other.ID, Kind: kindRound, Body: "Ready" + roundDocument + secret})
	})
	// What the operator types in a conversation, the main one or a planning one.
	theirs, _ := openSession(t, w.s, w.other)
	planning := startPlanning(t, w.s, theirs, w.other, newIdea(t, w.s, w.other, "Theirs"))
	for _, a := range []Actor{theirs, planning} {
		call(t, w.s, a, Request{Op: "pane-input", Body: "Look at " + secret})
	}
	call(t, w.s, op, Request{Op: "say", Body: "On no item: " + secret, Recipient: "operator"})
	holds := func(a Actor, r Request) int { return strings.Count(Encode(call(t, w.s, a, r)), secret) }
	for kind, a := range w.sessions() {
		want := 0
		if a == w.main || a == w.planning {
			want = 2 // its own initiative's
		}
		for _, r := range []Request{{Op: "updates"}, {Op: "updates", ID: w.in.ID}} {
			if got := holds(a, r); got != want {
				t.Errorf("the %s session reads %d private texts in %+v, want %d", kind, got, r.ID, want)
			}
		}
		for _, r := range []Request{{Op: "updates", ID: w.other.ID}, {Op: OpInitiative, ID: w.other.ID}, {Op: OpLoad, ID: w.other.ID}} {
			if got := holds(a, r); got != 0 {
				t.Errorf("the %s session reads %d private texts of another initiative by %s", kind, got, r.Op)
			}
		}
		reject(t, w.s, a, Request{Op: "inbox"}, 403)
	}
	if got := holds(op, Request{Op: "updates"}); got != 8 {
		t.Errorf("the operator reads %d private texts", got)
	}
	if holds(theirs, Request{Op: "updates", ID: w.other.ID}) != 5 || holds(op, Request{Op: OpInitiative, ID: w.other.ID}) == 0 {
		t.Error("the operator's text is withheld from its own session or the operator")
	}
}

// What engine left on a host is told of only in the group whose work it is.
func TestANoticeOfWhatIsLeftOnAHostStaysInItsGroup(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	at := map[string][]Actor{
		w.plan.Repo:  nil,
		w.next.ID:    {w.main, w.planning, w.planner, w.executor},
		w.sibling.ID: {w.main, w.planning, w.planner, w.executor},
		w.strange.ID: nil,
		w.single.ID:  nil,
	}
	for id, readers := range at {
		notice := Request{ID: id, Recipient: "operator"}
		storeWrite(t, w.s, func(tx *Tx) {
			tx.AppendMessage(coordinatorActor, notice, "say", NoticeOf(NoticeCleanup, "Something is left.", "/home/someone/left", ""), w.s.now())
		})
		for kind, a := range w.sessions() {
			got := strings.Contains(Encode(call(t, w.s, a, Request{Op: "updates", ID: id})), "/home/someone/left")
			if want := slices.Contains(readers, a); got != want {
				t.Errorf("the %s session reads what is left of %s: %v, want %v", kind, id, got, want)
			}
		}
	}
}

// Nor is another initiative's session, its round or its planning shown.
func TestNoSessionSeesAnothersConversations(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	theirs, _ := openSession(t, w.s, w.other)
	for kind, a := range w.sessions() {
		if v := show(t, w.s, a, w.other.ID); v.Session != nil || v.Kept != nil || v.Round != nil || len(v.Planning) != 0 {
			t.Errorf("the %s session sees another initiative's: %+v", kind, v)
		}
	}
	if show(t, w.s, theirs, w.other.ID).Kept == nil || show(t, w.s, theirs, w.in.ID).Kept != nil {
		t.Error("an initiative's session does not see itself, or sees another")
	}
}
