package control

import (
	"fmt"
	"slices"
	"strings"
	"time"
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
	if since, why := overruled(tx, task, r.Move.Host); why != "" && !operatorAsked(tx, task, latest(since, s.now().Add(-askedWithin))) {
		return Response{}, problem(409, "%s: ask the operator before moving it, and move it on their answer. "+
			"One typed in the last minute may still be on its way: try again shortly", why)
	}
	at.State, at.Ended, at.Reason = "ended", s.now(), EndMoved
	at.MoveHost, at.MoveHarness, at.MovedBlind, at.Recovery, at.OwnMove = r.Move.Host, "", false, "", s.now()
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
	// The next dispatch may run on another key than this one, or on none.
	next := at
	next.APIKeyName, next.Harness = DispatchAuthentication(task, at)
	if err := s.checkMoveTarget(fleet, next, MoveRequest{Host: host}); err != nil {
		return err
	}
	// A fleet that was read refuses an unknown host above.
	row := fleet.Hosts[slices.IndexFunc(fleet.Hosts, func(h HostRow) bool { return h.Name == host })]
	repo := tx.item(task.Repo)
	lacks := slices.DeleteFunc(Requires(repo, task), func(c string) bool { return slices.Contains(row.Capabilities, c) })
	if len(lacks) > 0 {
		return problem(409, "host %s lacks what the task requires: %s", host, strings.Join(lacks, ", "))
	}
	if i := slices.IndexFunc(row.Readiness, func(r HostReadiness) bool { return r.Repo == repo.Slug && r.State == "unready" }); i >= 0 {
		return problem(409, "host %s is not ready for %s: %s", host, repo.Slug, row.Readiness[i].Detail)
	}
	eligible, err := s.placeable(tx, next.Harness)
	if err != nil {
		return err
	}
	why := "it runs no harness the balance gives sessions to"
	if next.Harness != "" {
		why = "it does not run " + next.Harness + ", which the task is pinned to"
	}
	for _, harness := range row.Harnesses {
		if !eligible(harness) {
			continue
		}
		if fault := row.LaunchFaults[harness]; fault != "" {
			why = "it cannot launch " + harness + ": " + fault
		} else if why = landing(tx, fleet, host, Attempt{APIKeyName: next.APIKeyName, Harness: harness}, s.now()); why == "" {
			return nil
		}
	}
	return problem(409, "task %s cannot start on host %s now: %s", task.ID, host, why)
}

// placeable says which harnesses placement may start a task with: the one it
// is pinned to, or else those the balance in effect gives any weight.
func (s Service) placeable(tx *Tx, pinned string) (func(harness string) bool, error) {
	if pinned != "" || s.BalanceDefaults == nil {
		return func(h string) bool { return pinned == "" || h == pinned }, nil
	}
	d, err := s.BalanceDefaults()
	if err != nil {
		return nil, fmt.Errorf("read backend configuration: %w", err)
	}
	weights := tx.BackendBalance(d, s.now()).Effective
	return func(h string) bool { return weights[h] > 0 }, nil
}

// overruled is why a session's move of task to host needs the operator's word,
// empty when it does not, and when that word must be later than. It does when
// the task ran on that host before, however it left, so that two hosts never
// pass a task back and forth: the word must then follow the dispatch that last
// changed its host, so that one permits one move back. It does too when no
// session moved the task since the operator, or its initiative's session, did,
// and must then follow that.
func overruled(tx *Tx, task Item, host string) (since time.Time, why string) {
	var own, operators, changed time.Time
	mover := ""
	var ran Attempt
	been := false
	for _, at := range tx.AttemptsFor(task.ID) {
		own = latest(own, at.OwnMove)
		if moved := operatorMoved(at); moved.After(operators) {
			operators, mover = moved, at.DirectedBy()
		}
		if at.Window == "" {
			continue // it never started there
		}
		if ran.ID != "" && ran.Host != at.Host {
			changed = latest(ran.Ended, at.Started)
		}
		ran, been = at, been || at.Host == host
	}
	if been {
		since, why = changed, fmt.Sprintf("%s ran on host %s before and left it", task.ID, host)
	}
	if !operators.IsZero() && !own.After(operators) {
		since, why = latest(since, operators), mover+" moved "+task.ID
	}
	return since, why
}

// operatorMoved is when the operator last moved the task on attempt at, or
// zero. A moved attempt with no such time, and that neither recovery nor its
// own session moved, was recorded before the time was: it ended then.
func operatorMoved(at Attempt) time.Time {
	if at.Moved() && at.Recovery == "" && at.OwnMove.IsZero() && at.OperatorMove.IsZero() {
		return at.Ended
	}
	return at.OperatorMove
}

// operatorAsked reports whether the operator, after from, wrote on task or its
// plan, or typed text in its session that the prompt hook vouched for. An
// answer to another task's question on the plan is no permission.
func operatorAsked(tx *Tx, task Item, from time.Time) bool {
	for _, id := range []string{task.ID, task.Plan} {
		for u := range tx.UpdatesAboutNewestFirst(id) {
			if !u.At.After(from) {
				break
			}
			asker := tx.update(u.ReplyTo).Task
			if (asker == "" || asker == task.ID) && operatorsWord(u, from) {
				return true
			}
		}
	}
	return false
}

// operatorsWord reports whether u, recorded after from, is the operator's own
// words given after it. Text typed in a pane counts from when it was typed,
// give or take the clocks, as it may be recorded much later; an answer a
// session recorded for them (answered) counts only as the text it quotes.
// Text the server doubts, or a harness's own command, is none.
func operatorsWord(u Update, from time.Time) bool {
	if u.Pane == nil {
		return u.Author == "operator" && u.Quote == nil && slices.Contains(spoken, u.Kind)
	}
	typed := u.Pane.Entered
	if typed.IsZero() {
		typed = u.Pane.At
	}
	return u.Pane.Vouched && !isHarnessCommand(u.Body) && (typed.IsZero() || typed.Add(clockSkew).After(from))
}
