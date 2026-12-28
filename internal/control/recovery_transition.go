package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// TransitionOps are recovery's transitions of an item's execution: a
// restart in place, a move, and a hold; and of a host: its own pause and
// lifting it (host_recovery.go). Only the coordinator runs them, in
// process, each under its recovery action's key as its request key, so
// applying an action again replays its first answer. None waives what the
// operator's own paths require: an unread host is refused, never moved
// blind, and the operator's stop, move, pause and resume are unchanged.
var TransitionOps = append([]string{"recovery-restart", "recovery-move", "recovery-hold"}, hostOps...)

// HeldByRecovery is Item.HeldBy for a hold recovery set (recovery-hold), and
// HeldBySession for a stop a session made with no word from the operator.
const (
	HeldByRecovery = "recovery"
	HeldBySession  = "session"
)

// ReasonUnread refuses a restart or move of a session on a host the latest
// pass did not read: nothing shows the old session can be stopped, and
// recovery never moves blind.
const ReasonUnread = "recovery-unread"

// Transition is a recovery transition's fields: the execution the decision
// saw (Attempt, Run), a move's destination (Host, empty for any host but
// the old one; Harness, empty for the task's own choice), and why, as the
// update records it. A host's pause or lift names the incident it is for
// (Pause) instead of an execution.
type Transition struct {
	Attempt string         `json:"attempt"`
	Run     string         `json:"run,omitempty"`
	Host    string         `json:"host,omitempty"`
	Harness string         `json:"harness,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Pause   *RecoveryPause `json:"pause,omitempty"`
}

// transitionField refuses a transition on any other operation, and a
// transition by anyone but the coordinator or without its fields.
func transitionField(a Actor, r Request) error {
	ours := slices.Contains(TransitionOps, r.Op)
	switch {
	case ours && a.Role != "coordinator":
		return problem(403, "only the coordinator applies recovery transitions")
	case ours && r.Transition == nil:
		return problem(400, "%s takes a transition", r.Op)
	case ours && r.Transition.Attempt == "" && !slices.Contains(hostOps, r.Op):
		return problem(400, "%s names the execution it replaces", r.Op)
	case !ours && r.Transition != nil:
		return problem(400, "only the recovery transitions take a transition")
	}
	return nil
}

// recoveryTransition runs one recovery transition on the item r names.
func (s Service) recoveryTransition(tx *Tx, a Actor, r Request) (Response, error) {
	if err := bounded("reason", r.Transition.Reason); err != nil {
		return Response{}, err
	}
	if slices.Contains(hostOps, r.Op) {
		return s.recoveryHostPause(tx, r)
	}
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" && item.Kind != "plan" {
		return Response{}, problem(404, "unknown task or plan")
	}
	if r.Op == "recovery-hold" {
		return s.recoveryHold(tx, a, r, item)
	}
	at, err := s.replaceable(tx, item, r)
	if err != nil {
		return Response{}, err
	}
	in := *r.Transition
	if at.State != "ended" {
		at.Ended = s.now()
	}
	at.State, at.Reason, at.Recovery, at.MovedBlind = "ended", EndMoved, r.Key, false
	at.MoveHost, at.MoveHarness = at.Host, at.Harness
	text := fmt.Sprintf("%s: recovery restarts the session in place (%s); the %s is dispatched again as a resume on host %s once its old session there is released, keeping its worktree and branch",
		EndMoved, cmp.Or(in.Reason, "no reason given"), item.Kind, at.Host)
	if r.Op == "recovery-move" {
		at.MoveHost, at.MoveHarness = in.Host, in.Harness
		text = fmt.Sprintf("%s: recovery moves the task (%s); it is dispatched again as a resume %s once its old session on %s is released, pushing its commits first, and only when origin then has all its work",
			EndMoved, cmp.Or(in.Reason, "no reason given"), moveWhere(at), at.Host)
		if at.MoveHost == at.Host {
			text = fmt.Sprintf("%s: recovery switches the task to %s on %s (%s). The replacement starts after release with its local worktree and branch.",
				EndMoved, at.MoveHarness, at.Host, cmp.Or(in.Reason, "no reason given"))
		}
		// A move may wait for the operator, so it gives up the finalisation
		// turn as theirs does; a restart resumes in place and keeps it.
		leaveFinal(tx, a, item, "recovery moved its task", s.now())
	}
	tx.PutAttempt(at)
	// The version moves so that a pass placed on the old record dispatches
	// nothing; the state and merge queue place stay.
	item.Version++
	tx.PutItem(item)
	u := tx.AppendUpdate(a, r, "execution-ended", text, s.now())
	return Response{Item: &item, Attempt: &at, Updates: []Update{u}}, nil
}

// replaceable is item's running execution that r restarts or moves, or why
// it may not be: a planner only restarts, while its plan is approved; the
// item must be unfinished, unheld, at no hard stop or question of its own,
// in a coordinated plan, on the execution r names with its window open,
// and on a host the latest pass read. A restart's host must take its
// replacement (landing); a move needs another host that would, and a
// destination other than the old host that the operator's move would
// accept.
func (s Service) replaceable(tx *Tx, item Item, r Request) (Attempt, error) {
	in := *r.Transition
	at, ok := tx.Attempt(item.Attempt)
	switch {
	case item.Kind == "plan" && r.Op == "recovery-move":
		return at, problem(409, "a planner runs on the coordinator's host: it restarts in place, never moves")
	case item.Kind == "plan" && item.State != "approved", Closed(item.State), item.State == "failed", item.Dropped != nil:
		return at, problem(409, "%s is %s: it has no session to replace", item.ID, stands(item))
	case r.Version != 0 && item.Version != r.Version:
		return at, problem(409, "%s changed before the recovery transition", item.ID)
	case item.Held:
		return at, problem(409, "%s is held: only the operator resumes it", item.ID)
	case operatorsTurn(tx, item) != nil:
		return at, operatorsTurn(tx, item)
	case !ok || at.ID != in.Attempt || at.RunID != in.Run:
		return at, problem(409, "%s's execution is no longer %s", item.ID, in.Attempt)
	case at.Window == "" || at.State != "running" && !limitMove(at, r.Op):
		return at, problem(409, "%s's execution %s has no running session to replace", item.ID, at.ID)
	case at.APIKeyName != "" && at.APIKeyRejected:
		return at, problem(409, "the execution's API key was rejected")
	}
	fleet := s.fleet()
	if !fleet.read(at.Host) {
		return at, &Problem{Status: 409, Reason: ReasonUnread, Message: fmt.Sprintf(
			"the coordinator's latest pass did not read host %s: nothing shows %s's session there can be stopped, so recovery does not replace it", at.Host, item.ID)}
	}
	if r.Op != "recovery-move" {
		if why := landing(tx, fleet, at.Host, at, s.now()); why != "" {
			return at, problem(409, "%s cannot restart on %s: %s", item.ID, at.Host, why)
		}
		return at, nil
	}
	if in.Host == at.Host {
		if at.APIKeyName != "" || item.APIKeyName != "" || item.Harness != "" || in.Harness == "" || in.Harness == at.Harness {
			return at, problem(400, "a move to %s's own host %s requires an unpinned subscription task and another harness", item.ID, at.Host)
		}
		if why := landing(tx, fleet, in.Host, Attempt{Harness: in.Harness}, s.now()); why != "" {
			return at, problem(409, "%s cannot move on %s: %s", item.ID, in.Host, why)
		}
		return at, nil
	}
	if !slices.ContainsFunc(fleet.Hosts, func(h HostRow) bool {
		return h.Name != at.Host && (in.Host == "" || h.Name == in.Host) && landing(tx, fleet, h.Name, Attempt{APIKeyName: at.APIKeyName}, s.now()) == ""
	}) {
		return at, problem(409, "%s has no other host to move to that was read, is not paused and is ready", item.ID)
	}
	return at, s.checkMoveTarget(fleet, at, MoveRequest{Host: in.Host, Harness: in.Harness})
}

// limitMove can release a confirmed limit death through the same
// writer-exclusion and branch-continuity checks as a live move.
func limitMove(at Attempt, op string) bool {
	return op == "recovery-move" && at.State == "ended" && at.Limited && at.Reason == EndVanished
}

// landing says why a replacement like at, on its key and, when it names
// one, its harness, could not launch on host as the latest pass saw it, or
// is empty: it was not read, it is held quiet or paused for such a launch at now, it is not
// ready, or, for a launch on no key, the harness is signed out there. Recovery never ends a session
// that nothing could replace.
func landing(tx *Tx, fleet HostStatus, host string, at Attempt, now time.Time) string {
	i := slices.IndexFunc(fleet.Hosts, func(h HostRow) bool { return h.Name == host })
	switch {
	case !fleet.read(host):
		return "its host was not read"
	case tx.Host(host).QuietAt(now) != nil:
		return "its host is " + tx.Host(host).Quiet.Text()
	case tx.Host(host).LaunchPaused(at.APIKeyName, now):
		return "its host is paused"
	case fleet.Hosts[i].Unready != "":
		return "its host is not ready"
	case at.APIKeyName == "" && at.Harness != "" && slices.Contains(fleet.Hosts[i].SignedOut, at.Harness):
		return "its harness " + at.Harness + " is signed out there"
	}
	return ""
}

// recoveryHold holds a task whose execution ended, on the execution r
// names, as the operator's stop holds one: it returns to todo, leaving the
// merge queue, and no pass places it until the operator resumes it. It
// refuses a task already held, finished, or with an execution still
// running: a hold never stops a session. Like a restart or move, it
// refuses an item waiting on the operator or whose plan stopped.
func (s Service) recoveryHold(tx *Tx, a Actor, r Request, item Item) (Response, error) {
	at, ok := tx.Attempt(item.Attempt)
	switch {
	case item.Kind != "task":
		return Response{}, problem(409, "only a task is held")
	case item.Held:
		return Response{}, problem(409, "%s is held already", item.ID)
	case Closed(item.State), item.State == "failed", item.Dropped != nil:
		return Response{}, problem(409, "%s is %s", item.ID, stands(item))
	case operatorsTurn(tx, item) != nil:
		return Response{}, operatorsTurn(tx, item)
	case !ok || at.ID != r.Transition.Attempt:
		return Response{}, problem(409, "%s's execution is no longer %s", item.ID, r.Transition.Attempt)
	case at.State != "ended":
		return Response{}, problem(409, "%s's execution %s is still %s: a hold never stops a session", item.ID, at.ID, at.State)
	}
	withdraw(tx, a, item, "recovery held the task", s.now())
	leaveFinal(tx, a, item, "recovery held its task", s.now())
	item.State, item.Held, item.HeldBy = "todo", true, HeldByRecovery
	item.Version++
	tx.PutItem(item)
	u := tx.AppendUpdate(a, r, "held", fmt.Sprintf("recovery held the task (%s); it is placed again once the operator resumes it (engine task resume %s)",
		cmp.Or(r.Transition.Reason, "no reason given"), item.ID), s.now())
	return Response{Item: &item, Updates: []Update{u}}, nil
}

// operatorsTurn refuses recovery's transition of item while it waits on the
// operator, at a hard stop or its own question, or its plan's coordination
// stopped: those are the operator's to settle.
func operatorsTurn(tx *Tx, item Item) error {
	switch {
	case item.State == "needs-human" || OwnQuestion(tx, item.ID) > 0:
		return problem(409, "%s waits on the operator", item.ID)
	case !Root(tx, item).Coordinating:
		return problem(409, "coordination of %s's plan stopped", item.ID)
	}
	return nil
}
