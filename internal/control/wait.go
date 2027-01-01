package control

import (
	"fmt"
	"slices"
	"strings"
)

// waitTask suspends a running task until the one task r.Item.After names is
// delivered (suspend). The operator may ask it, the task's own current
// execution, and any other session (directing), whom they are told of; an open
// question is never a way to wait on a task.
func (s Service) waitTask(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" {
		return Response{}, problem(404, "unknown task")
	}
	if err := manages(a); err != nil {
		return Response{}, err
	}
	if r.Version != item.Version {
		return Response{}, problem(409, "version is %d", item.Version)
	}
	if len(r.Item.After) != 1 || r.Item.After[0] == "" {
		return Response{}, problem(400, "wait names one task with --after")
	}
	out, err := s.suspend(tx, a, r, item, r.Item.After[0])
	if err == nil && out.Attempt.State == "ended" && a.Attempt != item.Attempt {
		s.tellDirected(tx, a, Root(tx, item), Parts{Lead: "made " + item.ID + " of " + item.Plan + " wait on " + r.Item.After[0],
			Detail: "Its branch is kept, and it resumes once that is delivered.", Next: "engine task show " + item.ID})
	}
	return out, err
}

// suspend makes item, a task with a running execution, depend on the task
// dep and ends that execution EndWaiting, in tx: a caller that makes dep in
// the same transaction commits both or neither. The task goes back to todo,
// out of its queues, keeping its other dependencies and any hold, and an
// ordinary dispatch resumes its branch once nothing blocks it. A dep that
// blocks nothing any more leaves the execution running. A graph that could
// never finish, or a step under way whose result the execution must hear, is
// refused.
func (s Service) suspend(tx *Tx, a Actor, r Request, item Item, dep string) (Response, error) {
	at, ok := tx.Attempt(item.Attempt)
	if !ok || at.State == "ended" || Closed(item.State) || item.State == "failed" {
		return Response{}, problem(409, "task %s has no running execution to suspend", item.ID)
	}
	if on, _ := tx.Item(dep); on.Kind == "task" && on.Repo == item.Repo && satisfied(tx, item.Plan, on) {
		u := tx.AppendUpdate(a, r, "wait-satisfied", fmt.Sprintf("%s is already delivered, so the task goes on: bring in the current base and continue", dep), s.now())
		return Response{Item: &item, Attempt: &at, Updates: []Update{u}}, nil
	}
	kept := item.Depends
	if !slices.Contains(kept, dep) {
		item.Depends = append(slices.Clone(kept), dep)
	}
	// A refusal below undoes this write with the transaction.
	tx.PutItem(item)
	if err := validateGraph(tx, item, kept); err != nil {
		return Response{}, err
	}
	if err := acceptanceGuard(tx, a, Root(tx, item)); err != nil {
		return Response{}, err
	}
	if err := suspendable(tx, item, at); err != nil {
		return Response{}, err
	}
	at.State, at.Ended, at.Reason = "ended", s.now(), EndWaiting
	item = s.park(tx, a, item, at, "it waits on "+dep)
	u := tx.AppendUpdate(a, r, "execution-ended", fmt.Sprintf("%s: the task waits on %s; once that is delivered it is dispatched again on its branch %s. "+
		"Then bring in the current base, which holds that work, and continue", EndWaiting, dep, at.Branch), s.now())
	return Response{Item: &item, Attempt: &at, Updates: []Update{u}}, nil
}

// suspendable refuses to end item's execution at while something is under
// way that it must hear the result of, or with no branch to resume.
func suspendable(tx *Tx, item Item, at Attempt) error {
	return endable(tx, item, at, "suspend")
}

// endable is suspendable's check for a session's end by verb: a suspend, or
// its own move (moveOwn).
func endable(tx *Tx, item Item, at Attempt, verb string) error {
	if at.State != "running" {
		return inFlight(item, at, verb)
	}
	if at.Branch == "" {
		return problem(409, "task %s's execution has no recorded branch to resume", item.ID)
	}
	if OwnQuestion(tx, item.ID) > 0 || item.State == "needs-human" {
		return problem(409, "task %s waits on the operator's answer; %s it once that is resolved", item.ID, verb)
	}
	return underWay(tx, item)
}

// underWay refuses to end item's execution while its PR is being merged or
// its candidate integrated: the session must hear the result.
func underWay(tx *Tx, item Item) error {
	if e, ok := tx.QueueEntry(item.ID); ok && e.Phase == QueueCheck {
		return problem(409, "%s is being merged; wait for the result", item.ID)
	}
	if in := Root(tx, item).Integration; in != nil && in.Call != nil && in.Call.Task == item.ID {
		return problem(409, "%s is being integrated; wait for the result", item.ID)
	}
	return nil
}

// selfEnding are the operations by which a session ends its own execution,
// with the reason its attempt then ends for.
var selfEnding = map[string]string{OpPlanningClose: endPlanning, "task-wait": EndWaiting, "follow-up": EndWaiting, "task-stop": EndStopped, "stop": EndStopped, "task-move": EndMoved,
	OpAssignmentFinish: EndAssignmentDone, OpAssignmentFail: EndAssignmentFailed, OpAssignmentStop: EndStopped}

// ownEnds are the reasons of an attempt that its session may have ended, but for
// a move, which OwnMove tells: its credential still finds the receipt of that.
var ownEnds = []string{endPlanning, EndWaiting, EndStopped, EndAssignmentDone, EndAssignmentFailed}

// replayedEnd is the stored reply to the command by which a ended its own
// execution: the only ones whose success revokes the credential their retry
// needs.
func replayedEnd(tx *Tx, a Actor, r Request) (Response, bool) {
	at, _ := tx.Attempt(a.Attempt)
	reason := selfEnding[r.Op]
	if reason == "" || at.Reason != reason {
		return Response{}, false
	}
	prev, ok := tx.Receipt(receiptID(a, r))
	ended := prev.Response.Attempt
	return prev.Response, ok && ended != nil && ended.ID == at.ID && ended.Reason == reason && prev.Digest == fingerprint(digested(r))
}

// noticeWaits tells the operator when what a suspended task depends on
// cannot finish without them, once for each change in what stops it, as for
// a waiting plan. The task stays blocked by its dependencies either way.
func (s Service) noticeWaits(tx *Tx) {
	for _, task := range tx.SuspendedTasks() {
		if !Root(tx, task).Coordinating {
			continue
		}
		var deps []Item
		for _, id := range task.Depends {
			deps = append(deps, tx.item(id))
		}
		_, stuck, _ := waitingOn(tx, task.Plan, deps)
		if note := strings.Join(stuck, "; "); noted(tx, task, note, s.now()) {
			s.tellStuck(tx, task, fmt.Sprintf("%s stays suspended: %d of the %d tasks it depends on cannot finish without you.", task.ID, len(stuck), len(deps)),
				fmt.Sprintf("Waiting on %s: %s.\n\nIts branch is kept, and it resumes once they are delivered. engine task edit changes what it depends on.", strings.Join(task.Depends, ", "), note),
				"engine task show "+task.ID)
		}
	}
}
