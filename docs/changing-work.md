# Changing work

> **Owns:** dropping, reopening, deleting and restoring plans and tasks, and what each leaves. **Not here:** stopping work to go on later (`control-server.md`, "Stopping"), editing cards (`control-server.md`), what a plan needs to deliver (`plan-delivery.md`, "Acceptance rule").

`engine drop|reopen|delete|restore <plan-or-task>...` takes any mix of
names and IDs, with an optional `--why`. One transaction changes them all: when one is
refused, nothing changes. `--version` is optional, for one item. The reply's
`changes` says, for each item, where it stands and what was stopped,
withdrawn or left waiting. Plans change before tasks, so a task named with
its plan goes with it. A one-shot's task and its managed plan always change
together.

Only the operator's credential may run them, with one exception: a planner
deletes a card of its own plan that no session ever ran.

People read "dropped"; the stored state and the API say `cancelled`.
`engine plan cancel` and `engine task cancel` drop one item.

## Drop

A drop works on any item not `done`: it ends the session, a planner's too,
as a stop does, leaves the merge or integration queue and the finalisation
turn, and withdraws open questions. The coordinator pushes the branch,
retrying each pass, then closes the window. The worktree stays, and the
operator is told once of uncommitted changes in it. PRs stay open.

A plan takes its unfinished tasks with it. Done tasks stay done. Work that
waits on a dropped item stays waiting, and the reply names it; a new
dependency on one is refused.

**In flight.** A merge, integration or launch under way is not interrupted.
The drop is recorded (`dropped.pending`), nothing of the item starts, and the
first coordinator pass after the call ends applies it (`control.ApplyDrops`).
If the merge or integration landed, the task is done, its drop is void and
the operator is told once; a plan's drop still takes the rest of the plan. A
sync, or an integration of the final task, voids no drop: the operator is told
that the commit stays on the branch. A launch with no known outcome is ended
by `engine attempt reconcile`, which the reply names. A merge call with no
answer does not hold the drop, and is not made again, as it could merge
dropped work: the operator is asked to check the PR. So too an integration
whose branch is gone or moved.

**The rest of the plan** goes on. Dropped tasks count for nothing in progress,
lint and completion, and a plan finishes once its other tasks are done and at
least one is. A plan with every task dropped, or in plan delivery without a single
final task, says so in the reply and in `engine summary`, and does not finish.
Where a drop or delete makes another task the final one, the reply names it
and its session is told that it delivers the plan.

## Reopen

A task returns to `todo`, still held if it was, and its next session resumes
its branch. A plan returns to the state and approval it had, with the tasks
dropped with it and none dropped separately. It starts nothing until
`engine run`. Reopening a drop that still waits calls it off.

A task is not reopened while its plan is dropped or done, or while its
plan's final task delivers.

## Delete

A delete drops the item if it is open, then marks it (`deleted`). Its
records stay, a read by its ID shows them, and no list, report or message
names it. The coordinator's notices about it are on its plan, or its
repository. A plan takes all its tasks. A task that is done, or has
a commit on its plan's branch, which a delivery reads, and a plan holding one,
is refused.

Every store query that lists items, or records about items, carries the
`live` condition (`internal/control/delete.go`). A new read operation joins
the test that walks them (`TestNoListShowsADeletedPlanOrTask`).

## Restore

An item returns to what it was before the delete: one that was open is
reopened, one already dropped stays dropped. A plan brings back the tasks
deleted with it, and is not started. A task whose plan is deleted returns
only with that plan; one whose plan is dropped returns dropped, and reopens
with the plan.
