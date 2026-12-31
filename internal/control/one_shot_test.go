package control

import (
	"strings"
	"testing"
)

func TestWorkNames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ short, word, want string }{
		{"", "", "os123456-t9"}, {"os", "", "os-t9"}, {"", "test", "os123456-test-t9"}, {"os", "go2", "os-go2-t9"},
	} {
		got := WorkName(Item{Slug: "team/O.S-1234567", Short: tc.short}, Item{ID: "t9", Word: tc.word})
		if got != tc.want || WorkID(strings.ToUpper(got)) != "t9" {
			t.Fatal(got)
		}
	}
}

func TestOneShotAuthorizationAndRollback(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	for _, a := range []Actor{w.worker, coordinatorActor} {
		for _, operation := range []string{"do", "repo-short"} {
			reject(t, w.s, a, Request{Op: operation}, 403)
		}
	}
	reject(t, w.s, coordinatorActor, Request{Op: "task-cancel"}, 403)
	reject(t, w.s, op, Request{Op: "task-cancel", ID: w.plan.ID}, 400)
	reject(t, w.s, op, Request{Op: "cancel", ID: w.idle.ID}, 400)
	for _, body := range []string{"## Outcome\nWorks", "## Tests\nCheck it"} {
		reject(t, w.s, op, Request{Op: "do", Item: Item{Repo: w.repo.ID, Title: "No", Body: body}}, 400)
	}
	for _, bad := range []string{"a", "BAD", "a-b", "12345678901234567"} {
		reject(t, w.s, op, Request{Op: "create", Item: Item{Repo: w.repo.ID, Kind: "plan", Title: "No", Word: bad}}, 400)
		reject(t, w.s, op, Request{Op: "repo-short", ID: w.repo.ID, Version: w.repo.Version, Item: Item{Short: bad}}, 400)
	}
	reject(t, w.s, op, Request{Op: "do", Item: Item{Repo: w.repo.ID, Title: "No", Body: w.idle.Body, After: []string{"p999"}}}, 400)
	if got := call(t, w.s, op, Request{Op: "list", State: "plan"}); len(got.Items) != 1 {
		t.Fatal(got.Items)
	}
}

func TestOneShotWaitAndCancel(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, p := repoPlan(t, s)
	if p.Word != "" || p.Name != "demo-"+p.ID {
		t.Fatal(p)
	}
	r := Request{Op: "do", Key: "once", Item: Item{Repo: "DEMO", Title: "Wait", Word: "test", After: []string{strings.ToUpper(p.Name)}, Body: "## Outcome\nWorks\n## Tests\nCheck it"}}
	task := call(t, s, op, r).Item
	r.Item.After = []string{p.ID}
	r.Item.Repo = repo.ID
	if replay := call(t, s, op, r).Item; replay.ID != task.ID {
		t.Fatal(replay)
	}
	plan := call(t, s, op, Request{Op: "get", ID: task.Plan}).Item
	if plan.Coordinating || !plan.OneShot || len(plan.After) != 1 || plan.After[0] != p.ID || len(plan.AfterNames) != 1 || plan.AfterNames[0] != p.Name {
		t.Fatal(plan)
	}
	reject(t, s, op, Request{Op: "get", ID: "wrong-" + task.ID}, 400)
	reject(t, s, op, Request{Op: "get", ID: "demo-t999"}, 404)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Title: "Extra", Repo: repo.ID, Plan: plan.Name}}, 400)
	edited := call(t, s, op, Request{Op: "edit", ID: task.Name, Version: task.Version, Item: Item{Title: "Updated", Word: "other", Body: r.Item.Body}}).Item
	if edited.Word != "test" {
		t.Fatal(edited)
	}
	reject(t, s, op, Request{Op: "task-cancel", ID: task.Name, Version: task.Version}, 409)
	cancelled := call(t, s, op, Request{Op: "task-cancel", ID: task.Name, Version: edited.Version}).Item
	if cancelled.State != StateCancelled || call(t, s, op, Request{Op: "get", ID: plan.Name}).Item.State != StateCancelled {
		t.Fatal(cancelled)
	}
}

func TestShortNameChangesOnlyReads(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, p := repoPlan(t, s)
	other := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Slug: "team/other", Title: "Other", Remote: "remote"}}).Item
	reject(t, s, op, Request{Op: "repo-short", ID: repo.ID, Version: repo.Version, Item: Item{Short: "other"}}, 409)
	call(t, s, op, Request{Op: "repo-short", ID: repo.ID, Version: repo.Version, Item: Item{Short: "abc"}})
	reject(t, s, op, Request{Op: "repo-short", ID: other.ID, Version: other.Version, Item: Item{Short: "abc"}}, 409)
	_, err := s.Execute(op, Request{Op: "get", ID: p.Name})
	if err == nil || !strings.Contains(err.Error(), "abc-"+p.ID) {
		t.Fatal(err)
	}
	if got := call(t, s, op, Request{Op: "updates", ID: strings.ToUpper(p.ID)}).Updates[0].Snapshot.Name; got != "abc-"+p.ID {
		t.Fatal(got)
	}
	edit(t, s.Store, func(tx *Tx) {
		if tx.item(p.ID).Name != "" {
			t.Error("name persisted")
		}
	})
}

func TestOneShotPlanAttentionNamesTheTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	task := call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "Check", Body: "## Outcome\nDone\n## Tests\nVerify"}}).Item
	call(t, s, op, Request{Op: "ask", ID: task.Plan, Body: "Continue?"})
	summary := call(t, s, op, Request{Op: "summary"}).Summary
	if len(summary.Attention) != 1 || summary.Attention[0].Target != task.Name {
		t.Fatal(summary)
	}
	view := call(t, s, op, Request{Op: "overview"})
	if len(view.Updates) != 1 || view.Updates[0].Snapshot.DisplayName != task.Name {
		t.Fatal(view.Updates)
	}
	for _, item := range view.Items {
		if item.ID == task.Plan && item.DisplayTask == task.ID {
			return
		}
	}
	t.Fatal("missing one-shot task in overview")
}

func TestReservedRepositoryIDsAndQueuePlanNames(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, p := repoPlan(t, s)
	reject(t, s, op, Request{Op: "repo-short", ID: repo.ID, Version: repo.Version, Item: Item{Short: "r3"}}, 409)
	next := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Slug: "team/r4", Title: "Test", Remote: "remote"}}).Item
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: "r4", Title: "Unknown"}}, 400)
	other := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Slug: "team/different", Title: "Another", Remote: "remote"}}).Item
	if other.ID != "r4" || call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: "r4", Title: "New"}}).Item.Repo != other.ID {
		t.Fatal(other)
	}
	call(t, s, op, Request{Op: "repo-short", ID: next.ID, Version: next.Version, Item: Item{Short: p.ID}})
	edit(t, s.Store, func(tx *Tx) { tx.PutQueueEntry(QueueEntry{Task: "t85", Repo: next.ID, Phase: QueueCheck}) })
	for _, ref := range []string{p.ID, strings.ToUpper(p.ID), strings.ToUpper(p.Name)} {
		if got := call(t, s, op, Request{Op: "merge-queue", ID: ref}); len(got.Queue) != 0 {
			t.Fatal(ref, got.Queue)
		}
	}
	reject(t, s, op, Request{Op: "merge-queue", ID: "wrong-" + p.ID}, 400)
}

func TestDashboardReferencesToOneShot(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, p := repoPlan(t, s)
	task := newTask(t, s, repo.ID, p.ID)
	one := call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "Index", Word: "test", Body: task.Body}}).Item
	edit(t, s.Store, func(tx *Tx) {
		it := tx.item(task.ID)
		it.Depends = []string{one.ID}
		tx.PutItem(it)
		plan := tx.item(p.ID)
		plan.Coordinating = true
		tx.PutItem(plan)
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Target: task.ID, Cause: "session-stalled", Class: "session"}, Escalated: s.now()})
	})
	if got := call(t, s, op, Request{Op: "summary"}).Summary.Attention[0].Target; got != strings.TrimSpace(task.Name+" "+task.Title) {
		t.Fatal(got)
	}
	for _, it := range call(t, s, op, Request{Op: "plan-detail", ID: p.ID}).Items {
		if it.ID == one.ID && it.Managed {
			return
		}
	}
	t.Fatal("missing one-shot prerequisite")
}

func TestPunctuationOnlyRepositoryName(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Test", Slug: "team/___", Remote: "git@example.test:team/___.git"}}).Item
	plan := call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Index", Word: "test", Body: "Agreed"}}).Item
	if plan.Name != repo.ID+"-test-"+plan.ID || call(t, s, op, Request{Op: "get", ID: plan.Name}).Item.ID != plan.ID {
		t.Fatal(plan.Name)
	}
}
