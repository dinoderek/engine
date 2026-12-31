package control

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// stopTask is the stop of a task's execution by the operator, or by another
// session (directing), whom they are told of, in one
// transaction (halt): r.Body, when given, says why. A task with no execution
// to end, such as a todo or finished one, or whose dispatch is in flight or
// unresolved, is refused, but the operator takes over a session's hold.
func (s Service) stopTask(tx *Tx, a Actor, r Request) (Response, error) {
	item, err := heldTarget(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	if a.Role == "operator" && item.Held && slices.Contains([]string{HeldByInitiative, HeldByAsked, HeldBySession}, item.HeldBy) {
		return s.keepHeld(tx, a, item, why), nil
	}
	at, ok := tx.Attempt(item.Attempt)
	if !ok || at.State == "ended" || item.State == "done" || item.State == "failed" || at.Ending == EndStopped {
		return Response{}, problem(409, "task %s has no running execution to stop", item.ID)
	}
	if at.State == "dispatching" && !RefusedDispatch(at) {
		// The host may still open its window, which an ended attempt's
		// record would never name: no pass could release it.
		return Response{}, inFlight(item, at, "stop")
	}
	by := cause{director: tx.director(a.Name), why: why}
	by.who = directorText(by.director) + " stopped the task"
	if by.director != "" {
		by.heldBy = HeldByInitiative
		if s.asked(tx, a) {
			by.heldBy = HeldByAsked
		}
	}
	out := s.halt(tx, a, item, at, by)
	s.tellDirected(tx, a, tx.item(item.Plan), Parts{Lead: "stopped " + item.ID + " of " + item.Plan, Detail: "Why: " + why, Next: "engine task resume " + item.ID})
	return out, nil
}

// keepHeld makes the hold of item, which a session stopped, the operator's own.
func (s Service) keepHeld(tx *Tx, a Actor, item Item, why string) Response {
	item.HeldBy = ""
	item.Version++
	tx.PutItem(item)
	u := tx.AppendUpdate(a, Request{ID: item.ID}, "held", because("the operator took over the hold: only they resume the task", why), s.now())
	return Response{Item: &item, Updates: []Update{u}}
}

// stopWhy is the reason a stop gives, trimmed, empty when it gives none.
func stopWhy(r Request) (string, error) {
	why := strings.TrimSpace(r.Body)
	if n := utf8.RuneCountInString(why); n > DetailRunes {
		return "", problem(400, "the reason has %d characters; the limit is %d", n, DetailRunes)
	}
	return why, nil
}

// cause is who stopped an item, as its updates say it, why, when told, and
// the hold it leaves (Item.HeldBy). A drop leaves none. director is the item
// whose session it was (Attempt.Director).
type cause struct {
	who, why, heldBy, director string
	dropped                    bool
}

// because is text with why, when there is one, as its reason.
func because(text, why string) string {
	if why == "" {
		return text
	}
	return text + ". Why: " + why
}

// halt stops item, whose execution at is, for by: the task is held, at
// ends EndStopped, the task returns to todo, leaving its queues, and its
// open questions are withdrawn. The hold is set before the attempt ends, so
// no pass can place the task in between. The coordinator then pushes the
// branch and closes the window, keeping both the worktree and the branch;
// nothing resumes until it has (Shelved). A refused dispatch
// (RefusedDispatch) is stopped alike, except that its attempt is left for
// the coordinator to end before its next launch (Ending). A drop stops a
// plan's planner session this way too.
func (s Service) halt(tx *Tx, a Actor, item Item, at Attempt, by cause) Response {
	kind, text := "execution-ended", EndStopped+": "+by.who
	at.Director = by.director
	if !by.dropped {
		text += "; it is held until resumed"
		item.Held, item.HeldBy = true, by.heldBy
	}
	if at.State == "dispatching" {
		at.Ending = EndStopped
		kind, text = "stopped", text+", and its refused dispatch ends on the coordinator's next pass"
	} else {
		at.State, at.Ended, at.Reason = "ended", s.now(), EndStopped
	}
	item = s.park(tx, a, item, at, by.who)
	u := tx.AppendUpdate(a, Request{ID: item.ID}, kind, because(text, by.why), s.now())
	return Response{Item: &item, Attempt: &at, Updates: append([]Update{u}, s.withdrawQuestions(tx, item, by.who)...)}
}

// park returns item, a task, to todo in the transaction that ends its
// execution, at as ended: it leaves its merge or integration queue and its
// repository's finalisation turn, each telling why. A plan keeps its state.
func (s Service) park(tx *Tx, a Actor, item Item, at Attempt, why string) Item {
	withdraw(tx, a, item, why, s.now())
	leaveFinal(tx, a, item, why, s.now())
	tx.PutAttempt(at)
	if item.Kind == "task" {
		item.State = "todo"
	}
	item.Version++
	tx.PutItem(item)
	return item
}

// inFlight is the refusal of a stop, move or wait (verb) of a task
// whose attempt is dispatching with no refusal its host has answered since
// its latest launch: that launch is in flight, or its outcome unresolved.
func inFlight(item Item, at Attempt, verb string) error {
	return problem(409, "task %s's dispatch is still in flight, or its outcome is unresolved; %s it once its session has started or its host has refused it. "+
		"If its outcome stays unresolved and its host shows nothing of it, end it with engine attempt reconcile %s <evidence>", item.ID, verb, at.ID)
}

// endRefusedDispatch ends at, a refused dispatch that was stopped or
// moved (Ending), EndRefused, instead of launching it again: the
// coordinator's own step before each launch (CheckDispatch). A stop has
// already held the task; a move's next dispatch goes where it says.
func (s Service) endRefusedDispatch(tx *Tx, item Item, at Attempt) {
	at.State, at.Ended, at.Reason, at.Launching, at.ReplayWait = "ended", s.now(), EndRefused, false, ""
	tx.PutAttempt(at)
	item.Version++
	tx.PutItem(item)
	who := at.DirectedBy()
	text := who + " stopped the task; it is held until resumed"
	switch {
	case item.State == StateCancelled:
		text = item.Dropped.DirectedBy() + " dropped the " + item.Kind
	case at.Ending == EndStopped && !item.Held:
		text = who + " stopped the task, since resumed or overridden"
	case at.Ending == EndMoved:
		text = who + " moved the task; it is dispatched again " + moveWhere(at)
	}
	tx.AppendUpdate(Actor{Name: "coordinator", Role: "coordinator"}, Request{ID: item.ID}, "execution-ended",
		EndRefused+": ended the refused dispatch without launching it again, as "+text, s.now())
}

// resumeTask lifts a task's hold, whoever set it. Its next dispatch resumes the branch its
// earlier attempt left.
func (s Service) resumeTask(tx *Tx, a Actor, r Request) (Response, error) {
	item, err := heldTarget(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	if !item.Held {
		return Response{}, problem(409, "task %s is not held", item.ID)
	}
	item.Held, item.HeldBy = false, ""
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "resumed", "the hold was lifted; the task is dispatched again as a resume", s.now())
	s.tellDirected(tx, a, tx.item(item.Plan), Parts{Lead: "resumed " + item.ID + " of " + item.Plan, Next: "engine task stop " + item.ID})
	return Response{Item: &item}, nil
}

// heldTarget is the task that a stop, resume or move by the operator or
// another session names, checked:
// a version, when given, must be the task's current one, and a dropped task
// is refused.
func heldTarget(tx *Tx, a Actor, r Request) (Item, error) {
	if err := manages(a); err != nil {
		return Item{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" {
		return Item{}, problem(404, "unknown task")
	}
	if err := given(r, item); err != nil {
		return Item{}, err
	}
	if item.State == StateCancelled {
		return Item{}, problem(409, "%s is dropped", item.ID)
	}
	return item, nil
}

// unreleased selects the attempts ended moved, stopped or waiting that opened
// a window no release has closed yet.
const unreleased = "json_extract(data, '$.reason') IN ('" + EndMoved + "','" + EndStopped + "','" + EndWaiting + "')" +
	" AND json_extract(data, '$.window')<>'' AND json_extract(data, '$.move_released') IS NULL"

// unreleasedSchema indexes them: few, whatever the number of attempts.
const unreleasedSchema = "CREATE INDEX IF NOT EXISTS attempts_unreleased ON attempts(state) WHERE " + unreleased + ";\n"

// UncoordinatedLeft are the unreleased attempts no plan's own pass releases,
// oldest first: those of tasks whose plan's coordination is stopped, whatever
// state the task is in since, of deleted tasks, and of planners a drop
// stopped. One whose window a later attempt took over, or a stopped one that a
// later attempt went on from, has nothing left to release.
func (t *Tx) UncoordinatedLeft() []Attempt {
	return fetchAll[Attempt](t, "SELECT data FROM attempts INDEXED BY attempts_unreleased WHERE state='ended' AND "+unreleased+
		" AND (SELECT CASE i.kind WHEN 'plan' THEN json_extract(attempts.data, '$.reason')='"+EndStopped+"'"+
		" WHEN 'task' THEN p.coordinating=0 OR json_extract(i.data, '$.deleted') IS NOT NULL END"+
		" FROM items i LEFT JOIN items p ON p.id=i.plan WHERE i.id=attempts.item)"+
		" AND NOT EXISTS (SELECT 1 FROM attempts n INDEXED BY attempts_item WHERE n.item=attempts.item"+
		" AND CAST(substr(n.id, 2) AS INTEGER)>CAST(substr(attempts.id, 2) AS INTEGER) AND json_extract(n.data, '$.window')<>''"+
		" AND (n.host=attempts.host OR json_extract(attempts.data, '$.reason')='"+EndStopped+"'))"+byNumber)
}
