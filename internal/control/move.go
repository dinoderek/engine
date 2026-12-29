package control

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// MoveRequest is a task move's destination. Confirm is the operator's
// go-ahead to move off a host the latest pass could not read.
type MoveRequest struct {
	Host    string `json:"host,omitempty"`
	Harness string `json:"harness,omitempty"`
	Confirm bool   `json:"confirm,omitempty"`
}

// MoveTimes are when an attempt's own session moved its task (moveOwn), and
// when the operator last moved it on that attempt, zero for neither. The
// operator's may follow the session's, and then says where the task goes.
type MoveTimes struct {
	OwnMove      time.Time `json:"own_move,omitzero"`
	OperatorMove time.Time `json:"operator_move,omitzero"`
	// Director is the initiative whose session made the operator's move, or
	// their stop or drop, in their place (DirectedBy).
	Director string `json:"director,omitempty"`
}

// SelfMoved reports whether the attempt's latest move is its own session's.
func (at Attempt) SelfMoved() bool {
	return !at.OwnMove.IsZero() && at.OperatorMove.IsZero() && at.Recovery == ""
}

// moveTask is the move of a task's execution to another host or harness by the
// operator, or, without a harness, by the session of its initiative, whom they
// are told of, in one transaction: the running attempt ends EndMoved, which
// revokes its credential, and records where the next dispatch goes. The
// task keeps its state and merge queue place, and is dispatched again as a
// resume (Vanished). The coordinator releases the old window once its host
// answers, pushing the branch's commits first. Moving a task whose attempt
// already ended moved, before its next dispatch, changes where it goes. One
// that ended to wait on another task becomes a moved one, still blocked by
// that task, and so does one the operator stopped and has since resumed:
// either may wait on its old host (redirectable).
//
// A host the latest coordinator pass did not read may still run the old
// session, which can push though it can no longer write here: the move is
// refused with ReasonMoveUnconfirmed unless the request confirms it, and is
// then recorded as blind, so the next dispatch need not wait for that host.
//
// A refused dispatch (RefusedDispatch) opened no window: its move is
// recorded on it (Ending), for the coordinator to end it before its next
// launch, and needs no confirmation.
//
// A task's own session moves it under narrower rules (moveOwn).
func (s Service) moveTask(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role == "worker" && initiativeSession(tx, a).ID == "" {
		return s.moveOwn(tx, a, r)
	}
	out, err := s.moveTaskOn(tx, a, r, s.fleet(), false)
	if err == nil {
		s.tellDirected(tx, a, tx.item(out.Item.Plan), Parts{Lead: "moved " + out.Item.ID + " of " + out.Item.Plan,
			Detail: Paragraphs("Why: "+strings.TrimSpace(r.Body), "It is dispatched again "+moveWhere(*out.Attempt)+"."),
			Next:   "engine task move " + out.Item.ID + " --host " + out.Attempt.Host})
	}
	return out, err
}

func (s Service) moveTaskOn(tx *Tx, a Actor, r Request, fleet HostStatus, checked bool) (Response, error) {
	item, err := heldTarget(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	if r.Move == nil {
		return Response{}, problem(400, "a move names its destination, even if empty")
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	at, ok := tx.Attempt(item.Attempt)
	if initiativeSession(tx, a).ID != "" && at.MoveHarness != "" {
		// The harness of a move not yet dispatched stays: it is not the session's to choose.
		to := *r.Move
		to.Harness = at.MoveHarness
		r.Move = &to
	}
	switch {
	case !ok || item.State == "done" || item.State == "failed" || item.Held || at.State == "ended" && !redirectable(at):
		return Response{}, problem(409, "task %s has no running execution to move", item.ID)
	case at.State == "dispatching" && !RefusedDispatch(at):
		return Response{}, inFlight(item, at, "move")
	}
	if !checked {
		if err := s.checkMoveTarget(fleet, at, *r.Move); err != nil {
			return Response{}, err
		}
	}
	// A released window, or none, has no session left to warn about.
	read := fleet.read(at.Host) || at.MoveReleased || at.State == "dispatching" || at.Reason == EndRefused
	if !read && initiativeSession(tx, a).ID != "" {
		return Response{}, problem(409, "the coordinator's latest pass did not read host %s, so the session there may still be running: only the operator moves %s off it", at.Host, item.ID)
	}
	if !read && !r.Move.Confirm {
		return Response{}, &Problem{Status: 409, Reason: ReasonMoveUnconfirmed, Message: fmt.Sprintf(
			"the coordinator's latest pass did not read host %s: task %s's session there may still be running and pushing to its branch, "+
				"though its credential is revoked; confirm to move it anyway", at.Host, item.ID)}
	}
	// The operator's move takes over recovery's or the session's own: its rules apply now.
	at.MoveHost, at.MoveHarness, at.MovedBlind, at.Recovery, at.OperatorMove = r.Move.Host, r.Move.Harness, !read, "", s.now()
	at.Director = tx.director(a.Name)
	who := at.DirectedBy()
	kind, text := "moved", moveText(at)
	switch at.State {
	case "dispatching":
		at.Ending = EndMoved
		text = "its refused dispatch ends on the coordinator's next pass, and it is dispatched again " + moveWhere(at)
	case "running":
		at.State, at.Ended, at.Reason = "ended", s.now(), EndMoved
		kind = "execution-ended"
	case "ended":
		if at.Reason == EndRefused {
			at.Ending = EndMoved
		} else {
			at.Reason = EndMoved
		}
	}
	tx.PutAttempt(at)
	leaveFinal(tx, a, item, who+" moved its task", s.now())
	// The version moves so that a pass placed on the old record dispatches
	// nothing.
	item.Version++
	tx.PutItem(item)
	u := tx.AppendUpdate(a, Request{ID: item.ID}, kind, because(EndMoved+": "+who+" moved the task; "+text, why), s.now())
	return Response{Item: &item, Attempt: &at, Updates: []Update{u}}, nil
}

// redirectable reports whether a move may still say where the task of ended
// attempt at goes next: at ended moved, stopped or waiting, or it was a
// refused dispatch the operator stopped or moved.
func redirectable(at Attempt) bool {
	return at.Moved() || at.Shelved() || at.Reason == EndRefused && at.Ending == EndStopped
}

// MovedReleased records that the coordinator released a moved, stopped or
// waiting attempt id's window, so no pass looks for it again, with the branch's head the release
// found and what it said origin lacks. It is idempotent: the first release
// recorded stands.
func (s Service) MovedReleased(id, head, left string) error {
	return s.write(func(tx *Tx) error {
		at, ok := tx.Attempt(id)
		if !ok || at.Reason != EndMoved && !at.Shelved() {
			return problem(409, "execution %s did not end moved, stopped or waiting", id)
		}
		if !at.MoveReleased {
			at.MoveReleased, at.MoveHead, at.MoveLeft = true, head, left
			tx.PutAttempt(at)
		}
		return nil
	})
}

// digested is r as its request key's receipt compares it: a move's
// confirmation is left out, so repeating a confirmed move under its key,
// confirmed again or not, returns the first result.
func digested(r Request) Request {
	if r.Op == "unattended" {
		r.Version = 0
	}
	if r.Move != nil && r.Move.Confirm {
		m := *r.Move
		m.Confirm = false
		r.Move = &m
	}
	return r
}

// fleet is the coordinator's latest pass over the hosts, or none.
func (s Service) fleet() HostStatus {
	if s.Hosts == nil {
		return HostStatus{}
	}
	return s.Hosts()
}

// knownHost refuses a host the latest pass did not find in hosts.toml. Before
// any pass the server knows no hosts, and refuses none.
func knownHost(f HostStatus, host string) error {
	if !f.At.IsZero() && !slices.ContainsFunc(f.Hosts, func(h HostRow) bool { return h.Name == host }) {
		return problem(400, "host %s is not in hosts.toml", host)
	}
	return nil
}

// read reports whether the latest pass read host, its run records included.
func (f HostStatus) read(host string) bool {
	i := slices.IndexFunc(f.Hosts, func(h HostRow) bool { return h.Name == host })
	return !f.At.IsZero() && i >= 0 && f.Hosts[i].Unreachable == "" && f.Hosts[i].RunsError == ""
}

// moveWhere says where moved attempt at sends its task.
func moveWhere(at Attempt) string {
	where := "on any host but " + at.Host
	if at.MoveHost != "" {
		where = "on host " + at.MoveHost
	}
	if at.MoveHarness != "" {
		where += " with harness " + at.MoveHarness
	}
	return where
}

// moveText says where moved attempt at sends its task, and what happens to
// the old session.
func moveText(at Attempt) string {
	where := moveWhere(at)
	text := "it is dispatched again as a resume " + where + ", once its session on " + at.Host + " is released, pushing its commits first"
	if at.MovedBlind {
		text = "it is dispatched again as a resume " + where + " without waiting for " + at.Host +
			", which could not be read: its old session there may still push. Its window is released when the host answers"
	}
	return text
}

// moveDestination refuses a dispatch of a task whose current attempt ended
// by a move (Moved) anywhere its move does not send it.
func moveDestination(tx *Tx, item Item, host, harness string) error {
	at, ok := tx.Attempt(item.Attempt)
	if !ok || !at.Moved() {
		return nil
	}
	switch {
	case at.MoveHost != "" && host != at.MoveHost:
		return problem(409, "task %s was moved to host %s, not %s", item.ID, at.MoveHost, host)
	case at.MoveHost == "" && host == at.Host:
		return problem(409, "task %s was moved off host %s", item.ID, host)
	case at.MoveHarness != "" && harness != at.MoveHarness:
		return problem(409, "task %s was moved to harness %s, not %s", item.ID, at.MoveHarness, harness)
	}
	return nil
}

// Moved reports whether the attempt ended by the operator's, recovery's or
// its own session's move: it ended EndMoved, or it was a refused dispatch the operator moved,
// which ended EndRefused. Its MoveHost and MoveHarness say where the task goes next.
func (at Attempt) Moved() bool {
	return at.Reason == EndMoved || at.Reason == EndRefused && at.Ending == EndMoved
}
