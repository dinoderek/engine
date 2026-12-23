package control

import (
	"path/filepath"
	"testing"
)

func TestPriorityGuards(t *testing.T) {
	t.Parallel()
	s := Service{Store: openAt(t, filepath.Join(t.TempDir(), "db"))}
	repo, p := repoPlan(t, s)
	r := Request{Op: "priority", ID: p.ID, Version: p.Version, Item: Item{Priority: "P0"}}
	reject(t, s, Actor{Role: "coordinator"}, r, 403)
	r.Version++
	reject(t, s, op, r, 409)
	r.Version = p.Version
	for _, bad := range []string{"", "P3", "inherit"} {
		r.Item.Priority = bad
		reject(t, s, op, r, 400)
	}
	r.ID, r.Version, r.Item.Priority = repo.ID, repo.Version, "P1"
	reject(t, s, op, r, 400)
}

func TestPriorityOrEditCannotInvalidateALaunchRefusal(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinatedDispatch(t, s)
	version, err := s.CheckDispatch(task.ID, at.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Op: "priority", ID: task.ID, Version: version, Item: Item{Priority: "P0"}}
	reject(t, s, op, r, 409)
	edit := Request{Op: "edit", ID: task.ID, Version: version, Set: []string{"title"}, Item: Item{Title: "Edited"}}
	reject(t, s, op, edit, 409)
	got := refuse(t, s, Refusal{Attempt: at.ID, Version: version, Cause: "transient", Reason: "busy"})
	if got.Launching || got.Unresolved {
		t.Fatal(got)
	}
	updated := call(t, s, op, r).Item
	if updated.Priority != "P0" || updated.Attempt != at.ID {
		t.Fatal(updated)
	}
	edit.Version = updated.Version
	if edited := call(t, s, op, edit).Item; edited.Title != "Edited" || edited.Attempt != at.ID {
		t.Fatal(edited)
	}
}
