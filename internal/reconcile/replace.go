package reconcile

import (
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// MoveWait says why t's next dispatch waits after its current attempt
// ended moved, or is empty when it may be placed. A window a moved attempt
// left is released first (Strays). After the operator's move, the dispatch
// waits for an unread old host to answer, unless the move was blind or the
// window is released. After recovery's restart or move
// (control.Attempt.Recovery), which is never blind, it waits until the old
// session's release is recorded, however long its host goes unread or if
// it leaves hosts.toml; and a move to another host waits for good when that
// release left work origin lacks, or reported no head to check the resume
// against, as the resume there could start without that work: there is then
// one writer, carrying its predecessor's work on. After the operator's stop,
// or a wait on another task, it waits for the recorded release alike, which
// comes only once origin has its commits; uncommitted changes are resumed on
// their own host (want). A stop still holds it so when only dispatches its
// host refused have followed.
func (v View) MoveWait(t Item) string {
	if len(t.Strays) > 0 {
		return fmt.Sprintf("its old session's window on host %s is not yet released", t.Strays[0].Attempt.Host)
	}
	at := t.Current
	if t.StrayUnknown && t.Moved.Reason == control.EndStopped && !t.Moved.MoveReleased {
		return unreadWait(t.Moved)
	}
	if at.Reason != control.EndMoved && !at.Shelved() {
		return ""
	}
	h, configured := v.Fleet.Host(at.Host)
	unread := configured && (h.Unreachable != "" || h.Status.RunsError != "")
	if at.Shelved() {
		return releaseWait(at, configured, unread)
	}
	if at.Recovery != "" {
		return recoveryWait(at, configured, unread)
	}
	if at.MovedBlind || at.MoveReleased || !unread {
		return ""
	}
	return unreadWait(at)
}

// recoveryWait is MoveWait for an attempt recovery ended moved, whose old
// host is configured and unread as given.
func recoveryWait(at control.Attempt, configured, unread bool) string {
	elsewhere := at.MoveHost != at.Host
	switch {
	case at.MoveReleased && at.MoveLeft != "" && elsewhere:
		return fmt.Sprintf("its old session on host %s left work origin lacks (%s), which a resume elsewhere would start without", at.Host, at.MoveLeft)
	case at.MoveReleased && at.MoveHead == "" && elsewhere:
		return headlessWait(at)
	}
	return releaseWait(at, configured, unread)
}

// releaseWait is the wait until the release of at's session is recorded, or
// is empty once it is.
func releaseWait(at control.Attempt, configured, unread bool) string {
	switch {
	case at.MoveReleased:
		return ""
	case unread:
		return unreadWait(at)
	case !configured:
		return goneWait(at)
	}
	return pendingWait(at)
}

// pendingWait is the wait for a read host to release recovery's moved
// session, or a stopped or waiting task's.
func pendingWait(at control.Attempt) string {
	return fmt.Sprintf("its old session on host %s is not yet released", at.Host)
}

// unreadWait is the wait for at's unread host.
func unreadWait(at control.Attempt) string {
	return fmt.Sprintf("host %s, which could not be read, has not released its old session", at.Host)
}

// goneWait is the wait for at's host, gone from hosts.toml before it
// released recovery's move.
func goneWait(at control.Attempt) string {
	return fmt.Sprintf("host %s is no longer in hosts.toml, so nothing shows its old session stopped", at.Host)
}

// headlessWait is the wait for a release of recovery's move that reported
// no branch head, as an engine predating it does: the resume elsewhere
// could not check that it carries the old session's work on.
func headlessWait(at control.Attempt) string {
	return fmt.Sprintf("releasing its old session on host %s reported no branch head, so a resume elsewhere could not check it keeps that work "+
		"(engine setup --host %s updates the host for later moves)", at.Host, at.Host)
}

// noticedWait reports whether MoveWait's why, for t, is told to the
// operator as it starts: one that lasts until a host or the operator acts,
// such as a release still pending with no old window left to release (its
// run record gone). Work left behind is told as the release finds it.
func noticedWait(t Item, why string) bool {
	at := t.Current
	return why == unreadWait(at) || (at.Recovery != "" || at.Shelved()) && slices.Contains([]string{goneWait(at), headlessWait(at), pendingWait(at)}, why)
}

// recheckReplace is Recheck's check of a restart, move or hold of item
// target d.Item: the item is not held; a restart or move replaces its
// running session, or after a death places its next dispatch, a planner's
// only in place, where a replacement can launch (landing); a hold follows
// an execution that ended.
func (v View) recheckReplace(d Decision) string {
	it, _ := v.recoveryItem(d.Item)
	at := it.Current
	switch {
	case !replaces(d.Action) || d.Class == recovery.Limit && d.Action == recovery.Move:
		return ""
	case it.Held:
		return fmt.Sprintf("%s is held", d.Item)
	case d.Action == recovery.Hold && at.ID != "" && at.State != "ended":
		return fmt.Sprintf("%s's execution %s is still %s: a hold never stops a session", d.Item, at.ID, at.State)
	case d.Action == recovery.Hold:
		return ""
	case it.Kind == "plan" && d.Action == recovery.Move:
		return fmt.Sprintf("%s's planner restarts in place, never moves", d.Item)
	case at.State == "ended" && d.Class == recovery.Death:
		// After a death, a restart or move places the next dispatch.
		return v.landing(it, d.Action)
	case at.State != "running" || at.Window == "":
		return fmt.Sprintf("%s has no running session to replace", d.Item)
	}
	return v.landing(it, d.Action)
}

// landing says why no replacement of it could launch after action, or is
// empty. A task's is placement's own verdict on a host that answered,
// slots aside, so a placement wait (a usage limit, a launch refused
// lately, a readiness probe not yet answered) counts as not taking it:
// a restart on its host and harness, a move on any other host and any
// harness its dispatch may take. A planner's restart needs its host
// answered, unpaused and running its harness, signed in. Recovery never
// ends a session that nothing could replace.
func (v View) landing(it Item, action recovery.Action) string {
	at := it.Current
	if it.Kind == "plan" {
		h, ok := v.Fleet.Host(at.Host)
		if !ok || h.Unreachable != "" || h.launchPaused("") || !slices.Contains(h.Harnesses, at.Harness) || h.SignedOut(at.Harness) {
			return fmt.Sprintf("host %s cannot take %s's restart", at.Host, it.ID)
		}
		return ""
	}
	w := want(it)
	names := []string{at.Harness}
	if action == recovery.Move {
		w.Avoid = at.Host
		names, _, _ = v.Fleet.harnesses(w, v.Fleet.Running())
	} else {
		w.Host, w.Harness = at.Host, at.Harness
	}
	for _, name := range names {
		fits, _, _, _ := v.Fleet.fits(w, name, map[pair]bool{})
		if slices.ContainsFunc(fits, func(h HostLoad) bool { return h.Unreachable == "" }) {
			return ""
		}
	}
	if action == recovery.Move {
		return fmt.Sprintf("no other host can take %s", it.ID)
	}
	return fmt.Sprintf("host %s cannot take %s's restart", at.Host, it.ID)
}

// replaces reports whether action a restarts, moves or holds its target.
func replaces(a recovery.Action) bool {
	return slices.Contains([]recovery.Action{recovery.Restart, recovery.Move, recovery.Hold}, a)
}

// Replaced reports whether recovery's restart, move or hold a of item
// target has taken effect in v, and what it found either way: a hold holds
// the item; a restart or move has a newer execution running, on the old
// host for a restart and elsewhere for a move. A class's Verified uses it
// for these actions.
func (v View) Replaced(target string, a control.RecoveryAction) (bool, string) {
	it, ok := v.recoveryItem(target)
	if !ok {
		return false, target + " is no longer in the plan"
	}
	at := it.Current
	if recovery.Action(a.Action) == recovery.Hold {
		if it.Held && it.HeldBy == control.HeldByRecovery {
			return true, target + " is held"
		}
		return false, target + " is not held"
	}
	if control.Number(at.ID) <= control.Number(a.Seen.Attempt) || at.State != "running" || at.Window == "" {
		if why := v.MoveWait(it); why != "" {
			return false, target + " waits: " + why
		}
		return false, target + " has no new session running yet"
	}
	same := at.Host == a.Seen.Host
	if same != (recovery.Action(a.Action) == recovery.Restart) {
		return false, fmt.Sprintf("%s runs again as %s, but on host %s", target, at.ID, at.Host)
	}
	return true, fmt.Sprintf("%s runs again as %s on host %s", target, at.ID, at.Host)
}
