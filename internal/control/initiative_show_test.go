package control

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestASessionReadsAnInitiativeAndRecordsOnIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	said := call(t, s, op, Request{Op: "say", ID: in.ID, Body: "Mind the cost"}).Updates[0]
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	link(t, s, plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	executor, _ := dispatch(t, s, task)

	stranger := approvedPlan(t, s, repo.ID, "Another plan")
	outsider, _ := dispatch(t, s, newTask(t, s, repo.ID, stranger.ID))
	drafting := approvedPlan(t, s, repo.ID, "Planned in the initiative")
	link(t, s, drafting.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	planner, _ := dispatch(t, s, drafting)

	allowed := []Request{{Op: OpInitiative}, {Op: OpBrief}, {Op: "get"}, {Op: "updates"}, {Op: "say", Body: "Hello"}, {Op: OpFinding, Body: "The parser is slow"}}
	for _, a := range []Actor{executor, planner} {
		for _, r := range allowed {
			r.ID = in.ID
			call(t, s, a, r)
		}
		if got := idsOf(call(t, s, a, Request{Op: "list", State: KindInitiative}).Items); !slices.Equal(got, []string{in.ID}) {
			t.Errorf("a session of the initiative lists %v", got)
		}
	}
	found := show(t, s, executor, in.ID)
	if len(found.Findings) != 2 || found.Findings[0].Item != task.ID || found.Findings[1].Item != drafting.ID || found.Findings[0].By != executor.Name {
		t.Errorf("the findings name their sessions: %+v", found.Findings)
	}
	denied := []Request{
		{Op: "edit", Version: 1, Set: []string{"host"}, Item: Item{Host: "mac"}}, {Op: OpClose, Change: &InitiativeChange{Yes: true}}, {Op: "ask", Body: "May I?"}, {Op: "delete"}, {Op: KindStep, Body: "Working"},
	}
	for _, r := range denied {
		r.ID = in.ID
		reject(t, s, executor, r, 403)
		reject(t, s, planner, r, 403)
	}
	for _, r := range append(append(denied, allowed...), Request{Op: "reply", Body: "Yes"}) {
		if r.Op == "reply" {
			r.ReplyTo = said.ID
		} else {
			r.ID = in.ID
		}
		if sharedRead(r.Op) || r.Op == OpFinding || r.Op == "say" || r.Op == "reply" {
			call(t, s, outsider, r)
			continue
		}
		reject(t, s, outsider, r, 403)
	}
	if got := call(t, s, executor, Request{Op: "reply", ReplyTo: said.ID, Body: "Yes"}).Updates[0]; got.Item != in.ID || got.Author != executor.Name {
		t.Errorf("the reply: %+v", got)
	}
	if got := call(t, s, outsider, Request{Op: "list", State: KindInitiative}).Items; !slices.Equal(idsOf(got), []string{in.ID}) {
		t.Errorf("a session of another plan lists %v", idsOf(got))
	}
	for _, a := range []Actor{executor, outsider} {
		reject(t, s, a, Request{Op: "attempts", ID: in.ID}, 400)
	}

	// A session does not choose the initiative of its own plan, whose records it would then read.
	own := linking(stranger.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	own.Version = itemOf(t, s, stranger.ID).Version
	reject(t, s, outsider, own, 403)
	call(t, s, planner, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "T", Initiative: &InitiativeLink{ID: in.ID, Idea: true}}})
	link(t, s, plan.ID, InitiativeLink{}, fieldInitiative)
	call(t, s, executor, Request{Op: OpInitiative, ID: in.ID})
	call(t, s, executor, Request{Op: "say", ID: in.ID, Body: "From outside"})
	call(t, s, op, Request{Op: "delete", ID: in.ID})
	reject(t, s, planner, Request{Op: "say", ID: in.ID, Body: "Late"}, 409)
	reject(t, s, planner, Request{Op: "reply", ReplyTo: said.ID, Body: "Late"}, 409)
	reject(t, s, planner, Request{Op: OpFinding, ID: in.ID, Body: "Late"}, 409)
}

// A session of another repository does not learn that there is an initiative:
// one that is not there answers the same.
func TestASessionOfAnotherRepositoryCannotTellThatThereIsAnInitiative(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, drafting := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	said := call(t, s, op, Request{Op: "say", ID: in.ID, Body: "Mind the cost"}).Updates[0]
	wordless := *call(t, s, op, Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: repo.ID, Title: "No word"}}).Item
	other, _ := repoPlan2(t, s)
	stranger := approvedPlan(t, s, other, "Another plan")
	outsider, _ := dispatch(t, s, newTask(t, s, other, stranger.ID))
	refusal := func(r Request) string {
		t.Helper()
		r.Key = Secret()
		_, err := s.Execute(outsider, r)
		if err == nil {
			t.Fatalf("%+v succeeded", r)
		}
		return err.Error()
	}
	for _, r := range []Request{{Op: "get"}, {Op: "updates"}, {Op: OpInitiative}, {Op: OpBrief}, {Op: OpFinding, Body: "Slow"}, {Op: OpFindingClose, After: 1},
		{Op: "edit", Set: []string{"title"}, Item: Item{Title: "Mine"}}, {Op: "say", Body: "Hello"}, {Op: "ask", Body: "May I?"}, {Op: "delete"},
		{Op: "attempts"}, {Op: KindStep, Body: "Working"}, {Op: OpPlanFinish}, {Op: "runs"},
		{Op: "gate-runs"}, {Op: "timeline-floor"}, {Op: "gates"}, {Op: "repo-behind"}} {
		there, missing := r, r
		there.ID, missing.ID = in.ID, "n99999"
		if got, want := refusal(there), strings.ReplaceAll(refusal(missing), "n99999", in.ID); got != want {
			t.Errorf("%s tells an initiative apart: %q, and %q without one", r.Op, got, want)
		}
		for _, name := range []string{in.Name, "demo-other-" + in.ID, "demo-" + in.ID} {
			there.ID, missing.ID = name, strings.ReplaceAll(name, in.ID, "n99999")
			if got, want := refusal(there), strings.ReplaceAll(refusal(missing), "n99999", in.ID); got != want {
				t.Errorf("%s of %s tells an initiative apart: %q, and %q without one", r.Op, name, got, want)
			}
		}
	}
	if got, want := refusal(Request{Op: "get", ID: "demo-" + wordless.ID}), strings.ReplaceAll(refusal(Request{Op: "get", ID: "demo-n99999"}), "n99999", wordless.ID); got != want {
		t.Errorf("the name of one without a word tells it apart: %q, and %q without one", got, want)
	}
	about := func(id string) Request {
		return Request{Op: "get", ID: stranger.ID, Incident: &IncidentRequest{Target: id}}
	}
	if got, want := refusal(about(in.ID)), strings.ReplaceAll(refusal(about("n99999")), "n99999", in.ID); got != want {
		t.Errorf("an incident's target tells an initiative apart: %q, and %q without one", got, want)
	}
	// The number of one of its updates answers as that of another plan's.
	foreign := call(t, s, op, Request{Op: "say", ID: drafting.ID, Body: "Elsewhere"}).Updates[0].ID
	for _, kind := range []string{"reply", "resolve", "answered"} {
		got, want := refusal(Request{Op: kind, ReplyTo: said.ID, Body: "Yes"}), refusal(Request{Op: kind, ReplyTo: foreign, Body: "Yes"})
		if want = strings.ReplaceAll(want, strconv.Itoa(foreign), strconv.Itoa(said.ID)); got != want {
			t.Errorf("%s to its update answers %q, and %q to another plan's", kind, got, want)
		}
	}
	for _, kind := range []string{"get", "updates", "say"} {
		call(t, s, outsider, Request{Op: kind, ID: stranger.ID, ReplyTo: said.ID, Body: "Yes"})
	}
}

func TestShowSaysWhatRunsAndWhatWaits(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	waits := approvedPlan(t, s, repo.ID, "Next")
	runPlan(t, s, waits.ID, plan.ID)
	approvedPlan(t, s, repo.ID, "Of no initiative")
	for _, p := range []Item{plan, waits} {
		link(t, s, p.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	}
	_, out := dispatch(t, s, task)
	launched(t, s, out.Attempt.ID)
	storeWrite(t, s, func(tx *Tx) {
		tx.PutAttempt(Attempt{ID: "a91", Item: in.ID, Host: "devbox", Harness: "claude", State: "running", Started: s.now()})
		it := tx.item(in.ID)
		it.Attempt = "a91"
		tx.PutItem(it)
	})
	v := show(t, s, op, in.ID)
	if len(v.Running) != 1 || v.Running[0].ID != plan.ID || len(v.Running[0].Sessions) != 1 {
		t.Errorf("running: %+v", v.Running)
	}
	if len(v.Waiting) != 1 || v.Waiting[0].ID != waits.ID || !strings.Contains(strings.Join(v.Waiting[0].Waiting, " "), "waiting on demo-"+plan.ID) {
		t.Errorf("waiting: %+v", v.Waiting)
	}
	if v.Session == nil || v.Session.Attempt != "a91" || v.Session.Role != KindInitiative {
		t.Errorf("session: %+v", v.Session)
	}
}
