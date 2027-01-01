package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// stopsItself reports whether r, by the session a, stops its own item, or the
// plan of its own task.
func stopsItself(tx *Tx, a Actor, r Request) bool {
	if r.Op != "stop" && r.Op != "task-stop" {
		return false
	}
	owner := executionOwner(tx, a)
	return (owner.Kind == "task" || owner.Kind == "plan") && (r.ID == owner.ID || r.Op == "stop" && owner.Kind == "task" && r.ID == owner.Plan)
}

// stopOwn is a session's stop of its own task (task-stop), or of its task's
// plan with that task (stop), in one transaction: the plan's coordination
// stops as the operator's stop does, and the task is held as theirs is
// (halt). It must say why. It
// is refused while a merge or an integration is under way whose result it
// must hear; an open question refuses nothing, and is withdrawn. The
// operator gets one notice of what stopped, what still runs and how to
// resume it. A stop they had not just spoken of leaves the task stuck, as
// no pass will resume it (HeldBySession).
func (s Service) stopOwn(tx *Tx, a Actor, r Request) (Response, error) {
	task, target := executionOwner(tx, a), r.ID
	switch {
	case task.Kind != "task":
		return Response{}, problem(403, "a planner does not stop the plan it writes: the operator or another session can")
	case r.Op == "task-stop" && target != task.ID, r.Op == "stop" && target != task.Plan:
		return Response{}, problem(403, "%s is a task: engine task stop stops it, and engine plan stop its plan, %s, with it", task.ID, task.Plan)
	}
	if v := tx.item(target).Version; r.Version != 0 && r.Version != v {
		return Response{}, problem(409, "version is %d", v)
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	if why == "" {
		return Response{}, problem(400, "say why with --why: the operator is told")
	}
	at := tx.attempt(a.Attempt)
	if Closed(task.State) || task.State == "failed" {
		return Response{}, problem(409, "task %s is %s: it has no work to stop", task.ID, task.State)
	}
	if at.State != "running" {
		return Response{}, inFlight(task, at, "stop")
	}
	if err := underWay(tx, task); err != nil {
		return Response{}, err
	}
	plan := tx.item(task.Plan)
	var updates []Update
	asked := operatorSpokeOf(tx, task, at, s.now())
	if r.Op == "stop" {
		stop := cmp.Or(plan.SessionStop, s.stoppedBy(a, plan)) // the first keeps the waits
		if asked || operatorHalted(tx, plan) {
			stop = nil
		}
		if err := s.coordinate(tx, &plan, r.Op, r.Item.After); err != nil {
			return Response{}, err
		}
		plan.SessionStop = stop
		plan.Version++
		tx.PutItem(plan)
		updates = append(updates, tx.AppendUpdate(a, Request{ID: plan.ID}, r.Op,
			because(fmt.Sprintf("%s (version %d): %s's session stopped the plan and its own task", plan.State, plan.Version, task.ID), why), s.now()))
	}
	kind, heldBy := NoticeSession, ""
	if !asked {
		kind, heldBy = NoticeStuck, HeldBySession
	}
	out := s.halt(tx, a, task, at, cause{who: "its own session stopped the task", why: why, heldBy: heldBy})
	resume := "engine task resume " + task.ID
	if !plan.Coordinating {
		resume = "engine run " + plan.ID + " && " + resume
	}
	running := stillRunning(tx, plan.ID)
	lead := fmt.Sprintf("The session of %s stopped its own task.", task.ID)
	if r.Op == "stop" {
		lead = fmt.Sprintf("The session of %s stopped plan %s and its own task.", task.ID, plan.ID)
		out.Items, out.Item = []Item{*out.Item}, &plan
	}
	notice := tx.AppendMessage(coordinatorActor, Request{ID: target, Recipient: "operator"}, "say",
		NoticeOf(kind, lead, Paragraphs("Why: "+why, running, "Its work is kept: engine pushes the branch, closes the session and keeps the worktree."), resume), s.now())
	out.Updates = append(append(updates, out.Updates...), notice)
	out.Next = Paragraphs(fmt.Sprintf("%s is held and this session's credential has ended. End your turn: the coordinator pushes the branch and closes the window, keeping the worktree. The operator, or a session unless they asked for this stop, resumes it with `%s`.", task.ID, resume), running)
	return out, nil
}

// askedWithin is how recent the operator's words must be for a session's stop
// to be taken as theirs.
const askedWithin = 30 * time.Minute

// spoken are the kinds of update that carry the operator's words, which can
// ask a session to stop: a run, an edit or a new priority does not.
var spoken = []string{"say", "ask", "reply", "resolved"}

// operatorSpokeOf reports whether the operator lately typed in the session at of
// task, or wrote on the task, its plan or the one it prepares: a session stops at their word, or on
// its own judgement, and does not say which. For an initiative, whose thread
// also has what they typed in its other sessions, that does not count.
func operatorSpokeOf(tx *Tx, task Item, at Attempt, now time.Time) bool {
	from := now.Add(-askedWithin)
	if at.OperatorSpoke.After(from) {
		return true
	}
	for _, id := range []string{task.ID, task.Plan, at.Planning} {
		if id == "" {
			continue
		}
		for u := range tx.UpdatesAboutNewestFirst(id) {
			if u.At.Before(from) {
				break
			}
			if u.Author == "operator" && slices.Contains(spoken, u.Kind) || (u.Kind == KindPaneMessage || u.Kind == KindPaneAnswer) && task.Kind != KindInitiative {
				return true
			}
		}
	}
	return false
}

// stillRunning names each task of plan with a session under way, with the
// command that stops it.
func stillRunning(tx *Tx, plan string) string {
	var lines []string
	for _, t := range tx.ItemsOfPlan(plan) {
		if (t.State == "running" || t.State == "in-review" || t.State == "needs-human") && active(tx, t) {
			lines = append(lines, fmt.Sprintf("%s: engine task stop %s", t.ID, t.ID))
		}
	}
	if len(lines) == 0 {
		return "No other task of the plan is running."
	}
	return "Still running, and left to finish:\n" + strings.Join(lines, "\n")
}
