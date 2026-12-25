package control

import (
	"strings"
	"unicode/utf8"
)

// stopTask is the operator's stop of a task's execution, in one
// transaction (halt): r.Body, when given, says why. A task with no execution
// to end, such as a todo or finished one, or whose dispatch is in flight or
// unresolved, is refused.
func (s Service) stopTask(tx *Tx, a Actor, r Request) (Response, error) {
	item, err := heldTarget(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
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
	return s.halt(tx, a, item, at, cause{who: "the operator stopped the task", why: why}), nil
}

// stopWhy is the reason a stop gives, trimmed, empty when it gives none.
func stopWhy(r Request) (string, error) {
	why := strings.TrimSpace(r.Body)
	if n := utf8.RuneCountInString(why); n > DetailRunes {
		return "", problem(400, "the reason has %d characters; the limit is %d", n, DetailRunes)
	}
	return why, nil
}

// cause is who stopped a task, as its updates say it, why, when told, and
// the hold it leaves (Item.HeldBy).
type cause struct{ who, why, heldBy string }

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
// the coordinator to end before its next launch (Ending).
func (s Service) halt(tx *Tx, a Actor, item Item, at Attempt, by cause) Response {
	kind, text := "execution-ended", EndStopped+": "+by.who+"; it is held until resumed"
	if at.State == "dispatching" {
		at.Ending = EndStopped
		kind, text = "stopped", text+", and its refused dispatch ends on the coordinator's next pass"
	} else {
		at.State, at.Ended, at.Reason = "ended", s.now(), EndStopped
	}
	item.Held, item.HeldBy = true, by.heldBy
	item = s.park(tx, a, item, at, by.who)
	u := tx.AppendUpdate(a, Request{ID: item.ID}, kind, because(text, by.why), s.now())
	return Response{Item: &item, Attempt: &at, Updates: append([]Update{u}, s.withdrawQuestions(tx, item, by.who)...)}
}

// park returns item to todo in the transaction that ends its execution, at
// as ended: it leaves its merge or integration queue and its repository's
// finalisation turn, each telling why.
func (s Service) park(tx *Tx, a Actor, item Item, at Attempt, why string) Item {
	withdraw(tx, a, item, why, s.now())
	leaveFinal(tx, a, item, why, s.now())
	tx.PutAttempt(at)
	item.State = "todo"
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

// endRefusedDispatch ends at, a refused dispatch the operator stopped or
// moved (Ending), EndRefused, instead of launching it again: the
// coordinator's own step before each launch (CheckDispatch). A stop has
// already held the task; a move's next dispatch goes where it says.
func (s Service) endRefusedDispatch(tx *Tx, item Item, at Attempt) {
	at.State, at.Ended, at.Reason, at.Launching, at.ReplayWait = "ended", s.now(), EndRefused, false, ""
	tx.PutAttempt(at)
	item.Version++
	tx.PutItem(item)
	text := "the operator stopped the task; it is held until resumed"
	if !item.Held {
		text = "the operator stopped the task, since resumed"
	}
	if at.Ending == EndMoved {
		text = "the operator moved the task; it is dispatched again " + moveWhere(at)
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
	return Response{Item: &item}, nil
}

// heldTarget is the task an operator's stop, resume or move names, checked:
// a version, when given, must be the task's current one, and a cancelled task
// is refused.
func heldTarget(tx *Tx, a Actor, r Request) (Item, error) {
	if err := operator(a); err != nil {
		return Item{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" {
		return Item{}, problem(404, "unknown task")
	}
	if r.Version != 0 && r.Version != item.Version {
		return Item{}, problem(409, "version is %d", item.Version)
	}
	if item.State == StateCancelled {
		return Item{}, problem(409, "%s is cancelled", item.ID)
	}
	return item, nil
}

// unreleased selects the attempts ended moved, stopped or waiting that opened
// a window no release has closed yet.
const unreleased = "json_extract(data, '$.reason') IN ('" + EndMoved + "','" + EndStopped + "','" + EndWaiting + "')" +
	" AND json_extract(data, '$.window')<>'' AND json_extract(data, '$.move_released') IS NULL"

// unreleasedSchema indexes them: few, whatever the number of attempts.
const unreleasedSchema = "CREATE INDEX IF NOT EXISTS attempts_unreleased ON attempts(state) WHERE " + unreleased + ";\n"

// UncoordinatedLeft are the unreleased attempts of tasks whose plan's
// coordination is stopped, whatever state the task is in since, oldest
// first. One whose window a later attempt took over, or a stopped one that a
// later attempt went on from, has nothing left to release.
func (t *Tx) UncoordinatedLeft() []Attempt {
	return fetchAll[Attempt](t, "SELECT data FROM attempts INDEXED BY attempts_unreleased WHERE state='ended' AND "+unreleased+
		" AND (SELECT p.coordinating FROM items i CROSS JOIN items p ON p.id=i.plan WHERE i.id=attempts.item)=0"+
		" AND NOT EXISTS (SELECT 1 FROM attempts n INDEXED BY attempts_item WHERE n.item=attempts.item"+
		" AND CAST(substr(n.id, 2) AS INTEGER)>CAST(substr(attempts.id, 2) AS INTEGER) AND json_extract(n.data, '$.window')<>''"+
		" AND (n.host=attempts.host OR json_extract(attempts.data, '$.reason')='"+EndStopped+"'))"+byNumber)
}
