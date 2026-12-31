package control

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// WaitingPlans are the plans that wait on other plans or tasks before they
// start, by number.
func (t *Tx) WaitingPlans() []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE "+waiting+byNumber)
}

// stoppedWaiting are the plans that wait on nothing now, but did when a session
// stopped them (SessionStop.After), and will again.
func (t *Tx) stoppedWaiting() []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE kind='plan' AND json_extract(data, '$.session_stop.after') IS NOT NULL AND NOT "+waiting+byNumber)
}

// setAfter makes plan wait on the plans and tasks after names: a later pass
// starts it once every one is done (StartWaiting). It refuses a plan that
// already runs, an unknown ID, a dropped one (deadEnd), and a
// wait that would close a cycle, a plan's wait on its own task included.
func setAfter(tx *Tx, plan *Item, after []string) error {
	if plan.Coordinating {
		return problem(409, "plan is already running; stop it before it waits on others")
	}
	var ids []string
	for _, id := range after {
		if id == "" || slices.Contains(ids, id) {
			continue
		}
		dep, ok := tx.Item(id)
		if !ok || dep.Kind != "plan" && dep.Kind != "task" {
			return problem(400, "%s is not a plan or task", id)
		}
		if deadEnd(tx, []string{id}, nil) != "" {
			return problem(400, "%s is dropped, or its plan is: reopen it first", id)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return problem(400, "--after names no plan or task")
	}
	if waitsOn(tx, *plan, ids) {
		return problem(400, "dependency cycle: %s would wait on itself", plan.ID)
	}
	plan.After, plan.AfterNotice, plan.AfterSince = ids, "", time.Time{}
	return nil
}

// StartWaiting starts each waiting plan whose plans and tasks are all done
// (Satisfies: a task integrated into a plan's branch waits for its plan),
// as engine run would, in one update. A plan still waiting on one that
// stopped or failed stays waiting, and the operator is told once for each
// change in what stops it, as for a suspended task (noticeWaits). It sweeps
// the causes no pass will look at again, and returns the plans it started.
func (s Service) StartWaiting() (started []string, err error) {
	err = s.write(func(tx *Tx) error {
		for _, plan := range tx.WaitingPlans() {
			if s.startWaiting(tx, plan) {
				started = append(started, plan.ID)
			}
		}
		s.noticeWaits(tx)
		tx.sweepCauses()
		return nil
	})
	return started, err
}

func (s Service) startWaiting(tx *Tx, plan Item) bool {
	var after []Item
	for _, id := range plan.After {
		after = append(after, tx.item(id))
	}
	pending, stuck, _ := waitingOn(tx, plan.ID, after)
	if !pending && approved(tx, plan) && plan.State != "done" {
		body := fmt.Sprintf("started: %s done", strings.Join(plan.After, ", "))
		plan.After, plan.SessionAfter, plan.AfterNotice, plan.AfterSince, plan.Coordinating = nil, nil, "", time.Time{}, true
		plan.Version++
		tx.PutItem(plan)
		tx.AppendUpdate(coordinatorActor, Request{ID: plan.ID}, "run", fmt.Sprintf("%s (version %d)", body, plan.Version), s.now())
		return true
	}
	if note := strings.Join(stuck, "; "); noted(tx, plan, note, s.now()) {
		s.tellStuck(tx, plan, fmt.Sprintf("%s will not start: %d of the %d items it waits on cannot finish without you.", plan.ID, len(stuck), len(plan.After)),
			fmt.Sprintf("Waiting on %s: %s.\n\nengine run %s --after <ids> changes what it waits on, and engine plan stop %s drops the wait.", strings.Join(plan.After, ", "), note, plan.ID, plan.ID),
			"engine run "+plan.ID)
	}
	return false
}

// waitingOn reports whether any of deps still holds back a consumer in plan
// consumer, why each that cannot finish without the operator will not, and
// the item that stops it (whyStuck).
func waitingOn(tx *Tx, consumer string, deps []Item) (pending bool, stuck, by []string) {
	for _, dep := range deps {
		if satisfied(tx, consumer, dep) {
			continue
		}
		pending = true
		if why, item := whyStuck(tx, dep); why != "" {
			stuck, by = append(stuck, why), append(by, item)
		}
	}
	return pending, stuck, by
}

// noted records note as what stops item's wait and since when anything has,
// and reports whether it is news to tell. It is bookkeeping, not the card or
// its intent: it bumps no version, so an edit in flight is not refused for it.
func noted(tx *Tx, item Item, note string, now time.Time) bool {
	news := note != item.AfterNotice
	if !news && (note == "") == item.AfterSince.IsZero() {
		return false
	}
	item.AfterNotice = note
	switch {
	case note == "":
		item.AfterSince = time.Time{}
	case item.AfterSince.IsZero():
		item.AfterSince = now
	}
	tx.PutItem(item)
	return news && note != ""
}

func (s Service) tellStuck(tx *Tx, item Item, lead, detail, next string) {
	tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say", NoticeOf(NoticeStuck, lead, detail, next), s.now())
}

// whyStuck says why dep, a plan or task not yet done, will not finish
// without the operator: it was dropped, failed, was stopped, has a failed or stopped
// task, or its plan does not run and waits on nothing. It is empty while dep can still finish.
// by is the item the operator has to act on: dep, its task or its plan.
func whyStuck(tx *Tx, dep Item) (why, by string) {
	if dep.State == StateCancelled {
		return dep.ID + " was " + stands(dep), dep.ID
	}
	if plan := Root(tx, dep); plan.State == StateCancelled {
		return fmt.Sprintf("%s's plan %s was %s", dep.ID, plan.ID, stands(plan)), plan.ID
	}
	if dep.Kind == "task" && dep.State == "failed" {
		return dep.ID + " failed", dep.ID
	}
	if dep.Kind == "task" && dep.Held {
		return dep.ID + " is stopped", dep.ID
	}
	if dep.Kind == "plan" {
		for _, task := range tx.ItemsOfPlan(dep.ID) {
			if task.State == "failed" {
				return dep.ID + " has a failed task", task.ID
			}
			if task.Held && task.State != StateCancelled {
				return dep.ID + " has a stopped task", task.ID
			}
		}
	}
	plan := Root(tx, dep)
	if plan.Coordinating || len(plan.After) > 0 {
		return "", ""
	}
	if dep.Kind == "task" {
		return fmt.Sprintf("%s's plan %s is not running", dep.ID, plan.ID), plan.ID
	}
	return dep.ID + " is not running", dep.ID
}
