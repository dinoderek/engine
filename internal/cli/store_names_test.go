package cli

import (
	"cmp"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func expectLegacyNames(r *control.Response) {
	set := func(i *control.Item) {
		if i != nil && (i.Kind == "plan" || i.Kind == "task") {
			i.Name = "demo-" + i.ID
		}
	}
	set(r.Item)
	for i := range r.Items {
		set(&r.Items[i])
	}
	for i := range r.Sessions {
		r.Sessions[i].Name = "demo-" + r.Sessions[i].Item
		if row := r.Sessions[i]; row.Kind == "task" {
			r.Sessions[i].PlanName = "demo-" + row.Plan
		}
	}
}

// normalized is r with its snapshots slimmed and its items by ID.
func normalized(r control.Response) control.Response {
	for i, u := range r.Updates {
		if s := u.Snapshot; s != nil {
			r.Updates[i].Snapshot = &control.Item{ID: s.ID, Kind: s.Kind, Version: s.Version, Title: s.Title, State: s.State}
		}
	}
	slices.SortStableFunc(r.Items, func(a, b control.Item) int { return cmp.Compare(control.Number(a.ID), control.Number(b.ID)) })
	// A plan's creation and last update came after the recording.
	for i := range r.Items {
		r.Items[i].Created, r.Items[i].Updated = time.Time{}, time.Time{}
	}
	if r.Item != nil {
		it := *r.Item
		it.Created, it.Updated = time.Time{}, time.Time{}
		r.Item = &it
	}
	return r
}
