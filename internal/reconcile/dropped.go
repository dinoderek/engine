package reconcile

import (
	"cmp"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// DropStepKind is what the cleanup after a task's drop does next.
type DropStepKind string

// The steps, in order. DropSave and DropRemove are each host's: every host's
// work is on origin before the PR closes, and the PR is settled before any
// worktree goes.
const (
	// DropNone is a task that is not dropped, or cleaned up already.
	DropNone DropStepKind = ""
	// DropWait waits for the release of a stopped or moved session, which
	// pushes its branch and closes its window (releaseMoved).
	DropWait DropStepKind = "wait"
	// DropSave does that for a session that ended otherwise, as by a death.
	DropSave DropStepKind = "save"
	// DropClosePR closes the task's PR.
	DropClosePR DropStepKind = "close-pr"
	// DropRemove removes the worktree and local branch.
	DropRemove DropStepKind = "remove"
	// DropDone has nothing left to do.
	DropDone DropStepKind = "done"
)

// DropStep is one step, and the attempt whose host it is on, the newest the
// task had there. A DropClosePR's is the newest of all, or none.
type DropStep struct {
	Kind DropStepKind
	Run  control.Attempt
}

// NextDropStep is the next step of the cleanup after task's drop, whether or
// not its plan is coordinated. attempts are all of task's; configured says
// whether a host is still in hosts.toml: one that is not is never asked to
// save, only settled by DropRemove.
func NextDropStep(task control.Item, attempts []control.Attempt, configured func(host string) bool) DropStep {
	done := task.Dropped.CleanedUp()
	if task.Kind != "task" || task.State != control.StateCancelled || task.Dropped == nil || done.Done {
		return DropStep{}
	}
	runs := newestRuns(attempts)
	for i, at := range runs {
		if !configured(at.Host) || at.MoveReleased || slices.Contains(done.Saved, at.Host) {
			continue
		}
		// A stopped session that another went on from is no longer released
		// for its stop (control.Tx.UncoordinatedLeft).
		if at.State != "ended" || at.Reason == control.EndMoved || at.Shelved() && i == len(runs)-1 {
			return DropStep{Kind: DropWait, Run: at}
		}
		return DropStep{Kind: DropSave, Run: at}
	}
	if task.PR != "" && !done.PRSettled {
		step := DropStep{Kind: DropClosePR}
		if len(runs) > 0 {
			step.Run = runs[len(runs)-1]
		}
		return step
	}
	for _, at := range runs {
		if !slices.Contains(done.Removed, at.Host) {
			return DropStep{Kind: DropRemove, Run: at}
		}
	}
	return DropStep{Kind: DropDone}
}

// newestRuns are the newest attempt on each host that opened a window there,
// oldest first.
func newestRuns(attempts []control.Attempt) (out []control.Attempt) {
	sorted := slices.SortedFunc(slices.Values(attempts), func(x, y control.Attempt) int {
		return cmp.Compare(control.Number(x.ID), control.Number(y.ID))
	})
	for _, at := range sorted {
		if at.Window == "" {
			continue
		}
		out = append(slices.DeleteFunc(out, func(o control.Attempt) bool { return o.Host == at.Host }), at)
	}
	return out
}
