package control

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// linking is the edit that sets fields of plan's link to l's.
func linking(plan string, l InitiativeLink, fields ...string) Request {
	return Request{Op: "edit", ID: plan, Set: fields, Item: Item{Initiative: &l}}
}

func link(t *testing.T, s Service, plan string, l InitiativeLink, fields ...string) Item {
	t.Helper()
	return *call(t, s, op, linking(plan, l, fields...)).Item
}

// newIdea is a new idea of in, last in its order.
func newIdea(t *testing.T, s Service, in Item, title string) Item {
	t.Helper()
	return *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: in.Repo, Title: title, Initiative: &InitiativeLink{ID: in.ID, Idea: true}}}).Item
}

func show(t *testing.T, s Service, a Actor, id string) InitiativeView {
	t.Helper()
	return *call(t, s, a, Request{Op: OpInitiative, ID: id}).Initiative
}

// orderOf is in's plans as show lists them, "p3 p4", checking their numbers.
func orderOf(t *testing.T, s Service, in string) string {
	t.Helper()
	var ids []string
	for i, p := range show(t, s, op, in).Plans {
		if p.Order != i+1 {
			t.Errorf("%s has order %d in place %d", p.ID, p.Order, i+1)
		}
		ids = append(ids, p.ID)
	}
	return strings.Join(ids, " ")
}

func inOrder(plans ...Item) string { return strings.Join(idsOf(plans), " ") }

func TestAnInitiativesBriefIsLimitedAndItsEarlierVersionsStay(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	if !strings.HasPrefix(in.ID, "n") || in.State != InitiativeOpen || in.Name != "demo-goal-"+in.ID {
		t.Fatalf("created %+v", in)
	}
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }
	replace := func(version int, body string) Request {
		return Request{Op: "edit", ID: "demo-goal-" + in.ID, Version: version, Set: []string{"body"}, Item: Item{Body: body}}
	}
	reject(t, s, op, replace(1, words(1001)), 400)
	reject(t, s, op, replace(0, "No version"), 409)
	call(t, s, op, replace(1, words(1000)))
	reject(t, s, op, replace(1, "From a stale read"), 409)
	call(t, s, op, Request{Op: "edit", ID: in.ID, Set: []string{"title"}, Item: Item{Title: "A new title"}})
	call(t, s, op, replace(3, "The third"))
	for version, want := range map[int]string{0: "The third", 1: "The goal", 2: words(1000), 3: words(1000), 4: "The third"} {
		got := call(t, s, op, Request{Op: OpBrief, ID: in.ID, Version: version}).Initiative
		if got.Brief.Body != want || len(got.Briefs) != 3 || got.Briefs[0].Body != "" || got.Briefs[1].Words != 1000 {
			t.Errorf("the brief at version %d: %+v of %+v", version, got.Brief, got.Briefs)
		}
	}
	reject(t, s, op, Request{Op: OpBrief, ID: in.ID, Version: 5}, 400)
	if got := show(t, s, op, in.ID); got.Item.Title != "A new title" || got.Item.Body != "The third" || got.Item.Version != 4 {
		t.Errorf("show after the edits: %+v", got.Item)
	}
	bare := call(t, s, op, Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: repo.ID, Title: "No brief yet"}}).Item
	reject(t, s, op, Request{Op: OpBrief, ID: bare.ID}, 404)
	if got := idsOf(call(t, s, op, Request{Op: "list", State: KindInitiative, ID: "demo"}).Items); !slices.Equal(got, []string{in.ID, bare.ID}) {
		t.Errorf("initiatives listed: %v", got)
	}
	reject(t, s, op, Request{Op: "list", State: KindInitiative, ID: "nowhere"}, 404)
}

func TestAnInitiativeTakesOnlyItsOwnFields(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	good := Item{Kind: KindInitiative, Repo: repo.ID, Title: "Goal"}
	for name, change := range map[string]func(*Item){
		"no title":            func(i *Item) { i.Title = " " },
		"no repository":       func(i *Item) { i.Repo = plan.ID },
		"a state":             func(i *Item) { i.State = InitiativeClosed },
		"a tier":              func(i *Item) { i.Tier = "deep" },
		"a dependency":        func(i *Item) { i.Depends = []string{plan.ID} },
		"a bad word":          func(i *Item) { i.Word = "Two words" },
		"a link":              func(i *Item) { i.Initiative = &InitiativeLink{ID: in.ID} },
		"a brief of 1,001":    func(i *Item) { i.Body = strings.Repeat("a ", 1001) },
		"a priority, for one": func(i *Item) { i.Priority = "P1" },
	} {
		item := good
		change(&item)
		if _, err := s.Execute(op, Request{Op: "create", Item: item, Key: Secret()}); err == nil {
			t.Errorf("created an initiative with %s", name)
		}
	}
	reject(t, s, coordinatorActor, Request{Op: "create", Item: good}, 403)
	reject(t, s, coordinatorActor, Request{Op: "edit", ID: in.ID, Set: []string{"title"}, Item: Item{Title: "T"}}, 403)
	reject(t, s, coordinatorActor, Request{Op: OpFindingClose, ID: in.ID, After: 1}, 403)
	reject(t, s, op, Request{Op: "edit", ID: in.ID, Set: []string{"title", "tier"}, Item: Item{Title: "T", Tier: "deep"}}, 400)
	reject(t, s, op, Request{Op: "edit", ID: in.ID, Version: 1, Item: Item{Title: "T"}}, 400)
	reject(t, s, op, Request{Op: "edit", ID: in.ID, Set: []string{"title"}}, 400)
	reject(t, s, op, linking(in.ID, InitiativeLink{ID: in.ID}, fieldInitiative), 400)
}

func TestFindingsStayOpenUntilTheOperatorClosesThem(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	find := func(text string) InitiativeFinding {
		return call(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: text}).Initiative.Findings[0]
	}
	one, two := find(" The cache is cold "), find("The index is unused")
	reject(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: " "}, 400)
	reject(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: strings.Repeat("a", FindingMax+1)}, 400)
	reject(t, s, op, Request{Op: OpFinding, ID: plan.ID, Body: "On a plan"}, 404)
	reject(t, s, op, Request{Op: OpFindingClose, ID: other.ID, After: one.ID}, 404)
	call(t, s, op, Request{Op: OpFindingClose, ID: in.ID, After: one.ID})
	reject(t, s, op, Request{Op: OpFindingClose, ID: in.ID, After: one.ID}, 409)
	for i := range OpenFindings {
		r := Request{Op: OpFinding, ID: other.ID, Body: fmt.Sprintf("Finding %d", i)}
		if view := call(t, s, op, r).Initiative; view.Item.ID != other.ID || view.Item.Body != "" {
			t.Fatalf("a finding answers with the whole initiative: %+v", view.Item)
		}
	}
	more := Request{Op: OpFinding, ID: other.ID, Body: "One too many"}
	reject(t, s, op, more, 409)
	call(t, s, op, Request{Op: OpFindingClose, ID: other.ID, After: show(t, s, op, other.ID).Findings[0].ID})
	call(t, s, op, more)
	reject(t, s, op, more, 409)
	got := show(t, s, op, in.ID).Findings
	if one.Text != "The cache is cold" || len(got) != 1 || got[0] != two {
		t.Errorf("open findings %+v, want only %+v", got, two)
	}
	var thread []string
	for _, u := range call(t, s, op, Request{Op: "updates", ID: in.ID}).Updates {
		thread = append(thread, u.Kind)
	}
	if want := []string{"created", "finding", "finding", "finding-closed"}; !slices.Equal(thread, want) {
		t.Errorf("the thread holds %v, want %v", thread, want)
	}
}

func TestAnIdeaIsNotApprovedRunOrAwaitedUntilItIsAPlan(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	idea, carded := newIdea(t, s, in, "Asked"), newIdea(t, s, in, "Carded")
	pending := func() []string {
		var out []string
		for _, p := range call(t, s, op, Request{Op: "summary"}).Summary.Pending {
			out = append(out, p.ID)
		}
		return out
	}
	if got := pending(); !slices.Equal(got, []string{plan.ID}) {
		t.Errorf("awaiting approval: %v, want only %s", got, plan.ID)
	}
	for _, r := range []Request{{Op: "approve", Version: 1}, {Op: "run"}, {Op: "run", Version: 1, Item: Item{After: []string{plan.ID}}}, {Op: "stop"}, {Op: "state", Version: 1, State: "planned"}} {
		r.ID = idea.ID
		reject(t, s, op, r, 409)
	}
	if v := show(t, s, op, in.ID); len(v.Waiting)+len(v.Running)+len(v.Unrecorded) != 0 || !v.Plans[0].Idea {
		t.Errorf("show of two ideas: %+v", v)
	}

	link(t, s, idea.ID, InitiativeLink{}, fieldIdea)
	approve(t, s, idea) // the version it had as an idea
	task := newTask(t, s, repo.ID, carded.ID)
	if got := itemOf(t, s, carded.ID); got.Initiative.Idea || got.Version != 1 {
		t.Errorf("an idea with a card: %+v", got)
	}
	if got := pending(); !slices.Equal(got, []string{plan.ID, idea.ID, carded.ID}) {
		t.Errorf("plans waiting: %v", got)
	}
	v := show(t, s, op, in.ID)
	if len(v.Waiting) != 2 || !slices.Contains(v.Waiting[1].Waiting, "awaiting approval") {
		t.Errorf("show of two plans waits on %+v", v.Waiting)
	}
	// An approved plan, or one with a card, is no idea again.
	reject(t, s, op, linking(idea.ID, InitiativeLink{Idea: true}, fieldIdea), 409)
	reject(t, s, op, linking(carded.ID, InitiativeLink{Idea: true}, fieldIdea), 409)

	// A card that comes by a move or a restore ends an idea too.
	moved, restored := newIdea(t, s, in, "Moved to"), newIdea(t, s, in, "Restored to")
	call(t, s, op, Request{Op: "edit", ID: task.ID, Set: []string{"plan"}, Item: Item{Plan: moved.ID}})
	if itemOf(t, s, moved.ID).Initiative.Idea {
		t.Error("a plan that took a card is still an idea")
	}
	link(t, s, restored.ID, InitiativeLink{}, fieldIdea)
	gone := newTask(t, s, repo.ID, restored.ID)
	call(t, s, op, Request{Op: "delete", ID: gone.ID})
	link(t, s, restored.ID, InitiativeLink{Idea: true}, fieldIdea)
	call(t, s, op, Request{Op: "restore", ID: gone.ID})
	if itemOf(t, s, restored.ID).Initiative.Idea {
		t.Error("a plan whose card was restored is still an idea")
	}
}

func TestAnIdeaDoneOutsideEngineIsFinishedWithItsPR(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	idea, dropped := newIdea(t, s, in, "By hand"), newIdea(t, s, in, "Not worth it")
	finish := func(id, pr, result, lesson string) Request {
		return Request{Op: OpPlanFinish, ID: id, Item: Item{PR: pr, Initiative: &InitiativeLink{Result: result, Lesson: lesson}}}
	}
	pr := externalPR("owner/demo")
	reject(t, s, op, finish(idea.ID, pr, "Faster", " "), 400)
	reject(t, s, op, finish("p999", pr, "Faster", "Measure first"), 404)
	stale := finish(idea.ID, pr, "Faster", "Measure first")
	stale.Version = 9
	reject(t, s, op, stale, 409)
	reject(t, s, op, finish(idea.ID, pr, strings.Repeat("a", FindingMax+1), "Measure first"), 400)
	reject(t, s, op, finish(idea.ID, externalPR("other/demo"), "Faster", "Measure first"), 400)
	reject(t, s, op, finish(plan.ID, pr, "Faster", "Measure first"), 409)
	reject(t, s, coordinatorActor, finish(idea.ID, pr, "Faster", "Measure first"), 403)
	call(t, s, op, finish(idea.ID, pr, "Faster", "Measure first"))
	reject(t, s, op, finish(idea.ID, pr, "Faster", "Measure first"), 409)
	call(t, s, op, Request{Op: "drop", ID: dropped.ID, Body: "Too costly"})
	v := show(t, s, op, in.ID)
	if got := v.Plans[0]; got.State != "done" || got.Idea || got.PR != pr || got.Result != "Faster" || got.Lesson != "Measure first" {
		t.Errorf("the finished idea: %+v", got)
	}
	// An idea dropped needs no result: the reason says why.
	if got := v.Plans[1]; got.State != StateCancelled || got.Dropped != "Too costly" || len(v.Unrecorded) != 0 {
		t.Errorf("the dropped idea: %+v, unrecorded %v", got, v.Unrecorded)
	}
	call(t, s, op, Request{Op: "reopen", ID: dropped.ID})
	reject(t, s, op, Request{Op: "approve", ID: dropped.ID, Version: itemOf(t, s, dropped.ID).Version}, 409)
}

func TestEndedPlansJoinAnInitiativeWithTheirResultAndLesson(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, open := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	done, dropped := approvedPlan(t, s, repo.ID, "Done"), approvedPlan(t, s, repo.ID, "Dropped")
	runPlan(t, s, done.ID)
	finish(t, s, done.ID)
	call(t, s, op, Request{Op: "drop", ID: dropped.ID})
	outcome := InitiativeLink{ID: in.ID, Result: "Half the time", Lesson: "Caches help"}
	link(t, s, done.ID, outcome, fieldInitiative, fieldResult, fieldLesson)
	link(t, s, dropped.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	if got := show(t, s, op, in.ID); !slices.Equal(got.Unrecorded, []string{dropped.ID}) || got.Plans[0].Lesson != "Caches help" {
		t.Errorf("unrecorded %v of %+v", got.Unrecorded, got.Plans)
	}
	link(t, s, dropped.ID, InitiativeLink{Result: "Nothing"}, fieldResult)
	link(t, s, dropped.ID, InitiativeLink{Lesson: "Ask first"}, fieldLesson)
	if got := show(t, s, op, in.ID); len(got.Unrecorded) != 0 || got.Plans[1].Result != "Nothing" {
		t.Errorf("unrecorded %v of %+v", got.Unrecorded, got.Plans)
	}
	// Reopened, it has none until it ends again.
	call(t, s, op, Request{Op: "reopen", ID: dropped.ID})
	if got := show(t, s, op, in.ID).Plans[1]; got.Result != "" || got.Lesson != "" {
		t.Errorf("a reopened plan keeps its result: %+v", got)
	}
	call(t, s, op, Request{Op: "drop", ID: dropped.ID})
	if got := show(t, s, op, in.ID); !slices.Equal(got.Unrecorded, []string{dropped.ID}) {
		t.Errorf("dropped again, unrecorded %v", got.Unrecorded)
	}
	// How a plan ended goes with it, also from a deleted initiative.
	gone, next := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	link(t, s, dropped.ID, InitiativeLink{ID: gone.ID, Result: "None", Lesson: "Ask first"}, fieldInitiative, fieldResult, fieldLesson)
	call(t, s, op, Request{Op: "delete", ID: gone.ID})
	link(t, s, dropped.ID, InitiativeLink{ID: next.ID}, fieldInitiative)
	if got := show(t, s, op, next.ID).Plans[0]; got.Result != "None" || got.Lesson != "Ask first" {
		t.Errorf("moved from a deleted initiative: %+v", got)
	}
	link(t, s, dropped.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	link(t, s, open.ID, InitiativeLink{ID: in.ID, Order: 1}, fieldInitiative) // an order the edit does not name counts for nothing
	if plans := show(t, s, op, in.ID).Plans; plans[len(plans)-1].ID != open.ID {
		t.Errorf("an unnamed order placed the plan: %+v", plans)
	}
	reject(t, s, op, linking(open.ID, InitiativeLink{Result: "Early"}, fieldResult), 409)
	reject(t, s, op, linking(done.ID, InitiativeLink{Lesson: strings.Repeat("a", FindingMax+1)}, fieldLesson), 400)
	// Leaving the initiative keeps both in the plan's thread.
	link(t, s, done.ID, InitiativeLink{}, fieldInitiative)
	updates := call(t, s, op, Request{Op: "updates", ID: done.ID}).Updates
	if last := updates[len(updates)-1]; !strings.Contains(last.Body, "Half the time") || !strings.Contains(last.Body, "Caches help") {
		t.Errorf("the plan's thread ends with %q", last.Body)
	}
}

func TestPlansAreLinkedReorderedAndUnlinkedInEveryState(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"prepare", "approved", "coordinating", "planned", "done", "dropped"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, plan := repoPlan(t, s)
			in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
			a, b := newIdea(t, s, in, "A"), newIdea(t, s, in, "B")
			storeWrite(t, s, func(tx *Tx) {
				p := tx.item(plan.ID)
				p.State = map[string]string{"coordinating": "approved", "dropped": StateCancelled}[state]
				p.State, p.Coordinating = cmp.Or(p.State, state), state == "coordinating"
				if state != "prepare" {
					p.ApprovedVersion = p.Version
				}
				tx.PutItem(p)
			})
			steps := []struct {
				link   InitiativeLink
				fields []string
				want   string
			}{
				{InitiativeLink{ID: in.ID}, []string{fieldInitiative}, inOrder(a, b, plan)},
				{InitiativeLink{Order: 1}, []string{fieldOrder}, inOrder(plan, a, b)},
				{InitiativeLink{Order: 2}, []string{fieldOrder}, inOrder(a, plan, b)},
				{InitiativeLink{Order: 9}, []string{fieldOrder}, inOrder(a, b, plan)},
				{InitiativeLink{ID: other.ID}, []string{fieldInitiative}, inOrder(a, b)},
				{InitiativeLink{ID: in.ID, Order: 1}, []string{fieldInitiative, fieldOrder}, inOrder(plan, a, b)},
				{InitiativeLink{}, []string{fieldInitiative}, inOrder(a, b)},
			}
			for _, step := range steps {
				got := link(t, s, plan.ID, step.link, step.fields...)
				if order := orderOf(t, s, in.ID); order != step.want || got.Version != plan.Version {
					t.Errorf("%v %+v: order %q, want %q; version %d", step.fields, step.link, order, step.want, got.Version)
				}
			}
			if order := orderOf(t, s, other.ID); order != "" {
				t.Errorf("the other initiative still holds %q", order)
			}
			reject(t, s, op, linking(plan.ID, InitiativeLink{}, fieldInitiative), 409)
			reject(t, s, op, linking(plan.ID, InitiativeLink{Order: 1}, fieldOrder), 409)
		})
	}
}

func TestALinkIsRefusedWhereItCannotStand(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	task := newTask(t, s, repo.ID, plan.ID)
	far := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Far", Slug: "owner/far", Remote: "git@example.test:owner/far.git"}}).Item
	abroad := newInitiative(t, s, far.ID)
	for name, c := range map[string]struct {
		r      Request
		status int
	}{
		"a task":                {linking(task.ID, InitiativeLink{ID: in.ID}, fieldInitiative), 400},
		"a plan as initiative":  {linking(plan.ID, InitiativeLink{ID: plan.ID}, fieldInitiative), 404},
		"another repository":    {linking(plan.ID, InitiativeLink{ID: abroad.ID}, fieldInitiative), 400},
		"no fields named":       {Request{Op: "edit", ID: plan.ID, Version: 1, Item: Item{Title: "T", Initiative: &InitiativeLink{ID: in.ID}}}, 400},
		"order 0":               {linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative, fieldOrder), 400},
		"unlinked with a field": {linking(plan.ID, InitiativeLink{Order: 1}, fieldInitiative, fieldOrder), 400},
		"a stale version": {func() Request {
			r := linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
			r.Version = 9
			return r
		}(), 409},
		"created without one": {Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "T", Initiative: &InitiativeLink{Idea: true}}}, 400},
		"created on a task":   {Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "T", Initiative: &InitiativeLink{ID: in.ID}}}, 400},
	} {
		c.r.Key = Secret()
		_, err := s.Execute(op, c.r)
		var p *Problem
		if !errors.As(err, &p) || p.Status != c.status {
			t.Errorf("%s: %v, want HTTP %d", name, err, c.status)
		}
	}
	pinned := linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	pinned.PinReason = "Trying it"
	reject(t, s, op, pinned, 400)
	call(t, s, op, Request{Op: "delete", ID: task.ID})
	call(t, s, op, Request{Op: "delete", ID: abroad.ID})
	gone := call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Gone"}}).Item
	call(t, s, op, Request{Op: "delete", ID: gone.ID})
	reject(t, s, op, linking(gone.ID, InitiativeLink{ID: in.ID}, fieldInitiative), 409)
	// The card and the link change together, the card as any edit does.
	r := linking(plan.ID, InitiativeLink{ID: "demo-goal-" + in.ID}, fieldInitiative, "title")
	r.Item.Title = "Renamed"
	got := call(t, s, op, r).Item
	if got.Title != "Renamed" || got.Version != 2 || got.Initiative.ID != in.ID || got.Initiative.Name != in.Name {
		t.Errorf("a card and link edited together: %+v", got)
	}
	// An edit that replaces the whole card leaves the link alone.
	if got := call(t, s, op, Request{Op: "edit", ID: plan.ID, Version: 2, Item: Item{Title: "Again", Body: "New"}}).Item; got.Initiative == nil || got.Initiative.ID != in.ID {
		t.Errorf("an edit of the card lost the link: %+v", got.Initiative)
	}
}

func TestDeletingAnInitiativeUnlinksItsPlansUntilItIsRestored(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	link(t, s, plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	idea, second := newIdea(t, s, in, "Idea"), newIdea(t, s, in, "Second")
	out := call(t, s, op, Request{Op: "delete", ID: in.ID, Body: "Not now"})
	if c := changeOf(t, out, in.ID); c.State != "deleted" || !strings.Contains(strings.Join(c.Notes, " "), inOrder(plan)+", "+idea.ID) {
		t.Errorf("deleted: %+v", c)
	}
	if got := itemOf(t, s, plan.ID); got.Initiative != nil || got.Deleted != nil || got.State != plan.State {
		t.Errorf("a plan of a deleted initiative: %+v", got)
	}
	for _, r := range []Request{{Op: OpFinding, ID: in.ID, Body: "Late"}, {Op: "edit", ID: in.ID, Set: []string{"title"}, Item: Item{Title: "T"}},
		{Op: "delete", ID: in.ID}, linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative), linking(plan.ID, InitiativeLink{Order: 1}, fieldOrder)} {
		reject(t, s, op, r, 409)
	}
	// Meanwhile an idea is an ordinary plan: approving it settles that.
	approve(t, s, idea)
	call(t, s, op, Request{Op: "restore", ID: in.ID})
	if order := orderOf(t, s, in.ID); order != inOrder(plan, idea, second) {
		t.Errorf("order after the restore: %q", order)
	}
	if v := show(t, s, op, in.ID); v.Item.Deleted != nil || v.Plans[1].Idea || !v.Plans[2].Idea {
		t.Errorf("restored: %+v", v.Plans)
	}
	// A deleted plan leaves its place, and its restore takes it again.
	call(t, s, op, Request{Op: "delete", ID: idea.ID})
	if order := orderOf(t, s, in.ID); order != inOrder(plan, second) {
		t.Errorf("order without the deleted plan: %q", order)
	}
	call(t, s, op, Request{Op: "restore", ID: idea.ID})
	if order := orderOf(t, s, in.ID); order != inOrder(plan, idea, second) {
		t.Errorf("order with the restored plan: %q", order)
	}
	// Several keep their places too, whatever the order they go and come in.
	third := newIdea(t, s, in, "Third")
	all := inOrder(plan, idea, second, third)
	for _, c := range []struct{ gone, back [][]string }{
		{[][]string{{plan.ID, idea.ID}}, [][]string{{plan.ID, idea.ID}}},
		{[][]string{{plan.ID}, {idea.ID}, {second.ID}}, [][]string{{plan.ID}, {idea.ID}, {second.ID}}},
		{[][]string{{idea.ID}, {second.ID}, {plan.ID}}, [][]string{{second.ID}, {plan.ID}, {idea.ID}}},
		{[][]string{{plan.ID, idea.ID, second.ID, in.ID}}, [][]string{{in.ID}, {second.ID, idea.ID}, {plan.ID}}},
	} {
		for _, ids := range c.gone {
			call(t, s, op, Request{Op: "delete", IDs: ids})
		}
		for _, ids := range c.back {
			call(t, s, op, Request{Op: "restore", IDs: ids})
		}
		if order := orderOf(t, s, in.ID); order != all {
			t.Errorf("deleted %v and restored %v: order %q, want %q", c.gone, c.back, order, all)
		}
	}
	// A place counts only the plans that are there.
	call(t, s, op, Request{Op: "delete", ID: plan.ID})
	if got := link(t, s, third.ID, InitiativeLink{Order: 2}, fieldOrder); got.Initiative.Order != 2 || orderOf(t, s, in.ID) != inOrder(idea, third, second) {
		t.Errorf("placed second beside a deleted plan: %+v, order %q", got.Initiative, orderOf(t, s, in.ID))
	}
	call(t, s, op, Request{Op: "restore", ID: plan.ID})
	link(t, s, third.ID, InitiativeLink{}, fieldInitiative)
	// Named together, the plan and its initiative go and come back as one.
	call(t, s, op, Request{Op: "delete", IDs: []string{in.ID, plan.ID}})
	call(t, s, op, Request{Op: "restore", IDs: []string{in.ID, plan.ID}})
	if order := orderOf(t, s, in.ID); order != inOrder(plan, idea, second) {
		t.Errorf("order after both came back: %q", order)
	}
	reject(t, s, coordinatorActor, Request{Op: "delete", ID: in.ID}, 403)
}
