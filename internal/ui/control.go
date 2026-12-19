package ui

import (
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
// cancelled one has none.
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

// itemControls is the Controls of a plan or task record. at is a task's
// current attempt, zero when it has none; a plan ignores it.
func itemControls(it control.Item, at control.Attempt) Controls {
	var actions []string
	if it.Kind == "plan" {
		actions = planActions(it.State, it.ApprovedVersion > 0, it.Coordinating)
		// A plan waiting on others is run now, or stopped to drop the wait.
		if len(it.After) > 0 && slices.Equal(actions, []string{actRun}) {
			actions = append(actions, actStop)
		}
	} else {
		actions = taskActions(it.State, it.Held, at)
	}
	if !control.Closed(it.State) && it.Version > 0 {
		actions = append(actions, "priority")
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
