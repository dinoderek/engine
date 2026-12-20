package control

import (
	"context"
	"testing"
)

func TestOperatorCardPinDecisionsAreRequiredAndRecorded(t *testing.T) {
	for _, kind := range []string{"plan", "task"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, plan := repoPlan(t, s)
			card := Item{Kind: kind, Repo: repo.ID, Title: "Use explicit placement"}
			if kind == "task" {
				card.Plan = plan.ID
			}
			create := Request{Op: "create", Item: card}
			plain := call(t, s, op, create).Item
			if plain.Harness != "" || plain.PinReason != "" {
				t.Fatalf("default card = %+v", plain)
			}
			create.Item.Harness = "codex"
			reject(t, s, op, create, 400)
			create.PinReason = "  Use the operator's designated backend  "
			pinned := call(t, s, op, create)
			if pinned.Item.Harness != "codex" || pinned.Item.PinReason != "Use the operator's designated backend" {
				t.Fatalf("pinned card = %+v", pinned.Item)
			}
			edit := Request{Op: "edit", ID: pinned.Item.ID, Version: pinned.Item.Version, Item: create.Item}
			edit.Item.Title = "Refine scope"
			kept := call(t, s, op, edit).Item
			if kept.Harness != "codex" || kept.PinReason != pinned.Item.PinReason {
				t.Fatalf("ordinary edit lost the pin decision: %+v", kept)
			}
			edit.Version, edit.Item.Harness = kept.Version, "claude"
			edit.PinReason = " \t "
			reject(t, s, op, edit, 400)
			edit.Key, edit.PinReason = "replace-pin", "Operator selected the other backend"
			changed := call(t, s, op, edit).Item
			if replay := call(t, s, op, edit).Item; replay.Version != changed.Version {
				t.Fatalf("retry duplicated the pin change: %+v", replay)
			}
			edit.Key, edit.Version, edit.Item.Harness, edit.PinReason = "", changed.Version, "", ""
			reject(t, s, op, edit, 400)
			edit.PinReason = "Return to fleet placement"
			cleared := call(t, s, op, edit).Item
			if cleared.Harness != "" || cleared.PinReason != "" {
				t.Fatalf("cleared card = %+v", cleared)
			}
			assertPinHistory(t, s, cleared.ID)
		})
	}
}

func assertPinHistory(t *testing.T, s Service, id string) {
	t.Helper()
	updates := call(t, s, op, Request{Op: "updates", ID: id}).Updates
	wants := []PinDecision{
		{Harness: "codex", Reason: "Use the operator's designated backend"},
		{Harness: "claude", Reason: "Operator selected the other backend"},
		{Reason: "Return to fleet placement"},
	}
	i := 0
	for _, update := range updates {
		if update.Pin == nil {
			continue
		}
		if i >= len(wants) || *update.Pin != wants[i] || update.Author != op.Name {
			t.Fatalf("unexpected pin decision: %+v, by %s", update.Pin, update.Author)
		}
		i++
	}
	if i != len(wants) {
		t.Fatalf("history records %d pin decisions, want %d", i, len(wants))
	}
}

func TestPlannerCanKeepButCannotSetOrClearACardPin(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := coordinatedPlan(t, s)
	worker, launchedPlan := dispatch(t, s, plan)
	launched(t, s, launchedPlan.Attempt.ID)
	card := Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Build"}
	create := Request{Op: "create", Item: card}
	item := call(t, s, worker, create).Item
	create.Item.Harness, create.PinReason = "codex", "A planner-supplied reason"
	reject(t, s, worker, create, 403)
	edit := Request{Op: "edit", ID: item.ID, Version: item.Version, Item: create.Item, PinReason: create.PinReason}
	reject(t, s, worker, edit, 403)
	edit.PinReason = "Operator preference"
	pinned := call(t, s, op, edit).Item
	edit.Version, edit.PinReason, edit.Item.Title = pinned.Version, "", "Preserve the operator's pin"
	kept := call(t, s, worker, edit).Item
	if kept.PinReason != pinned.PinReason {
		t.Fatalf("planner edit lost the reason: %+v", kept)
	}
	edit.Version, edit.PinReason, edit.Item.Harness = kept.Version, "A planner wants to unpin", ""
	reject(t, s, worker, edit, 403)
}

func TestLegacyPinsCanBeKeptWithoutInventingAReason(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	task.Harness = "codex"
	if err := s.Store.Write(context.Background(), func(tx *Tx) error {
		tx.PutItem(task)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	edit := Request{Op: "edit", ID: task.ID, Version: task.Version, Item: task}
	edit.Item.Title = "Edit a legacy card"
	got := call(t, s, op, edit).Item
	if got.Harness != "codex" || got.PinReason != "" {
		t.Fatalf("legacy pin = %+v", got)
	}
	reject(t, s, op, Request{Op: "get", ID: got.ID, PinReason: "Misplaced reason"}, 400)
	edit.Version, edit.PinReason = got.Version, "A reason without a pin change"
	reject(t, s, op, edit, 400)
}
