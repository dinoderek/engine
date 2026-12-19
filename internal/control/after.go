package control

import (
	"fmt"
	"slices"
	"strings"
)

// WaitingPlans are the plans that wait on other plans or tasks before they
// start, by number.
func (t *Tx) WaitingPlans() []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE "+waiting+byNumber)
}

// setAfter makes plan wait on the plans and tasks after names: a later pass
// starts it once every one is done (StartWaiting). It refuses a plan that
// already runs, an unknown ID, one that can never be done (deadEnd), and a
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
			return problem(400, "%s can never be done: its plan was cancelled", id)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return problem(400, "--after names no plan or task")
	}
	if waitsOn(tx, *plan, ids) {
		return problem(400, "dependency cycle: %s would wait on itself", plan.ID)
	}
	plan.After, plan.AfterNotice = ids, ""
	return nil
}

// StartWaiting starts each waiting plan whose plans and tasks are all done
// (Satisfies: a task integrated into a plan's branch waits for its plan),
// as engine run would, in one update. A plan still waiting on one that
// stopped or failed stays waiting, and the operator is told once for each
// change in what stops it. It returns the plans it started.
func (s Service) StartWaiting() (started []string, err error) {
	err = s.write(func(tx *Tx) error {
		for _, plan := range tx.WaitingPlans() {
			if s.startWaiting(tx, plan) {
				started = append(started, plan.ID)
			}
		}
		return nil
	})
	return started, err
}

func (s Service) startWaiting(tx *Tx, plan Item) bool {
	var stuck []string
	pending := false
	for _, id := range plan.After {
		dep := tx.item(id)
		if satisfied(tx, plan.ID, dep) {
			continue
		}
		pending = true
		if why := whyStuck(tx, dep); why != "" {
			stuck = append(stuck, why)
		}
	}
	if !pending && approved(tx, plan) && plan.State != "done" {
		body := fmt.Sprintf("started: %s done", strings.Join(plan.After, ", "))
		plan.After, plan.AfterNotice, plan.Coordinating = nil, "", true
		plan.Version++
		tx.PutItem(plan)
		tx.AppendUpdate(coordinatorActor, Request{ID: plan.ID}, "run", fmt.Sprintf("%s (version %d)", body, plan.Version), s.now())
		return true
	}
	note := strings.Join(stuck, "; ")
	if note == plan.AfterNotice {
		return false
	}
	// What the operator was told is bookkeeping, not the card or its intent:
	// it bumps no version, so an edit in flight is not refused for it.
	plan.AfterNotice = note
	tx.PutItem(plan)
	if note != "" {
		tx.AppendMessage(coordinatorActor, Request{ID: plan.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
			fmt.Sprintf("%s will not start: %d of the %d items it waits on cannot finish without you.", plan.ID, len(stuck), len(plan.After)),
			fmt.Sprintf("Waiting on %s: %s.\n\nengine run %s --after <ids> changes what it waits on, and engine plan stop %s drops the wait.", strings.Join(plan.After, ", "), note, plan.ID, plan.ID),
			"engine run "+plan.ID), s.now())
	}
	return false
}

// whyStuck says why dep, a plan or task not yet done, will not finish
// without the operator: it was cancelled, failed, was stopped, has a failed or stopped
// task, or its plan does not run and waits on nothing. It is empty while dep can still finish.
func whyStuck(tx *Tx, dep Item) string {
	if dep.State == StateCancelled {
		return dep.ID + " was cancelled"
	}
	if plan := Root(tx, dep); plan.State == StateCancelled {
		return fmt.Sprintf("%s's plan %s was cancelled", dep.ID, plan.ID)
	}
	if dep.Kind == "task" && dep.State == "failed" {
		return dep.ID + " failed"
	}
	if dep.Kind == "task" && dep.Held {
		return dep.ID + " is stopped"
	}
	if dep.Kind == "plan" {
		for _, task := range tx.ItemsOfPlan(dep.ID) {
			if task.State == "failed" {
				return dep.ID + " has a failed task"
			}
			if task.Held {
				return dep.ID + " has a stopped task"
			}
		}
	}
	plan := Root(tx, dep)
	if plan.Coordinating || len(plan.After) > 0 {
		return ""
	}
	if dep.Kind == "task" {
		return fmt.Sprintf("%s's plan %s is not running", dep.ID, plan.ID)
	}
	return dep.ID + " is not running"
}
