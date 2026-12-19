package control

import (
	"cmp"
	"fmt"
)

// The internal transitions recovery's dispatch class applies, in process
// only: no credential reaches them over the API, and the operator's attempt
// reconcile keeps its own operator-only operation. Each acts on one
// attempt and run, so applying it again after an uncertain end finds the
// attempt ended and changes nothing.

// Reassign ends task attempt id's reserved dispatch, of run, so placement
// starts the task on another host or harness: the attempt ends EndRefused,
// as a refusal for the host's own setup does, and its host and harness are
// avoided for RefusedHold. Its item must still be at version, and still
// coordinated; a dispatch with a launch in flight or of unknown outcome, a
// planner's, or one the operator's stop or move ends, is refused (409): an
// unknown outcome never lets a second worker start. why says what recovery
// saw.
func (s Service) Reassign(id, run string, version int, why string) (Attempt, error) {
	var out Attempt
	err := s.write(func(tx *Tx) error {
		at, item, err := reservedDispatch(tx, id, run)
		if err != nil || at.State == "ended" {
			out = at
			return err
		}
		switch {
		case at.Launching || at.Unresolved:
			return problem(409, "%s's launch is in flight or its outcome is unknown: it is never reassigned", at.ID)
		case item.Version != version:
			return problem(409, "version is %d", item.Version)
		}
		now := s.now()
		at.State, at.Ended, at.Reason = "ended", now, EndRefused
		at.Refusal, at.ReplayWait = cmp.Or(at.Refusal, "reassigned by recovery"), ""
		item.Version++
		if item.State == "running" {
			item.State = "todo"
		}
		tx.PutItem(item)
		tx.PutAttempt(at)
		tx.AppendUpdate(coordinatorActor, Request{ID: item.ID}, "say", fmt.Sprintf("Recovery reassigned %s: it ended dispatch %s to %s with %s, as %s. "+
			"The task goes to the next eligible host and harness; %s with %s is avoided for %s.", item.ID, at.ID, at.Host, at.Harness, why, at.Host, at.Harness, RefusedHold), now)
		out = at
		return nil
	})
	return out, err
}

// EndUnlaunched ends task attempt id's reserved dispatch, of run, as never
// launched, after a successful read of its host showed nothing of it: the
// rule and transition of the operator's attempt reconcile, as the
// coordinator. The attempt ends vanished and its task goes back to todo;
// evidence says what the host read showed.
func (s Service) EndUnlaunched(id, run, evidence string) (Attempt, error) {
	var out Attempt
	err := s.write(func(tx *Tx) error {
		at, _, err := reservedDispatch(tx, id, run)
		if err != nil || at.State == "ended" {
			out = at
			return err
		}
		out = s.endUnlaunched(tx, coordinatorActor, at, evidence)
		return nil
	})
	return out, err
}

// reservedDispatch is attempt id, of run, ended or still its task's
// reserved dispatch while the task's plan coordinates and no stop or move
// of the operator's ends it, with its item; any other is refused (404,
// 409).
func reservedDispatch(tx *Tx, id, run string) (Attempt, Item, error) {
	at, ok := tx.Attempt(id)
	if !ok {
		return Attempt{}, Item{}, problem(404, "unknown execution")
	}
	item := tx.item(at.Item)
	switch {
	case at.RunID != run:
		return Attempt{}, Item{}, problem(409, "%s's run is %s, not %s", at.ID, at.RunID, run)
	case at.State == "ended":
		return at, item, nil
	case item.Kind != "task":
		return Attempt{}, Item{}, problem(409, "a planner's dispatch is retried each pass, never ended by recovery")
	case item.Attempt != at.ID || at.State != "dispatching":
		return Attempt{}, Item{}, problem(409, "dispatch is no longer current")
	case !dispatchIntent(tx, item):
		return Attempt{}, Item{}, problem(409, "coordination was stopped")
	case at.Ending != "":
		return Attempt{}, Item{}, problem(409, "the operator's %s ends %s", at.Ending, at.ID)
	}
	return at, item, nil
}
