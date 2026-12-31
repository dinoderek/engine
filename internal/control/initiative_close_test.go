package control

import (
	"fmt"
	"strings"
	"testing"
)

func closing(id string, yes bool) Request {
	return Request{Op: OpClose, ID: id, Change: &InitiativeChange{Yes: yes}}
}

// refusal is why r is refused with status.
func refusal(t *testing.T, s Service, r Request, status int) string {
	t.Helper()
	r.Key = Secret()
	_, err := s.Execute(op, r)
	return problemText(t, err, status)
}

func TestWhatStandsInTheWayOfClosing(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	plan, idea := c.plan(), newIdea(t, c.s, c.in, "Later")
	finding := call(t, c.s, op, Request{Op: OpFinding, ID: c.in.ID, Body: "It is slow"}).Initiative.Findings[0]
	all := refusal(t, c.s, closing(c.in.ID, false), 409)
	for _, want := range []string{plan.ID + " is open (approved)", "findings still open: 1", "no one has said that every lasting rule is in the permanent docs"} {
		if !strings.Contains(all, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, idea.ID) || strings.Contains(all, "--yes") {
		t.Errorf("an idea is in the way, or --yes passes an open plan:\n%s", all)
	}
	if got := refusal(t, c.s, closing(c.in.ID, true), 409); !strings.Contains(got, plan.ID+" is open") {
		t.Errorf("--yes with an open plan: %s", got)
	}

	call(t, c.s, c.a, Request{Op: OpRules, ID: c.in.ID, Body: "In docs/caching.md"})
	finish(t, c.s, plan.ID)
	rest := refusal(t, c.s, closing(c.in.ID, false), 409)
	for _, want := range []string{plan.ID + " lacks a result and a lesson", "findings still open", "the lasting rules were last spoken of before " + plan.ID + " ended", c.a.Name + " says of the lasting rules: In docs/caching.md", "--yes"} {
		if !strings.Contains(rest, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, rest)
		}
	}
	c.learn(plan.ID)
	if got := refusal(t, c.s, closing(c.in.ID, false), 409); strings.Contains(got, "lacks") {
		t.Errorf("with the plan recorded: %s", got)
	}
	call(t, c.s, c.a, Request{Op: OpRules, ID: c.in.ID, Body: "In docs/caching.md"})
	if got := refusal(t, c.s, closing(c.in.ID, false), 409); strings.Contains(got, "rules (") || strings.Contains(got, "before") || !strings.Contains(got, "findings") {
		t.Errorf("with the statement made again: %s", got)
	}
	call(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: finding.ID})
	out := call(t, c.s, op, closing(c.in.ID, false)).Initiative
	if out.Item.State != InitiativeClosed || out.Closed == nil || len(out.Closed.Spite) != 0 || out.Closed.Removal != "" {
		t.Errorf("closed with nothing in the way: %+v, %+v", out.Item, out.Closed)
	}
	reject(t, c.s, op, closing(c.in.ID, true), 409)
}

func TestTheStatementSaysSomething(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	reject(t, s, op, Request{Op: OpRules, ID: in.ID, Body: " "}, 400)
	reject(t, s, op, Request{Op: OpRules, ID: in.ID, Body: strings.Repeat("a", 5000)}, 400)
	path := "a.md"
	reject(t, s, op, Request{Op: OpClose, ID: in.ID, Change: &InitiativeChange{Path: &path, Yes: true}}, 400)
	reject(t, s, op, Request{Op: OpPageEdit, ID: in.ID, Change: &InitiativeChange{Path: &path, Yes: true}}, 400)
	reject(t, s, op, Request{Op: OpClose, ID: in.ID}, 400)
	reject(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID}, 409)
}

func TestAClosedInitiativeIsReadAndNotChanged(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	s, in := c.s, c.in
	plan := c.plan()
	call(t, s, op, putFileRequest(in.ID, "notes", []byte("data")))
	finding := call(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: "It is slow"}).Initiative.Findings[0]
	finish(t, s, plan.ID) // a round is due
	if r := c.round(); r.Due.IsZero() || !r.CalledOff.IsZero() {
		t.Fatalf("no round is due: %+v", r)
	}
	out := call(t, s, op, closing(in.ID, true)).Initiative
	if len(out.Closed.Spite) != 3 || !strings.Contains(strings.Join(out.Notes, " "), "session closes") {
		t.Errorf("closed in spite of three: %+v, %v", out.Closed, out.Notes)
	}
	if r := c.round(); r.CalledOff.IsZero() {
		t.Errorf("its round goes on: %+v", r)
	}
	inTx(t, s, func(tx *Tx) {
		if k, _ := tx.KeptSession(in.ID); k.Open {
			t.Errorf("its session is open: %+v", k)
		}
	})

	call(t, s, op, Request{Op: OpBrief, ID: in.ID})
	call(t, s, op, Request{Op: OpPage, ID: in.ID})
	call(t, s, op, Request{Op: OpFileList, ID: in.ID})
	call(t, s, op, Request{Op: OpMeasureList, ID: in.ID})
	call(t, s, op, Request{Op: OpFileGet, ID: in.ID, File: &InitiativeFileRequest{Name: "notes"}})
	call(t, s, op, Request{Op: "say", ID: in.ID, Body: "For the record"})
	if got := show(t, s, op, in.ID); len(got.Plans) != 1 || len(got.Findings) != 1 || got.Item.State != InitiativeClosed {
		t.Errorf("a closed one's records: %+v", got)
	}
	other := newIdea(t, s, newInitiative(t, s, c.repo.ID), "Elsewhere")
	for name, r := range map[string]Request{
		"brief": {Op: "edit", Set: []string{"body"}, Item: Item{Body: "New"}, Version: itemOf(t, s, in.ID).Version}, "title": {Op: "edit", Set: []string{"title"}, Item: Item{Title: "New"}},
		"finding": {Op: OpFinding, Body: "More"}, "close a finding": {Op: OpFindingClose, After: finding.ID}, "file": putFileRequest(in.ID, "more", []byte("x")),
		"remove a file": {Op: OpFileRemove, File: &InitiativeFileRequest{Name: "notes"}}, "page": setPage(in.ID, 0, "a.md", ""), "rules": {Op: OpRules, Body: "None"},
		"session": {Op: OpSessionOpen}, "round": {Op: OpRound, Round: &RoundRequest{Kind: RoundReview}},
	} {
		r.ID = in.ID
		if got := refusal(t, s, r, 409); !strings.Contains(got, in.ID+" is closed") || name != "session" && !strings.Contains(got, "engine initiative reopen "+in.ID) {
			t.Errorf("%s on a closed one: %s", name, got)
		}
	}
	if got := refusal(t, s, linking(other.ID, InitiativeLink{ID: in.ID}, fieldInitiative), 409); !strings.Contains(got, "is closed") {
		t.Errorf("a plan joins a closed one: %s", got)
	}
	// What its plans lack may still be recorded.
	c.learn(plan.ID)
}

func TestAClosedInitiativeTakesNoOpenPlan(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	s, in := c.s, c.in
	plan, gone, idea := c.plan(), c.plan(), newIdea(t, s, c.in, "Later")
	c.drop(plan.ID, gone.ID)
	call(t, s, op, closing(in.ID, true))
	order := linking(plan.ID, InitiativeLink{Order: 1}, fieldOrder)
	for name, r := range map[string]Request{
		"reopen": {Op: "reopen", ID: plan.ID}, "reorder": order, "unlink": linking(plan.ID, InitiativeLink{}, fieldInitiative), "an idea's": linking(idea.ID, InitiativeLink{}, fieldIdea),
		"an idea's card": {Op: "create", Item: Item{Kind: "task", Repo: c.repo.ID, Plan: idea.ID, Title: "Build", Body: "Build it"}},
	} {
		if got := refusal(t, s, r, 409); !strings.Contains(got, "engine initiative reopen "+in.ID) {
			t.Errorf("%s: %s", name, got)
		}
	}
	call(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID})
	call(t, s, op, Request{Op: "delete", ID: gone.ID})
	call(t, s, op, Request{Op: "reopen", ID: plan.ID})
	call(t, s, op, Request{Op: "delete", ID: plan.ID}) // drops it too
	call(t, s, op, closing(in.ID, true))
	call(t, s, op, Request{Op: "restore", ID: plan.ID})
	if got := itemOf(t, s, plan.ID); got.State != StateCancelled || got.Deleted != nil {
		t.Errorf("a plan restored into a closed initiative is %s", got.State)
	}
}

func TestNoPlanOfAClosedInitiativeOpensUnseen(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	s, in := c.s, c.in
	// An idea whose deleted card comes back stays an idea.
	idea := newPlanIn(t, s, op, in, false)
	card := newTask(t, s, c.repo.ID, idea.ID)
	call(t, s, op, Request{Op: "delete", ID: card.ID})
	call(t, s, op, linking(idea.ID, InitiativeLink{Idea: true}, fieldIdea))
	plan := c.plan()
	c.drop(plan.ID)
	call(t, s, op, closing(in.ID, true))
	call(t, s, op, Request{Op: "restore", ID: card.ID})
	if got := itemOf(t, s, card.ID); got.State != StateCancelled {
		t.Errorf("the card of a closed initiative's idea is %s", got.State)
	}
	inTx(t, s, func(tx *Tx) {
		if !isIdea(tx, tx.item(idea.ID)) {
			t.Error("a closed initiative's idea became a plan")
		}
	})
	// With the initiative open again, the card makes it a plan, and the reply says so.
	call(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID})
	c.drop(idea.ID)
	storeWrite(t, s, func(tx *Tx) { it := tx.item(card.ID); it.Dropped.Plan = idea.ID; tx.PutItem(it) })
	reopened := call(t, s, op, Request{Op: "reopen", ID: idea.ID}).Changes
	if got := fmt.Sprint(reopened); !strings.Contains(got, "It awaits approval.") || strings.Contains(got, "It is an idea again.") {
		t.Errorf("reopening an idea with its card says %s", got)
	}
	c.drop(idea.ID)
	call(t, s, op, closing(in.ID, true))
	// A plan reopened while its initiative is deleted is named on the restore.
	call(t, s, op, Request{Op: "delete", ID: in.ID})
	call(t, s, op, Request{Op: "reopen", ID: plan.ID})
	back := call(t, s, op, Request{Op: "restore", ID: in.ID}).Changes[0]
	if got := strings.Join(back.Notes, " "); !strings.Contains(got, "It is closed, yet plans of it are open") || !strings.Contains(got, plan.ID+" is open") {
		t.Errorf("the restore says %q", got)
	}
}

func TestOnePageKeepsAPath(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	s, in, other := c.s, c.in, newInitiative(t, c.s, c.repo.ID)
	call(t, s, op, setPage(in.ID, 0, "docs/speed.md", "Half the time"))
	removal := call(t, s, op, closing(in.ID, true)).Initiative.Closed.Removal
	if got := refusal(t, s, setPage(other.ID, 0, "docs/speed.md", ""), 409); !strings.Contains(got, removal+" is still to remove") {
		t.Errorf("a page whose removal waits: %s", got)
	}
	call(t, s, op, Request{Op: "delete", ID: in.ID})
	reject(t, s, op, setPage(other.ID, 0, "docs/speed.md", ""), 409)
	call(t, s, op, Request{Op: "restore", ID: in.ID})
	call(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID})

	// One restored after another took its path has none.
	call(t, s, op, Request{Op: "delete", ID: in.ID})
	call(t, s, op, setPage(other.ID, 0, "docs/speed.md", ""))
	call(t, s, op, Request{Op: "restore", ID: in.ID})
	if got := show(t, s, op, in.ID).Page; got.Kept() || got.Version != 1 {
		t.Errorf("the restored one's page: %+v", got)
	}
}

func TestClosingAnInitiativeWithAPageAsksToRemoveIt(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	s, in := c.s, c.in
	call(t, s, op, setPage(in.ID, 0, "docs/speed.md", "Half the time"))
	out := call(t, s, op, closing(in.ID, true)).Initiative
	plan := itemOf(t, s, out.Closed.Removal)
	tasks := call(t, s, op, Request{Op: "list", State: "task", ID: plan.ID}).Items
	if plan.Kind != "plan" || !plan.OneShot || plan.ApprovedVersion != 0 || plan.Coordinating || plan.Initiative != nil || plan.State != "prepare" || len(tasks) != 1 {
		t.Fatalf("the one-shot waits for an approval: %+v, %+v", plan, tasks)
	}
	if note := strings.Join(out.Notes, " "); !strings.Contains(note, "engine plan approve "+plan.ID) {
		t.Errorf("the close says %q", note)
	}
	if issues := CardProblems(tasks[0].Body); len(issues) != 0 || !strings.Contains(tasks[0].Body, "docs/speed.md is gone") {
		t.Errorf("its card: %v\n%s", issues, tasks[0].Body)
	}
	waits := ""
	for _, p := range call(t, s, op, Request{Op: "summary"}).Summary.Pending {
		if p.ID == tasks[0].ID {
			waits = strings.Join(p.Waiting, ", ")
		}
	}
	if !strings.Contains(waits, "approval") {
		t.Errorf("the summary says the one-shot waits for %q", waits)
	}

	// Reopened before it is approved, the page stays.
	back := call(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID}).Initiative
	if back.Item.State != InitiativeOpen || back.Closed != nil || !strings.Contains(strings.Join(back.Notes, " "), "docs/speed.md stays") {
		t.Errorf("reopened: %+v, %v", back.Item, back.Notes)
	}
	if got := itemOf(t, s, plan.ID); got.State != StateCancelled {
		t.Errorf("the removal is still %s", got.State)
	}
	call(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: "Open again"})

	// Approved, the removal is the operator's to call off.
	next := itemOf(t, s, call(t, s, op, closing(in.ID, true)).Initiative.Closed.Removal)
	if next.ID == plan.ID {
		t.Fatal("the second close made no one-shot of its own")
	}
	approve(t, s, next)
	back = call(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID}).Initiative
	if note := strings.Join(back.Notes, " "); !strings.Contains(note, "engine drop "+next.ID) || itemOf(t, s, next.ID).State != "approved" {
		t.Errorf("reopened with the removal approved: %q", note)
	}
	call(t, s, op, Request{Op: "drop", IDs: []string{next.ID}, Body: "keep the page"})

	// Done, the page comes back with the next plan.
	last := itemOf(t, s, call(t, s, op, closing(in.ID, true)).Initiative.Closed.Removal)
	storeWrite(t, s, func(tx *Tx) { p := tx.item(last.ID); p.State = "done"; tx.PutItem(p) })
	// Another initiative took the path meanwhile.
	other := newInitiative(t, s, c.repo.ID)
	call(t, s, op, setPage(other.ID, 0, "docs/speed.md", ""))
	reject(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID}, 409)
	call(t, s, op, setPage(other.ID, 0, "docs/other.md", ""))
	back = call(t, s, op, Request{Op: OpInitiativeReopen, ID: in.ID}).Initiative
	if note := strings.Join(back.Notes, " "); !strings.Contains(note, "writes it again") {
		t.Errorf("reopened with the page removed: %q", note)
	}
}
