package control

import (
	"reflect"
	"strings"
	"testing"
)

func TestRepoRequiresEditPreservesIdentity(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	edited := call(t, s, op, Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: Item{Requires: []string{"ios"}}}).Item
	if edited.Version != repo.Version+1 || !reflect.DeepEqual(edited.Requires, []string{"ios"}) ||
		edited.Title != repo.Title || edited.Slug != repo.Slug || edited.Remote != repo.Remote {
		t.Fatalf("edited repository: %+v", edited)
	}
	reject(t, s, op, Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: Item{Requires: []string{"vm"}}}, 409)
	for _, item := range []Item{{Title: "x"}, {Slug: "a/b"}, {Remote: "r"}, {Body: "b"}, {Tier: "deep"}, {Depends: []string{"t1"}}, {PR: "https://example.test/pr/1"}} {
		reject(t, s, op, Request{Op: "edit", ID: repo.ID, Version: edited.Version, Item: item}, 400)
	}
	worker := Actor{Name: "a9", Role: "worker", Attempt: "a9"}
	reject(t, s, worker, Request{Op: "edit", ID: repo.ID, Version: edited.Version, Item: Item{}}, 403)
	cleared := call(t, s, op, Request{Op: "edit", ID: repo.ID, Version: edited.Version, Item: Item{}}).Item
	if len(cleared.Requires) != 0 {
		t.Fatalf("an edit without requires kept %v", cleared.Requires)
	}
}

func TestRequiresAreTheRepositorysThenTheTasksEachOnce(t *testing.T) {
	t.Parallel()
	cases := []struct{ repo, task, want []string }{
		{nil, nil, nil},
		{[]string{"ios"}, nil, []string{"ios"}},
		{nil, []string{"docker"}, []string{"docker"}},
		{[]string{"ios"}, []string{"docker", "ios"}, []string{"ios", "docker"}},
	}
	for _, c := range cases {
		if got := Requires(Item{Requires: c.repo}, Item{Requires: c.task}); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Requires(%v, %v) = %v, want %v", c.repo, c.task, got, c.want)
		}
	}
}

func TestInstructionsAreOnlyForRepositoryWrites(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	item := Item{Title: "Card", Kind: "task", Repo: repo.ID, Plan: plan.ID, Instructions: new("Run the checks.")}
	reject(t, s, op, Request{Op: "create", Item: item}, 400)
	reject(t, s, op, Request{Op: "edit", ID: plan.ID, Version: plan.Version, Item: item}, 400)
	reject(t, s, op, Request{Op: "get", ID: repo.ID, Item: item}, 400)
	edit := Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: Item{Instructions: item.Instructions}}
	reject(t, s, Actor{Name: "a9", Role: "worker", Attempt: "a9"}, edit, 403)
	for _, text := range []string{"bad\x00argument", strings.Repeat("x", maxInstructions+1), strings.Repeat("'", 542)} {
		edit.Item.Instructions = &text
		reject(t, s, op, edit, 400)
	}
	edit.Item.Instructions = new(strings.Repeat("x", maxInstructions))
	call(t, s, op, edit)
	reject(t, s, op, edit, 409)
	edit.Version++
	edit.Item.Instructions = new("  \n")
	if got := call(t, s, op, edit).Item; got.Instructions != nil {
		t.Error("whitespace did not clear instructions")
	}
}
