package control

import (
	"errors"
	"strings"
	"testing"
)

func setPage(id string, version int, path, text string) Request {
	r := Request{Op: OpPageEdit, ID: id, Version: version, Change: &InitiativeChange{}}
	if path != "" {
		r.Change.Path = &path
	}
	if text != "" {
		r.Change.Text = &text
	}
	return r
}

func pageAt(t *testing.T, s Service, a Actor, id string, version int) *InitiativePage {
	t.Helper()
	return call(t, s, a, Request{Op: OpPage, ID: id, Version: version}).Initiative.Page
}

func TestAPageKeepsEveryTextAndTheHashOfEach(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	if got := show(t, s, op, in.ID).Page; got != nil {
		t.Errorf("a new initiative has a page: %+v", got)
	}
	// A path alone is no page yet, and neither is a text alone.
	if got := call(t, s, op, setPage(in.ID, 0, "docs/speed.md", "")).Initiative.Page; got.Kept() || got.Path != "docs/speed.md" {
		t.Errorf("a path alone: %+v", got)
	}
	first := call(t, s, op, setPage(in.ID, 0, "", "# Speed\r\n\r\nHalf the time\n\n\n")).Initiative
	if !first.Page.Kept() || first.Page.Version != 1 || first.Page.Words != 5 || first.Page.Text != "" {
		t.Errorf("the first text: %+v", first.Page)
	}
	reject(t, s, op, setPage(in.ID, 0, "", "From a stale read"), 409)
	call(t, s, op, setPage(in.ID, 1, "", "# Speed\n\nA third of the time"))
	if got := call(t, s, op, setPage(in.ID, 2, "", "# Speed\n\nA third of the time\n")).Initiative; got.Page.Version != 2 {
		t.Errorf("the same text made a version: %+v", got.Page)
	}
	now, was := pageAt(t, s, op, in.ID, 0), pageAt(t, s, op, in.ID, 1)
	if now.Text != "# Speed\n\nA third of the time\n" || was.Text != "# Speed\n\nHalf the time\n" {
		t.Errorf("the texts: %q, %q", now.Text, was.Text)
	}
	if len(now.Hashes) != 2 || now.Hashes[0] != digest([]byte(was.Text)) || now.Hashes[1] != digest([]byte(now.Text)) {
		t.Errorf("the hashes: %v", now.Hashes)
	}
	reject(t, s, op, Request{Op: OpPage, ID: in.ID, Version: 3}, 404)
	reject(t, s, op, Request{Op: OpPage, ID: in.ID, Version: -1}, 400)

	moved := call(t, s, op, setPage(in.ID, 0, "docs/fast.md", "")).Initiative
	if note := strings.Join(moved.Notes, ""); !strings.Contains(note, "docs/speed.md stays in the repository") {
		t.Errorf("what a new path says of the old file: %q", note)
	}
	empty := ""
	cleared := call(t, s, op, Request{Op: OpPageEdit, ID: in.ID, Change: &InitiativeChange{Path: &empty}}).Initiative
	if cleared.Page.Kept() || cleared.Page.Version != 2 || !strings.HasPrefix(cleared.Notes[0], "no page") {
		t.Errorf("a cleared path: %+v, %v", cleared.Page, cleared.Notes)
	}
}

func TestAPageNamesNeitherEngineNorItsWork(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	in := newInitiative(t, s, repo.ID)
	gone := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Gone", Body: "Gone"}}).Item
	call(t, s, op, Request{Op: "delete", ID: gone.ID})
	for text, want := range map[string]string{
		"Built by Engine":                  `"Engine" on line 1 (the word engine)`,
		"Fine\nUse a search engine":        `"engine" on line 2 (the word engine)`,
		"See engine's notes":               `"engine" on line 1 (the word engine)`,
		"Set ENGINE_HOME":                  `"ENGINE" on line 1 (the word engine)`,
		"The search-engine work":           `"search-engine" on line 1 (the word engine)`,
		"Done in " + plan.ID:               `"` + plan.ID + `" on line 1 (a plan)`,
		"See demo-cache-" + task.ID + ".":  `"demo-cache-` + task.ID + `" on line 1 (a task)`,
		"(" + strings.ToUpper(in.ID) + ")": `"` + strings.ToUpper(in.ID) + `" on line 1 (an initiative)`,
		"Once " + gone.ID:                  `"` + gone.ID + `" on line 1 (a plan)`,
	} {
		_, err := s.Execute(op, func() Request { r := setPage(in.ID, 0, "", text); r.Key = Secret(); return r }())
		var p *Problem
		if !errors.As(err, &p) || p.Status != 400 || !strings.Contains(p.Message, want) || !strings.Contains(p.Message, "for people without engine") {
			t.Errorf("%q: %v, want %s and why", text, err, want)
		}
	}
	// An engineer, engines, an ID no work has and a repository's are ordinary words.
	call(t, s, op, setPage(in.ID, 0, "", "Every engineer who tunes engines saw p9999 fall in "+repo.ID))
	many := strings.Repeat("engine\n", maxFound+5)
	_, err := s.Execute(op, func() Request { r := setPage(in.ID, 1, "", many); r.Key = Secret(); return r }())
	if text := problemText(t, err, 400); strings.Count(text, "on line") != maxFound || !strings.HasSuffix(text, "and more") {
		t.Errorf("a refusal of many: %s", text)
	}
}

func TestAPageIsATextFileOfItsRepository(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	for _, path := range []string{"/etc/page.md", "../page.md", "docs/../page.md", "docs//page.md", "docs/", "-page.md", ".github/page.md", "docs/.page.md",
		"docs/my page.md", "docs/$(id).md", "docs/page.sh", "docs/page", "docs/é.md", "docs/a\n.md", strings.Repeat("a", 200) + ".md", "AGENTS.md", "AGENTS.override.md", "docs/README.md", "LICENSE.txt"} {
		reject(t, s, op, setPage(in.ID, 0, path, ""), 400)
	}
	for name, text := range map[string]string{"blank": " \n", "a control character": "a\x1b[31m", "no UTF-8": "a\xff", "too long": strings.Repeat("a", PageBytes)} {
		_ = name
		reject(t, s, op, setPage(in.ID, 0, "", text), 400)
	}
	reject(t, s, op, setPage(in.ID, 0, "", ""), 400)
	reject(t, s, op, Request{Op: OpPageEdit, ID: in.ID}, 400)
	reject(t, s, op, Request{Op: OpPage, ID: in.ID, Change: &InitiativeChange{}}, 400)
	reject(t, s, op, setPage(plan.ID, 0, "a.md", ""), 404)
	call(t, s, op, setPage(in.ID, 0, "docs/2026-12.md", ""))
	call(t, s, op, setPage(in.ID, 0, "docs/Page-1_a.MD", "Text"))
	reject(t, s, op, setPage(other.ID, 0, "docs/Page-1_a.MD", ""), 409)
	call(t, s, op, setPage(in.ID, 0, "docs/new.md", ""))
	call(t, s, op, setPage(other.ID, 0, "docs/Page-1_a.MD", ""))
	reject(t, s, coordinatorActor, setPage(in.ID, 1, "", "Mine"), 403)
}

// ending says of each of tasks whether it is to write the page of its plan's
// initiative, should it start now.
func ending(t *testing.T, s Service, tasks ...Item) string {
	t.Helper()
	var out []string
	inTx(t, s, func(tx *Tx) {
		for _, task := range tasks {
			if id := pageDue(tx, tx.item(task.ID)); id != "" {
				out = append(out, task.ID+" "+id)
			}
		}
	})
	return strings.Join(out, ", ")
}

func TestTheTaskThatEndsAPlanIsToldOfThePage(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	in := newInitiative(t, s, repo.ID)
	state := func(id, to string) {
		storeWrite(t, s, func(tx *Tx) { it := tx.item(id); it.State = to; tx.PutItem(it) })
	}

	// Task delivery: the last task to start, whatever else still runs.
	plan := newPlan(t, s, repo.ID, DeliveryTask)
	one, two := taskAfter(t, s, repo.ID, plan.ID), taskAfter(t, s, repo.ID, plan.ID)
	call(t, s, op, linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative))
	state(one.ID, "running")
	if got := ending(t, s, one, two); got != "" {
		t.Errorf("without a page: %s", got)
	}
	call(t, s, op, setPage(in.ID, 0, "docs/speed.md", ""))
	if got := ending(t, s, one, two); got != "" {
		t.Errorf("with a path and no text: %s", got)
	}
	call(t, s, op, setPage(in.ID, 0, "", "Half the time"))
	if got := ending(t, s, one, two); got != two.ID+" "+in.ID {
		t.Errorf("task delivery: %q", got)
	}
	// A failed task starts again, after this one.
	state(one.ID, "failed")
	if got := ending(t, s, two); got != "" {
		t.Errorf("with a failed task to start again: %s", got)
	}
	state(one.ID, StateCancelled)
	if got := ending(t, s, two); got != two.ID+" "+in.ID {
		t.Errorf("with the other dropped: %q", got)
	}

	// Plan delivery: the acceptance task.
	whole := newPlan(t, s, repo.ID, DeliveryPlan)
	part := taskAfter(t, s, repo.ID, whole.ID)
	last := taskAfter(t, s, repo.ID, whole.ID, part.ID)
	call(t, s, op, linking(whole.ID, InitiativeLink{ID: in.ID}, fieldInitiative))
	if got := ending(t, s, part, last); got != last.ID+" "+in.ID {
		t.Errorf("plan delivery: %q", got)
	}

	// Neither a plan outside the initiative, nor a closed initiative.
	call(t, s, op, linking(plan.ID, InitiativeLink{}, fieldInitiative))
	if got := ending(t, s, two); got != "" {
		t.Errorf("outside the initiative: %s", got)
	}
	state(in.ID, InitiativeClosed)
	if got := ending(t, s, last); got != "" {
		t.Errorf("a closed initiative: %s", got)
	}
}

func TestWhoMayReadAndSetAPage(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in, other := newInitiative(t, s, repo.ID), newInitiative(t, s, repo.ID)
	session, _ := openSession(t, s, in)
	call(t, s, session, setPage(in.ID, 0, "docs/speed.md", "Half the time"))
	call(t, s, session, Request{Op: OpRules, ID: in.ID, Body: "All in docs/speed.md"})
	reject(t, s, session, setPage(other.ID, 0, "docs/other.md", ""), 403)
	reject(t, s, session, Request{Op: OpRules, ID: other.ID, Body: "None"}, 403)
	reject(t, s, session, Request{Op: OpPage, ID: other.ID}, 403)
	for _, name := range []string{OpClose, OpInitiativeReopen} {
		r := Request{Op: name, ID: in.ID}
		if name == OpClose {
			r.Change = &InitiativeChange{Yes: true}
		}
		reject(t, s, session, r, 403)
	}

	call(t, s, op, linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative))
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, itemOf(t, s, plan.ID))
	worker, _ := dispatch(t, s, task)
	if got := pageAt(t, s, worker, in.ID, 0); got.Text != "Half the time\n" || got.Path != "docs/speed.md" {
		t.Errorf("a task of its plan reads %+v", got)
	}
	for _, r := range []Request{setPage(in.ID, 1, "", "Mine"), {Op: OpRules, ID: in.ID, Body: "None"}, {Op: OpClose, ID: in.ID, Change: &InitiativeChange{Yes: true}}, {Op: OpInitiativeReopen, ID: in.ID}} {
		reject(t, s, worker, r, 403)
	}
	reject(t, s, worker, Request{Op: OpPage, ID: other.ID}, 403)
}
