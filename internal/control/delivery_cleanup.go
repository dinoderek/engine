package control

import (
	"fmt"
	"slices"
	"strings"
)

// After a plan's verified delivery the coordinator releases each integrated
// task's kept worktree and branch, and deletes the plan's integration branch
// from origin. The plan keeps its records: the delivery, each task's
// integration and evidence, the PR and the rollback. Only the coordinator
// records the cleanup, in process.

// KindDeliveryCleaned is the plan's update once its delivery's cleanup is
// done.
const KindDeliveryCleaned = "delivery-cleaned"

// TaskReleased reports whether the cleanup released task's kept worktree
// and branch.
func (d *PlanDelivery) TaskReleased(task string) bool {
	return d != nil && slices.Contains(d.ReleasedTasks, task)
}

// BranchSettled reports whether the cleanup is done with the plan's
// integration branch: deleted from origin, or kept there at another tip.
func (d *PlanDelivery) BranchSettled() bool {
	return d != nil && (d.BranchDeleted || d.BranchKept != "")
}

// CleanupPending reports whether a delivered plan's cleanup has work left:
// its branch, or an integrated task among tasks not yet released. One that
// ended with nothing to deliver has only its branch, once that was created.
func CleanupPending(plan Item, tasks []Item) bool {
	d := plan.Delivered
	if d == nil {
		return plan.NoChange != nil && !plan.NoChange.branchSettled() && plan.Integration != nil && plan.Integration.Tip != ""
	}
	return !d.BranchSettled() || slices.ContainsFunc(tasks, func(t Item) bool { return t.Integrated != nil && !d.TaskReleased(t.ID) })
}

// RecordTaskReleased records that the cleanup is done with task's kept
// worktree and branch: released, or what it could not release told to the
// operator. Its plan is delivered and it is integrated. The same again is a
// no-op.
func (s Service) RecordTaskReleased(task string) error {
	return s.write(func(tx *Tx) error {
		item, ok := tx.Item(task)
		if !ok || item.Kind != "task" || item.Integrated == nil {
			return problem(404, "%s is no integrated task", task)
		}
		plan := Root(tx, item)
		if plan.Delivered == nil {
			return problem(409, "%s is not delivered", plan.ID)
		}
		if plan.Delivered.TaskReleased(task) {
			return nil
		}
		d := *plan.Delivered
		d.ReleasedTasks = append(slices.Clone(d.ReleasedTasks), task)
		s.putCleanup(tx, plan, d)
		return nil
	})
}

// RecordBranchDeleted records that the cleanup deleted the integration branch
// of a plan that is delivered, or ended with nothing to deliver, from origin,
// or found it gone; with kept, that origin holds it at that tip, which engine
// did not put it at, so it stays. The same again is a no-op. A plan reopened
// while its unused branch was being deleted needs a new one.
func (s Service) RecordBranchDeleted(plan, kept string) error {
	return s.write(func(tx *Tx) error {
		p, ok := tx.Item(plan)
		switch {
		case !ok || p.Kind != "plan":
			return problem(404, "unknown plan %s", plan)
		case kept == "" && unusedReopened(p):
			p.Integration = &Integration{Branch: p.Integration.Branch}
			tx.PutItem(p)
			return nil
		case p.Delivered == nil && p.NoChange == nil:
			return problem(409, "%s is not delivered", plan)
		case kept != "" && !headRe.MatchString(kept):
			return problem(400, "a kept branch's tip must be a full 40-character commit")
		case p.Delivered == nil:
			s.settleUnused(tx, p, kept)
			return nil
		case p.Delivered.BranchSettled():
			return nil
		}
		d := *p.Delivered
		d.BranchDeleted, d.BranchKept = kept == "", kept
		s.putCleanup(tx, p, d)
		return nil
	})
}

// unusedReopened reports whether plan is open again with a branch nothing was
// integrated into, and no call on it under way: once deleted, it may be created
// afresh.
func unusedReopened(plan Item) bool {
	in := plan.Integration
	return plan.State != "done" && plan.Delivered == nil && plan.NoChange == nil && in.Usable() && !in.Integrated() && in.Call == nil
}

// settleUnused records what became of the integration branch of plan, which
// ended with nothing to deliver. Deleted, only its name is kept, so the plan,
// if reopened, has it created again.
func (s Service) settleUnused(tx *Tx, plan Item, kept string) {
	if plan.NoChange.branchSettled() {
		return
	}
	n := *plan.NoChange
	n.BranchDeleted, n.BranchKept = kept == "", kept
	plan.NoChange = &n
	if kept == "" {
		plan.Integration = &Integration{Branch: plan.Integration.Branch}
	}
	tx.PutItem(plan)
	what := fmt.Sprintf("deleted %s from origin", plan.Integration.Branch)
	if kept != "" {
		what = fmt.Sprintf("kept origin's %s, at %s, which engine did not put there", plan.Integration.Branch, kept)
	}
	tx.AppendUpdate(coordinatorActor, Request{ID: plan.ID}, KindDeliveryCleaned, "Cleaned up after ending with nothing to deliver: "+what, s.now())
}

// putCleanup stores plan's delivery d, and once its cleanup is done, says
// so on the plan, with what stays for the operator.
func (s Service) putCleanup(tx *Tx, plan Item, d PlanDelivery) {
	plan.Delivered = &d
	tx.PutItem(plan)
	tasks := tx.ItemsOfPlan(plan.ID)
	if CleanupPending(plan, tasks) {
		return
	}
	var released []string
	for _, t := range tasks {
		if d.TaskReleased(t.ID) {
			released = append(released, t.ID)
		}
	}
	branch := fmt.Sprintf("deleted %s from origin", plan.Integration.Branch)
	if d.BranchKept != "" {
		branch = fmt.Sprintf("kept origin's %s, at %s, which engine did not put there", plan.Integration.Branch, d.BranchKept)
	}
	what := "no integrated task's worktree to release"
	if len(released) > 0 {
		what = "settled the kept worktrees and branches of " + strings.Join(released, ", ") + ": released, or told to you where not"
	}
	tx.AppendUpdate(coordinatorActor, Request{ID: plan.ID}, KindDeliveryCleaned, fmt.Sprintf(
		"Cleaned up after the delivery: %s; %s, last at %s. Kept: the delivery record, each task's integration and evidence, %s, and the rollback: %s",
		what, branch, d.Head, d.PR, d.Rollback), s.now())
}
