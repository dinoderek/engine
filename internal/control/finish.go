package control

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// OpTaskFinish is a task's session finishing it without a change to land, and
// KindFinished its update.
const (
	OpTaskFinish = "task-finish"
	KindFinished = "finished"
)

// NoChange is a finish with nothing to land. Head is the commit a task's
// branch was at, which holds nothing of its own.
type NoChange struct {
	At   time.Time `json:"at"`
	Head string    `json:"head,omitempty"`
	// BranchDeleted and BranchKept are what the cleanup did with a plan's
	// integration branch on origin, as in PlanDelivery.
	BranchDeleted bool   `json:"branch_deleted,omitempty"`
	BranchKept    string `json:"branch_kept,omitempty"`
}

// branchSettled reports whether the cleanup is done with the branch of a plan
// that ended with nothing to deliver.
func (n *NoChange) branchSettled() bool { return n.BranchDeleted || n.BranchKept != "" }

// finishBase is the branch task's work starts from beside the default one:
// its plan's, in plan delivery, or "".
func finishBase(tx *Tx, task Item) string {
	if plan := Root(tx, task); EffectiveDelivery(plan) == DeliveryPlan && plan.Integration != nil {
		return plan.Integration.Branch
	}
	return ""
}

// checkNoChange has a finishing task's host read its worktree, branch and pull
// requests, outside the writer. Inside, only the same execution on the same
// base reuses the answer; without one the finish is refused.
func (s *Service) checkNoChange(a Actor, r Request) {
	var at Attempt
	var base string
	var status BranchStatus
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		if err := authorizeExecution(tx, a); err != nil {
			return err
		}
		item, now, err := finishing(tx, a, cmp.Or(WorkID(r.ID), r.ID))
		if err == nil {
			at, base = now, finishBase(tx, item)
		}
		return err
	})
	if err == nil && s.CheckUnchanged != nil {
		status = s.CheckUnchanged(at, base)
	}
	s.CheckUnchanged = func(now Attempt, onto string) BranchStatus {
		if now.ID == at.ID && now.Host == at.Host && now.RunID == at.RunID && now.Branch == at.Branch && onto == base {
			return status
		}
		return BranchStatus{}
	}
}

// finishTask ends a task that changed nothing, by its own session, which
// says in one line what came of it. The task is done in either delivery mode,
// so what waits for it goes on, and nothing of it is reviewed, merged or
// integrated: its host confirms that there is nothing.
func (s Service) finishTask(tx *Tx, a Actor, r Request) (Response, error) {
	item, at, err := finishing(tx, a, r.ID)
	if err != nil {
		return Response{}, err
	}
	result := strings.TrimSpace(r.Result)
	if result == "" {
		return Response{}, problem(400, "a finish says what came of the task, in one line: --result")
	}
	var status BranchStatus
	if s.CheckUnchanged != nil {
		status = s.CheckUnchanged(at, finishBase(tx, item))
	}
	if status.Head == "" && status.Problem == "" {
		status.Problem = "its worktree on " + at.Host + " could not be read"
	}
	if status.Problem != "" {
		return Response{}, problem(409, "%s cannot finish without a change: %s", item.ID, status.Problem)
	}
	now := s.now()
	leaveFinal(tx, a, item, "its task finished without a change", now)
	if item.Integrated != nil {
		// Reopened with nothing to add: what it integrated stands.
		item.State, item.Result = "done", cmp.Or(item.Result, result)
	} else {
		item.State, item.Result, item.NoChange = "done", result, &NoChange{At: now, Head: status.Head}
	}
	item.PreviousBases, item.ReplayCommits = nil, nil
	item.Version++
	tx.PutItem(item)
	u := tx.AppendUpdate(a, Request{ID: item.ID}, KindFinished, "Finished without a change: "+result, now)
	u.Result = result
	tx.PutUpdate(u)
	return Response{Item: &item, Updates: []Update{u},
		Next: "Tear down what you provisioned, run engine task cleaned " + item.ID + ", then end your turn."}, nil
}

// finishing is the task id that a's session may finish without a change as
// the server's records stand, and its execution: its host still has to
// confirm that the worktree holds none.
func finishing(tx *Tx, a Actor, id string) (Item, Attempt, error) {
	item, ok := tx.Item(id)
	if !ok || item.Kind != "task" {
		return Item{}, Attempt{}, problem(404, "unknown task")
	}
	if a.Role != "worker" || a.Attempt != item.Attempt {
		return Item{}, Attempt{}, problem(403, "only %s's own execution finishes it", item.ID)
	}
	at := tx.attempt(item.Attempt)
	_, queued := tx.QueueEntry(item.ID)
	waits := slices.IndexFunc(item.Depends, func(dep string) bool { return !satisfied(tx, item.Plan, tx.item(dep)) })
	plan := Root(tx, item)
	var err error
	switch {
	case at.State == "dispatching" || at.Branch == "":
		err = problem(409, "%s's session is not recorded as started yet: try again in a minute", item.ID)
	case OwnQuestion(tx, item.ID) > 0:
		err = problem(409, "%s has an open question: finish once it is answered", item.ID)
	case item.State != "running" && item.State != "in-review":
		err = problem(409, "%s is %s: only a running task finishes", item.ID, StateWord(item.State))
	case item.Dropped != nil || item.PlanMove != nil || plan.Dropped != nil:
		err = problem(409, "%s is about to be dropped or moved", item.ID)
	case item.PR != "":
		err = problem(409, "%s has a pull request, %s: finish without a change needs none", item.ID, item.PR)
	case queued:
		err = problem(409, "%s has a merge or integration requested, so it has a change", item.ID)
	case waits >= 0:
		err = problem(409, "%s waits for %s: run engine task wait %s --after %s", item.ID, item.Depends[waits], item.ID, item.Depends[waits])
	case leavesUndelivered(tx, plan, item):
		err = problem(409, "%s's branch holds work, and no task is left to deliver it once %s finishes: deliver it", plan.ID, item.ID)
	default:
		err = underWay(tx, item)
	}
	return item, at, err
}

// leavesUndelivered reports whether plan's branch holds work that item is to
// deliver, as its final task or the last one open.
func leavesUndelivered(tx *Tx, plan, item Item) bool {
	if EffectiveDelivery(plan) != DeliveryPlan || !plan.Integration.Integrated() {
		return false
	}
	final, _ := planAcceptance(tx, plan)
	return final == item.ID || !slices.ContainsFunc(tx.ItemsOfPlan(plan.ID), func(t Item) bool { return t.ID != item.ID && !Closed(t.State) })
}

// EndsUnchanged reports whether plan, in plan delivery, is over with nothing
// to deliver: every task is done or dropped, one finished without a change,
// and nothing was integrated into its branch.
func EndsUnchanged(plan Item, tasks []Item) bool {
	in := plan.Integration
	return EffectiveDelivery(plan) == DeliveryPlan && plan.State == "planned" && plan.Delivered == nil &&
		!in.Integrated() && (in == nil || in.Call == nil) &&
		tasksDone(tasks) && slices.ContainsFunc(tasks, func(t Item) bool { return t.State == "done" && t.NoChange != nil })
}
