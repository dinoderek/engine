package ui

import (
	"context"
	"net/http"

	"github.com/dinoderek/engine/internal/control"
)

// Preview is what a drop or a delete would do, a sentence each, as the
// confirmation shows it.
type Preview struct {
	Effects []string `json:"effects"`
}

// preview reads what the drop or delete named by the query would do. The
// server refuses it as it would the change.
func (u *upstream) preview(w http.ResponseWriter, r *http.Request) {
	id, change := r.PathValue("id"), r.URL.Query().Get("change")
	switch {
	case !panelItem(id):
		reply(w, 404, Envelope{Error: "unknown item"})
		return
	case change != actDrop && change != actDelete:
		reply(w, 400, Envelope{Error: "a preview is of a drop or a delete"})
		return
	}
	env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
		got, err := u.call(ctx, control.Request{Op: control.OpChangePreview, ID: id, State: change})
		return Preview{Effects: append([]string{}, got.Effects...)}, err
	})
	reply(w, status, env)
}

// deletedFrom loads the list of deleted plans and tasks. A cached plan list
// says nothing of them, so they are always read.
func (u *upstream) deletedFrom(ctx context.Context, repos []control.Item, f Filter) (Envelope, int) {
	env, status := u.view(ctx, stateDeleted, func(ctx context.Context) (any, error) {
		got, err := u.call(ctx, control.Request{Op: control.OpDeleted})
		return got.Items, err
	})
	if items, ok := env.Data.([]control.Item); ok {
		env.Data = deletedList(repos, items, f)
	}
	return env, status
}

// around reads what an item's lifecycle actions depend on beyond its record:
// the plan of a dropped or deleted task, and the tasks of a plan that could
// be deleted.
func (u *upstream) around(ctx context.Context, it control.Item) (surroundings, error) {
	switch {
	case it.Kind == "task" && (it.Dropped != nil || it.Deleted != nil || it.State == control.StateCancelled):
		got, err := u.call(ctx, control.Request{Op: "get", ID: it.Plan})
		if err != nil || got.Item == nil {
			return surroundings{}, err
		}
		return surroundings{Plan: *got.Item}, nil
	case it.Kind == "plan" && it.State != "done" && it.Deleted == nil:
		got, err := u.call(ctx, control.Request{Op: "list", State: "task", ID: it.ID})
		return surroundings{Merged: holdsMerged(it.ID, got.Items)}, err
	}
	return surroundings{}, nil
}
