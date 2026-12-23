package control

import (
	"reflect"
	"testing"
)

func TestAnEditKeepsTheFieldsItDoesNotSet(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.CheckAPIKey = keyCheck
	repo, plan := repoPlan(t, s)
	dep := newTask(t, s, repo.ID, plan.ID)
	card := keyedTask(repo.ID, plan.ID, "k")
	card.Body, card.Depends, card.Requires, card.Tier = "Build it", []string{dep.ID}, []string{"docker"}, "deep"
	task := *call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: card}).Item
	edit := func(pin string, item Item, set ...string) {
		t.Helper()
		want := task
		want.Version++
		for _, f := range set {
			switch f {
			case "title":
				want.Title = item.Title
			case "body":
				want.Body = item.Body
			case "depends":
				want.Depends = item.Depends
			case "requires":
				want.Requires = item.Requires
			case "harness":
				want.Harness, want.PinReason = item.Harness, ""
			case "tier":
				want.Tier = item.Tier
			case "api_key_name":
				want.APIKeyName = item.APIKeyName
			}
		}
		call(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, PinReason: pin, Set: set, Item: item})
		task = mustSnapshot(t, s).Items[task.ID]
		want.Created, want.Updated = task.Created, task.Updated
		want.Name = task.Name
		if !reflect.DeepEqual(task, want) {
			t.Fatalf("set %v:\n got %+v\nwant %+v", set, task, want)
		}
	}
	task = mustSnapshot(t, s).Items[task.ID]
	edit("", Item{Title: "Renamed"}, "title")
	edit("", Item{Body: "Build it well"}, "body")
	edit("", Item{Tier: "light"}, "tier")
	edit("", Item{}, "depends", "requires")
	edit("Return to automatic placement", Item{}, "api_key_name", "harness")

	reject(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Set: []string{"title"}}, 400)
	// Once the plan is planned, an edit that drops a card's sections would
	// stop every dispatch of the plan.
	edit("", Item{Body: "Sketch"}, "body")
	plan = approve(t, s, plan)
	call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"})
	reject(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Set: []string{"body"}, Item: Item{Body: "Do X instead"}}, 400)
	edit("", Item{Title: "Renamed again"}, "title")
	edit("", Item{Body: "## Outcome\nWorks\n## Tests\nProve it"}, "body")
	reject(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Set: []string{"state"}, Item: Item{State: "done"}}, 400)
	reject(t, s, op, Request{Op: "say", ID: task.ID, Body: "x", Set: []string{"title"}}, 400)
	reject(t, s, op, Request{Op: "edit", ID: repo.ID, Version: repo.Version, Set: []string{"requires"}}, 400)
}
