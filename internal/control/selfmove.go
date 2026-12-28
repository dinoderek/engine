package control

import (
	"fmt"
	"slices"
	"strings"
)

// moveOwn is a session's move of its own task to another host, in one
// transaction, as the operator's move does it (moveTask): the execution ends
// EndMoved, the task keeps its state and merge queue place, and it is
// dispatched again there as a resume once its old window is released. A
// session moves nothing else, names the host and must say why. The harness,
// and a move off a host that cannot be read, stay the operator's. It is
// refused where its result, or an answer, would reach no session (leavable),
// and where the host could not take the task now (takes): the session then
// works on. The operator gets one notice, with the command that undoes it.
func (s Service) moveOwn(tx *Tx, a Actor, r Request) (Response, error) {
	task := executionOwner(tx, a)
	if task.Kind != "task" || r.ID != task.ID {
		return Response{}, problem(403, "a session moves only its own task: anything else requires the operator")
	}
	if err := given(r, task); err != nil {
		return Response{}, err
	}
	why, err := ownMoveFields(r)
	if err != nil {
		return Response{}, err
	}
	at := tx.attempt(a.Attempt)
	if err := leavable(tx, task, at); err != nil {
		return Response{}, err
	}
	if err := s.takes(tx, task, at, r.Move.Host); err != nil {
		return Response{}, err
	}
	if movedItselfOff(tx, task, r.Move.Host) && !operatorSpokeOf(tx, task, at, s.now()) {
		return Response{}, problem(409, "a session of %s already moved it off host %s: ask the operator before moving it back", task.ID, r.Move.Host)
	}
	at.State, at.Ended, at.Reason = "ended", s.now(), EndMoved
	at.MoveHost, at.MoveHarness, at.MovedBlind, at.Recovery, at.SelfMoved = r.Move.Host, "", false, "", true
	tx.PutAttempt(at)
	leaveFinal(tx, a, task, "its own session moved the task", s.now())
	task.Version++
	tx.PutItem(task)
	u := tx.AppendUpdate(a, Request{ID: task.ID}, "execution-ended", because(EndMoved+": its own session moved the task; "+moveText(at), why), s.now())
	notice := tx.AppendMessage(coordinatorActor, Request{ID: task.ID, Recipient: "operator"}, "say",
		NoticeOf(NoticeSession, fmt.Sprintf("The session of %s moved its own task from %s to %s.", task.ID, at.Host, at.MoveHost),
			Paragraphs("Why: "+why, "Engine pushes its commits first. It resumes on "+at.MoveHost+" once a slot there is free."),
			fmt.Sprintf("engine task move %s --host %s", task.ID, at.Host)), s.now())
	return Response{Item: &task, Attempt: &at, Updates: []Update{u, notice},
		Next: fmt.Sprintf("%s moves to %s and this session's credential has ended. End your turn: the coordinator pushes the branch, closes the window and starts a new session there.", task.ID, at.MoveHost)}, nil
}

// ownMoveFields is why a session moves its task, from a request that names
// the host and nothing that is the operator's to choose.
func ownMoveFields(r Request) (string, error) {
	if r.Move == nil || r.Move.Host == "" {
		return "", problem(400, "name the host with --host")
	}
	if r.Move.Harness != "" || r.Move.Confirm {
		return "", problem(403, "a session moves its task with --host and --why only: --harness and --yes require the operator")
	}
	why, err := stopWhy(r)
	if err == nil && why == "" {
		err = problem(400, "say why with --why: the operator is told")
	}
	return why, err
}

// leavable refuses to end task's execution at by its own move while it must
// hear a result or an answer, has no branch to resume, or its plan's
// coordination is stopped, as nothing would then dispatch it again.
func leavable(tx *Tx, task Item, at Attempt) error {
	if Closed(task.State) || task.State == "failed" {
		return problem(409, "task %s is %s: it has no work to move", task.ID, task.State)
	}
	if err := endable(tx, task, at, "move"); err != nil {
		return err
	}
	if plan := Root(tx, task); !plan.Coordinating {
		return problem(409, "plan %s is stopped, so nothing would start the task again: only the operator runs it", plan.ID)
	}
	return nil
}

// takes refuses host as where task's session, at, moves it: its own, one the
// latest pass did not find able to start a session, or one that lacks what
// the task requires. A full host is no refusal: the task waits for its slot.
func (s Service) takes(tx *Tx, task Item, at Attempt, host string) error {
	if host == at.Host {
		return problem(409, "task %s already runs on host %s", task.ID, host)
	}
	fleet := s.fleet()
	if !fleet.read(at.Host) {
		return problem(409, "the coordinator's latest pass did not read host %s, so it could not release this session: try again after its next pass", at.Host)
	}
	if err := s.checkMoveTarget(fleet, at, MoveRequest{Host: host}); err != nil {
		return err
	}
	// A fleet that was read refuses an unknown host above.
	row := fleet.Hosts[slices.IndexFunc(fleet.Hosts, func(h HostRow) bool { return h.Name == host })]
	if why := row.startsNone(at.APIKeyName != ""); why != "" {
		return problem(409, "host %s takes no session now: %s", host, why)
	}
	if _, harness := DispatchAuthentication(task, at); harness != "" && !slices.Contains(row.Harnesses, harness) {
		return problem(409, "host %s does not run %s, which the task is pinned to", host, harness)
	}
	lacks := slices.DeleteFunc(Requires(tx.item(task.Repo), task), func(c string) bool { return slices.Contains(row.Capabilities, c) })
	if len(lacks) > 0 {
		return problem(409, "host %s lacks what the task requires: %s", host, strings.Join(lacks, ", "))
	}
	return nil
}

// startsNone is why the host starts no session, on a named key when keyed,
// however many slots are free; empty when it may.
func (h HostRow) startsNone(keyed bool) string {
	switch {
	case h.Unreachable != "":
		return "it is unreachable"
	case h.RunsError != "":
		return "its sessions could not be read"
	case h.Paused && (!keyed || !h.PauseSubscriptionsOnly):
		return "it is paused"
	case h.Upgrade != nil:
		return "an upgrade holds it"
	}
	return h.Unready
}

// movedItselfOff reports whether an earlier session of task moved it off
// host, so that two hosts never pass a task back and forth unasked.
func movedItselfOff(tx *Tx, task Item, host string) bool {
	return slices.ContainsFunc(tx.AttemptsFor(task.ID), func(at Attempt) bool { return at.SelfMoved && at.Host == host })
}
