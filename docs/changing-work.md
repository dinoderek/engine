# Changing work

> **Owns:** dropping, reopening, deleting and restoring plans and tasks, and what each leaves. **Not here:** stopping work to go on later (`control-server.md`, "Stopping"), editing cards (`control-server.md`), what a plan needs to deliver (`plan-delivery.md`, "Acceptance rule").

`engine drop|reopen|delete|restore <plan-or-task>...` takes any mix of names
and IDs, in one transaction: when one is refused, nothing changes. The reply's
`changes` says where each item stands and what was stopped, withdrawn or left
waiting. A one-shot's task and its managed plan always change together.

Only the operator runs them, but a planner deletes a card of its own plan that
no session ever ran.

People read "dropped"; the stored state and the API say `cancelled`.

## Drop

A drop works on any item not `done`: it stops the session, a planner's too,
leaves the queues and the finalisation turn, and withdraws open questions.
A planner's worktree stays.

A plan takes its unfinished tasks with it, and closes the sessions its done
tasks still have open, cutting their cleanup short. Work that waits on a dropped item
stays waiting, and the reply names it; a new dependency on one is refused.

**Cleanup** of a dropped task, its plan stopped or not (`reconcile.NextDropStep`):

1. on each host, push its branch and close its window;
2. close its PR, if on the task's own branch: a plan's final PR stays;
3. remove its worktree and local branch, if `origin`'s has every commit and
   nothing is uncommitted.

GitHub keeps every branch. A failed step is retried, endlessly, before the
next. The operator hears once of a long hold-up and of what is left.

**In flight.** During a merge, integration or launch, the drop is recorded
(`dropped.pending`), and the first coordinator pass after the call ends applies
it (`control.ApplyDrops`). If the merge or integration landed, the task is
done, its drop is void and the operator is told; a plan's drop still takes the
rest of the plan. A sync, or an integration of the final task, voids no drop,
and its commit stays on the branch. `engine attempt reconcile` ends a launch
with no known outcome. A merge call with no answer does not hold the drop, and
is not made again, as it could merge dropped work: the operator is asked to
check the PR. So too an integration whose branch is gone or moved.

**The rest of the plan** goes on, and finishes once at least one task is done
and none is open. A plan with every task dropped, or in plan delivery without a
single final task, does not finish: the reply and `engine summary` say so. A
drop, delete or edit that makes another task the final one names it in the
reply and tells its session.

## Reopen

A task returns to `todo`, still held if it was, which ends its cleanup. Its next
session resumes its branch, from `origin` if need be, and is told of a PR the
drop closed. A plan returns to the state and approval it had, with the tasks
dropped with it and none dropped separately, and waits for `engine run`.
Reopening a drop that still waits calls it off.

A task is not reopened while its plan is dropped or done, while its plan's
final task delivers, or where that closes a cycle of waits.

## Delete

A delete drops the item if it is open, then marks it (`deleted`). A read by its
ID still shows it, and no list, report or message names it. The coordinator's
notices about it are on its plan, or its repository. A plan takes all its
tasks. A task that is done, or has a commit on its plan's branch, which a
delivery reads, and a plan holding one, is refused. A merge that lands late
brings a deleted plan back as dropped.

Every store query that lists items, or their records, carries the `live`
condition (`internal/control/delete.go`). A new read operation joins
`TestNoListShowsADeletedPlanOrTask`, which walks them.

## Restore

An item that was open is reopened, unless a reopen would be refused; one
already dropped stays dropped. A plan brings back the tasks deleted with it,
and is not started. A task whose plan is deleted returns only with that plan;
one whose plan is dropped reopens with the plan.
