package control

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"time"
)

// directing refuses a session's request r to start, stop, move, drop or bring
// back work of its repository (sharedScope) where that would undo what the
// operator decided, lose a question or a result that someone waits for, or end
// the session's own execution. What a session does to its own task has rules
// of its own (stopOwn, moveOwn, waitTask).
func (s Service) directing(tx *Tx, a Actor, r Request) error {
	switch r.Op {
	case "run", "stop":
		if tx.item(r.ID).Kind != "plan" {
			return problem(403, "%s is no plan", r.ID)
		}
		if !reflect.DeepEqual(r.Item, Item{Kind: r.Item.Kind, After: r.Item.After}) {
			return problem(403, "a session runs or stops a plan, and changes nothing else with it")
		}
	case "task-stop", "task-resume", "task-move", "task-wait":
		return directsTask(tx, a, r)
	case "drop", "cancel", "task-cancel", "reopen":
		for _, id := range append(slices.Clone(r.IDs), r.ID) {
			item, ok := tx.Item(id)
			if !ok {
				continue // no ID, or one that the operation refuses
			}
			check := dropsWork
			if r.Op == "reopen" {
				check = reopensWork
			}
			if err := check(tx, a, item, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// ofItsOwn reports whether a is the main session of plan's initiative, or one
// of its planning conversations, which may do a little more there.
func ofItsOwn(tx *Tx, a Actor, plan Item) bool {
	own := initiativeSession(tx, a)
	return own.ID != "" && initiativeOf(tx, plan) == own.ID
}

// directsTask checks a stop, a resume, a move or a wait of a task. A move or a
// wait of the session's own is checked elsewhere. The operator's move binds
// every one of them until the task starts there (resettable), and then only
// another move: a stop and a resume choose no host.
func directsTask(tx *Tx, a Actor, r Request) error {
	task := tx.item(r.ID)
	ends := r.Op == "task-stop" || r.Op == "task-move"
	switch {
	case task.ID == executionOwner(tx, a).ID && (r.Op == "task-move" || r.Op == "task-wait"):
		return nil
	case task.Kind != "task":
		return problem(403, "%s is no task", r.ID)
	case r.Move != nil && (r.Move.Harness != "" || r.Move.Confirm):
		return problem(403, "a session moves a task with --host and --why only: --harness and --yes require the operator")
	case ends && strings.TrimSpace(r.Body) == "":
		return problem(400, "say why with --why: the operator is told")
	case r.Op == "task-resume":
		return resumable(tx, a, task)
	case r.Op == "task-move":
		if operatorMovedLast(tx, task) && !ofItsOwn(tx, a, Root(tx, task)) {
			return problem(409, "the operator chose where %s runs: only they, or the session of its initiative, move it on", task.ID)
		}
		return nil
	case r.Op == "task-stop":
		if err := underWay(tx, task); err != nil {
			return err
		}
	}
	return resettable(tx, task)
}

// resumable refuses to lift a hold of the operator's, or, but for the session
// of the task's initiative, of recovery's. A hold that any session set is any
// session's to lift.
func resumable(tx *Tx, a Actor, task Item) error {
	switch {
	case task.Held && task.HeldBy == "":
		return problem(403, "the operator stopped %s, or had its session stop it: only they resume it", task.ID)
	case task.Held && task.HeldBy == HeldByAsked && tx.attempt(task.Attempt).Director != tx.director(a.Name):
		return problem(403, "the operator had just spoken to the session that stopped %s: only they, or that session, resume it", task.ID)
	case task.Held && task.HeldBy == HeldByRecovery && !ofItsOwn(tx, a, Root(tx, task)):
		return problem(403, "recovery holds %s: only the operator, or the session of its initiative, resumes it", task.ID)
	}
	return nil
}

// resettable refuses to take task back to todo, as a stop, a wait, a drop and
// a change of plan do, while it waits on the operator, or where that would
// lose what they chose for it.
func resettable(tx *Tx, task Item) error {
	at := pendingMove(tx, task)
	switch {
	case OwnQuestion(tx, task.ID) > 0 || task.State == "needs-human":
		return problem(409, "%s waits on the operator's answer: this would lose the question", task.ID)
	case task.PlanMove != nil:
		return problem(409, "%s is about to move to another plan", task.ID)
	case at.ID != "" && (at.Director == "" || at.MoveHarness != ""):
		return problem(409, "the operator moved %s, and it has not started there yet: this would lose where they sent it", task.ID)
	case failedByOperator(tx, task):
		return problem(403, "the operator set %s to failed: only they try it again", task.ID)
	}
	return nil
}

// failedByOperator reports whether task stands failed at the operator's word.
func failedByOperator(tx *Tx, task Item) bool {
	if task.State != "failed" {
		return false
	}
	author := ""
	for u := range tx.UpdatesAboutNewestFirst(task.ID) {
		if u.Item != task.ID || u.Snapshot == nil {
			continue
		}
		if u.Snapshot.State != "failed" {
			break
		}
		author = u.Author
	}
	return author == operatorActor.Name
}

// operatorMovedLast reports whether the latest move of task to a host was the
// operator's own.
func operatorMovedLast(tx *Tx, task Item) (theirs bool) {
	var last time.Time
	for _, at := range tx.AttemptsFor(task.ID) {
		if at.OwnMove.After(last) {
			last, theirs = at.OwnMove, false
		}
		if moved := operatorMoved(at); moved.After(last) {
			last, theirs = moved, at.Director == ""
		}
	}
	return theirs
}

// retryable refuses to try again a failed task that the operator set to
// failed, whose session still runs or whose plan is not open, and evidence
// with it: that is of the task's own execution.
func retryable(tx *Tx, a Actor, task Item, r Request) error {
	switch {
	case r.Item.PR != "":
		return problem(403, "only %s's own execution names its pull request", task.ID)
	case failedByOperator(tx, task):
		return problem(403, "the operator set %s to failed: only they try it again", task.ID)
	case active(tx, task):
		return problem(409, "%s's session has not ended yet: try it again once it has", task.ID)
	}
	return openWork(tx, a, task)
}

// dropsWork checks the drop of item, and of all that goes with it.
func dropsWork(tx *Tx, a Actor, item Item, r Request) error {
	plan, owner := Root(tx, item), executionOwner(tx, a)
	whole := item.Kind == "plan" || plan.OneShot
	switch {
	case item.ID == owner.ID || whole && (plan.ID == owner.ID || plan.ID == owner.Plan):
		return problem(409, "dropping %s would end this session: engine task stop %s stops its own task", item.ID, owner.ID)
	case whole && begun(plan) && plan.ID == tx.attempt(a.Attempt).Planning:
		return problem(409, "dropping %s would end this session: engine plan session close ends it first", item.ID)
	case begun(plan) && strings.TrimSpace(r.Body) == "":
		return problem(400, "say why with --why: the operator is told")
	case !whole:
		return resettable(tx, item)
	case !ofItsOwn(tx, a, plan):
		if err := unattendedPlan(tx, plan); err != nil {
			return err
		}
	}
	return resettablePlan(tx, plan)
}

// resettablePlan is resettable for plan and each open task of it.
func resettablePlan(tx *Tx, plan Item) error {
	if OwnQuestion(tx, plan.ID) > 0 {
		return problem(409, "%s waits on the operator's answer: this would lose the question", plan.ID)
	}
	for _, t := range tx.ItemsOfPlan(plan.ID) {
		if Closed(t.State) {
			continue
		}
		if err := resettable(tx, t); err != nil {
			return err
		}
	}
	return nil
}

// unattendedPlan refuses a change that would close the open planning
// conversation of plan, which is the operator's.
func unattendedPlan(tx *Tx, plan Item) error {
	if k, ok := tx.KeptSession(plan.ID); ok && k.Open {
		return problem(409, "%s has an open planning conversation, which this would close: engine plan session close %s ends it first", plan.ID, plan.ID)
	}
	return nil
}

// reopensWork leaves what the operator dropped for them to bring back, and what
// a session dropped at their word for them or that session.
func reopensWork(tx *Tx, a Actor, item Item, _ Request) error {
	if plan := Root(tx, item); plan.OneShot {
		item = plan
	}
	d := item.Dropped
	switch {
	case item.Deleted != nil || item.State != StateCancelled && d == nil:
		return nil // the operation refuses it
	case d == nil || d.Director == "":
		return problem(403, "the operator dropped %s: only they reopen it", item.ID)
	case d.Asked && d.Director != tx.director(a.Name):
		return problem(403, "the operator had just spoken to the session that dropped %s: only they, or that session, reopen it", item.ID)
	}
	return nil
}

// operatorHalted reports whether plan, which is approved, does not run because
// the operator stopped it, dropped it or set its state, or had a session stop
// it. One that they approved and no one ran yet is not halted, nor is one that
// a session stopped (SessionStop).
func operatorHalted(tx *Tx, plan Item) bool {
	if plan.Coordinating || plan.SessionStop != nil || !approved(tx, plan) {
		return false
	}
	u, _ := fetch[Update](tx, "SELECT data FROM updates WHERE item=? AND (kind IN ('run','stop','approve','dropped','"+KindOverride+
		"') OR kind='dropping' AND author=?) ORDER BY id DESC LIMIT 1", plan.ID, operatorActor.Name)
	return u.ID != 0 && u.Kind != "run" && u.Kind != "approve"
}

// waitsOf are what plan waits on before it starts, or waited on when a session
// stopped it, and those of them that the operator set.
func waitsOf(plan Item) (all, operators []string) {
	all, own := plan.After, plan.SessionAfter
	if stop := plan.SessionStop; stop != nil && len(all) == 0 {
		all, own = stop.After, stop.SessionAfter
	}
	return all, without(all, own)
}

func without(ids, others []string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(others, id) })
}

// startable refuses a session to start work of plan that the operator stopped,
// or had another session stop, or has wait on more than after names.
func startable(tx *Tx, a Actor, plan Item, after []string) error {
	if stop := plan.SessionStop; stop != nil && stop.Asked && tx.director(stop.By) != tx.director(a.Name) {
		return problem(403, "the operator had just spoken to the session that stopped %s: only they, or that session, start its work", plan.ID)
	}
	if operatorHalted(tx, plan) {
		return problem(403, "%s was stopped at the operator's word: only they start its work", plan.ID)
	}
	if _, theirs := waitsOf(plan); len(without(theirs, after)) > 0 {
		return problem(403, "the operator has %s wait on %s: only they lift that", plan.ID, strings.Join(without(theirs, after), ", "))
	}
	return nil
}

// transferable refuses a session's move of task to the plan r names, or out of
// its plan, where that would start what the operator did not approve or holds
// back, change an override they agreed, or end the session's own execution. A
// move that waited is checked again when it applies.
func transferable(tx *Tx, a Actor, r Request, task Item) error {
	if a.Role != "worker" || task.Kind != "task" {
		return nil
	}
	from, to := Root(tx, task), tx.item(r.Item.Plan)
	alone := slices.Contains(r.Set, "alone")
	starts, now := alone || begun(to), editedFields(r, task)
	line := cmp.Or(overridesLine(task.Body), overridesLine(now.Body))
	agreed := begun(from) && (from.State == "planned" || from.OneShot)
	switch {
	case task.ID == executionOwner(tx, a).ID:
		return problem(409, "moving %s to another plan would end this session: another session, or the operator, moves it", task.ID)
	case alone && !approved(tx, from):
		return problem(403, "%s is not approved, so %s cannot start on its own: only the operator approves it", from.ID, task.ID)
	case line != "" && (begun(from) || starts) && (!agreed || !starts):
		return problem(403, "only the operator moves a card with overrides, as %q opens, unless they agreed it and the other plan is approved too", line)
	case line != "" && starts && now.Body != task.Body:
		return keepsOverrides(task, r)
	}
	if q := NewStartHold(tx, task.ID); q > 0 {
		return problem(409, "%s waits on the answer to question %d, on its plan", task.ID, q)
	}
	if err := cmp.Or(openWork(tx, a, task), resettable(tx, task), startable(tx, a, from, nil)); err != nil {
		return err
	}
	if alone {
		return nil
	}
	if err := cmp.Or(openWork(tx, a, to), keepsInitiative(tx, task, from, to)); err != nil || !starts {
		return err
	}
	return wellFormed(tx, Item{ID: task.ID, Kind: "task", Plan: to.ID}, now)
}

// sessionRelinks allows a session to change the initiative of a plan, but not
// of its own, as that decides what private records it reads, nor of one with
// an open planning conversation, which the change would close.
func sessionRelinks(tx *Tx, a Actor, r Request, plan Item) error {
	owner := executionOwner(tx, a)
	if plan.ID == owner.ID || plan.ID == owner.Plan {
		return problem(403, "a session does not change which initiative its own plan is in: another session, or the operator, does")
	}
	if err := unattendedPlan(tx, plan); err != nil {
		return err
	}
	to := plan
	to.Initiative = r.Item.Initiative
	for _, t := range tx.ItemsOfPlan(plan.ID) {
		if err := keepsInitiative(tx, t, plan, to); err != nil {
			return err
		}
	}
	return nil
}

// keepsInitiative refuses a session to take task, by a change of its plan or
// of its plan's initiative, into another initiative, whose sessions could then
// undo a hold of recovery's or a move of the operator's that none could before
// (ofItsOwn).
func keepsInitiative(tx *Tx, task, from, to Item) error {
	in := initiativeOf(tx, to)
	if in == "" || in == initiativeOf(tx, from) || task.State == "done" {
		return nil // a dropped one can come back
	}
	if task.Held && task.HeldBy == HeldByRecovery || operatorMovedLast(tx, task) {
		return problem(403, "%s is held by recovery, or was moved by the operator: only they take it into %s", task.ID, in)
	}
	return nil
}
