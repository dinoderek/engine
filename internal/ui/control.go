package ui

import (
	"cmp"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// Action names, one per control the page can offer. Each is a write route
// (writeRoutes); the page knows its wording and whether it confirms.
const (
	actApprove          = "approve"
	actRun              = "run"
	actStop             = "stop"
	actTaskStop         = "task-stop"
	actMove             = "move"
	actResume           = "resume"
	actRetry            = "retry"
	actCompleteExternal = "complete-external"
	actDrop             = "drop"
	actDelete           = "delete"
	actReopen           = "reopen"
	actRestore          = "restore"
)

// Controls is what the page needs to offer an item's operator actions: the
// version it read, which the versioned writes send back, and the actions the
// item's state allows. The control server still decides every write.
type Controls struct {
	Priority string   `json:"priority,omitempty"`
	Version  int      `json:"version"`
	Actions  []string `json:"actions"`
}

// planActions are the writes a plan's stored state allows (control.Item.State,
// not the derived status): a prepared plan is approved, an approved one that
// is not coordinating is run, a coordinating one is stopped, a done or
// dropped one has none.
func planActions(state string, approved, coordinating bool) []string {
	switch {
	case state == "prepare":
		return []string{actApprove}
	case control.Closed(state) || !approved:
		return []string{}
	case coordinating:
		return []string{actStop}
	default:
		return []string{actRun}
	}
}

// taskActions are the writes a task's state and current attempt allow (at
// is zero when it has none). A running, in-review or needs-human task whose
// session has started can be stopped; one whose dispatch its host refused
// (control.RefusedDispatch) can be stopped or moved; one whose launch is in
// flight neither. A held task, which is todo, can be resumed; a failed one
// retried; a todo or failed one with no unended attempt can be completed by
// hand.
func taskActions(state string, held bool, at control.Attempt) []string {
	out := []string{}
	switch state {
	case "running", "in-review", "needs-human":
		switch {
		case control.RefusedDispatch(at):
			out = append(out, actTaskStop, actMove)
		case at.State != "" && at.State != "dispatching" && at.State != "ended":
			out = append(out, actTaskStop)
		}
	case "todo":
		if held {
			out = append(out, actResume)
		}
	case "failed":
		out = append(out, actRetry)
	}
	if (state == "todo" || state == "failed") && (at.State == "" || at.State == "ended") {
		out = append(out, actCompleteExternal)
	}
	return out
}

// surroundings are what an item's own record does not say of whether it can be
// dropped, deleted or brought back: a task's Plan, and, of a plan, whether it
// holds Merged work.
type surroundings struct {
	Plan   control.Item
	Merged bool
}

// holdsMerged reports whether one of a plan's tasks is done or on its branch.
func holdsMerged(plan string, items []control.Item) bool {
	return slices.ContainsFunc(items, func(t control.Item) bool {
		return t.Kind == "task" && t.Plan == plan && (t.State == "done" || t.Integrated != nil)
	})
}

// lifecycleActions are the changes of docs/changing-work.md that it allows. An
// open item is dropped or deleted, a dropped one, or one whose drop waits,
// reopened, and a deleted one only restored. Merged work is not deleted (nor
// work synced onto its plan's branch, which only the server knows), and a
// task comes back by itself only into a plan that is open: a one-shot's
// changes with its plan.
func lifecycleActions(it control.Item, around surroundings) []string {
	plan := around.Plan
	alone := it.Kind == "task" && !plan.OneShot
	deletable := !around.Merged && it.Integrated == nil
	var out []string
	switch {
	case it.Deleted != nil:
		if !alone || plan.Deleted == nil {
			out = append(out, actRestore)
		}
		return out
	case it.State == "done":
		return nil
	case it.State == control.StateCancelled || it.Dropped != nil:
		if !alone || !control.Closed(plan.State) && plan.Dropped == nil {
			out = append(out, actReopen)
		}
		// A drop that waits may still become a delete.
		deletable = deletable && (it.State == control.StateCancelled || !it.Dropped.Delete)
	case it.OneShot && around.Merged:
		// Its work is done: a run finishes it.
	default:
		out = append(out, actDrop)
	}
	if deletable {
		out = append(out, actDelete)
	}
	return out
}

// shownState is where an item stands as the page shows it: its state, or its
// status when it has one, with a drop that waits, or that it is deleted.
func shownState(it control.Item) string {
	state := cmp.Or(it.Status, it.State)
	switch {
	case it.Deleted != nil:
		return stateDeleted
	case it.Dropped != nil && it.Dropped.Pending && it.Dropped.Delete:
		return state + " (to be deleted)"
	case it.Dropped != nil && it.Dropped.Pending:
		return state + " (to be dropped)"
	}
	return state
}

// itemControls is the Controls of a plan or task record. at is a task's
// current attempt, zero when it has none; a plan ignores it.
func itemControls(it control.Item, at control.Attempt, around surroundings) Controls {
	var actions []string
	if it.Kind == "plan" {
		actions = planActions(it.State, it.ApprovedVersion > 0, it.Coordinating)
		if it.Initiative != nil && it.Initiative.Idea {
			actions = slices.DeleteFunc(actions, func(a string) bool { return a == actApprove })
		}
		// A plan waiting on others is run now, or stopped to drop the wait.
		if len(it.After) > 0 && slices.Equal(actions, []string{actRun}) {
			actions = append(actions, actStop)
		}
		if it.Dropped != nil {
			// It is neither run nor stopped while its drop waits.
			actions = slices.DeleteFunc(actions, func(a string) bool { return a == actRun || a == actStop })
		}
	} else {
		actions = taskActions(it.State, it.Held, at)
	}
	if !control.Closed(it.State) && it.Version > 0 {
		actions = append(actions, "priority")
	}
	if it.Version > 0 {
		actions = append(actions, lifecycleActions(it, around)...)
	}
	return Controls{Priority: it.Priority, Version: it.Version, Actions: actions}
}

// currentAttempt is the attempt id among attempts, zero when none is.
func currentAttempt(attempts []control.Attempt, id string) control.Attempt {
	for _, at := range attempts {
		if at.ID == id {
			return at
		}
	}
	return control.Attempt{}
}
