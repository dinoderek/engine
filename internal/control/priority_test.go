package control

import (
	"path/filepath"
	"testing"
)

func TestPriorityGuards(t *testing.T) {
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
