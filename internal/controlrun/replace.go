package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// Replace applies recovery's restart, move or hold decision d under key,
// the action's key, as a class's Apply does: one control transition
// (control.TransitionOps) that ends the session's execution moved, which
// revokes its credential and keeps the item's state and merge queue place,
// or holds an item whose execution ended. A move goes to any host but the
// old one, on the task's own harness choice: placement picks eligible
// capacity. Later passes release the old window, pushing a task's branch
// first without force, and dispatch the replacement once MoveWait clears,
// from a head that contains the old one's (continuity).
func (c *Coordinator) Replace(d reconcile.Decision, key string) error {
	return c.replaceAt(d, key, "", "")
}

func (c *Coordinator) replaceAt(d reconcile.Decision, key, host, harness string) error {
	ops := map[recovery.Action]string{recovery.Restart: "recovery-restart", recovery.Move: "recovery-move", recovery.Hold: "recovery-hold"}
	op, ok := ops[d.Action]
	if !ok || d.Item == "" {
		return fmt.Errorf("recovery cannot %s %s", d.Action, d.Target.Ref)
	}
	_, err := c.Service.Execute(coordinatorActor, control.Request{Op: op, ID: d.Item, Key: key, Version: d.Version,
		Transition: &control.Transition{Attempt: d.Attempt, Run: d.Run, Host: host, Harness: harness, Reason: clip(d.Reason)}})
	return err
}

// previous is the attempt of at's item just before it, skipping dispatches
// refused for their host's setup, which opened nothing: the move before
// one still holds, unless the operator stopped or moved the refused
// dispatch itself. blind is the newest earlier blind move not yet released.
func previous(tx *control.Tx, at control.Attempt) (prev, blind control.Attempt) {
	for _, o := range tx.AttemptsFor(at.Item) {
		if control.Number(o.ID) >= control.Number(at.ID) {
			continue
		}
		if (o.Reason != control.EndRefused || o.Ending != "") && control.Number(o.ID) > control.Number(prev.ID) {
			prev = o
		}
		if o.Reason == control.EndMoved && o.MovedBlind && !o.MoveReleased {
			blind = o
		}
	}
	return prev, blind
}

// continuity is the commit a task's attempt at must start from a head
// containing, which its host checks before the window opens: after
// recovery's restart or move, the head the old session's release found,
// pushed or kept in its worktree on the same host. Empty when there is none
// to check, as after the operator's move or the session's own.
func continuity(tx *control.Tx, item control.Item, at control.Attempt) string {
	prev, _ := previous(tx, at)
	if item.Kind != "task" || prev.Recovery == "" || prev.Reason != control.EndMoved {
		return ""
	}
	return prev.MoveHead
}

// movedKickoff is what the kickoff adds when at follows a move: the attempt
// just before it ended moved, by the operator, the session of its initiative,
// recovery or its own session. While an
// earlier blind move's window is not yet released, its old session may
// still push to the task's branch, so the new one checks origin's branch
// before each push and asks the operator once it holds commits the new one
// lacks, rather than merging or overwriting them.
func movedKickoff(tx *control.Tx, at control.Attempt) string {
	prev, blind := previous(tx, at)
	text := ""
	switch {
	case prev.Moved() && prev.Recovery != "" && prev.MoveHost == prev.Host && prev.MoveHarness == prev.Harness:
		text = " Engine's recovery restarted this session on host " + prev.Host + ": the session before it was stopped and released first."
	case prev.Moved() && prev.Recovery != "":
		text = " Engine's recovery moved this task here from host " + prev.Host + ": the session there was stopped and released, pushing its commits, first."
	case prev.Moved() && prev.SelfMoved():
		text = " This task's own session moved it here from host " + prev.Host + ": the task's updates say why."
	case prev.Moved():
		text = " " + capital(prev.DirectedBy()) + " moved this task here from host " + prev.Host + "."
	}
	if blind.ID != "" {
		text += " The operator moved it off host " + blind.Host + " while that host could not be reached, so its old session may still be running and pushing to the task's branch. " +
			"Before each push, fetch: if origin's branch has commits your branch lacks, do not merge, rebase over or overwrite them; " +
			"ask the operator (engine ask, class drift) what to keep."
	}
	return text
}
