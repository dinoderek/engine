# Changing work

> **Owns:** moving, dropping, reopening, deleting and restoring work. **Not here:** stopping work to go on later (`control-server.md`, "Stopping"), editing cards (`control-server.md`), what a plan needs to deliver (`plan-delivery.md`, "Acceptance rule").

`engine drop|reopen|delete|restore <plan-or-task>...` takes any mix of names
and IDs, in one transaction: when one is refused, nothing changes. The reply's
`changes` says where each item stands and what was stopped, withdrawn or left
waiting. A one-shot's task and its managed plan always change together.

Only the operator runs them, but a planner deletes a card of its own plan that
no session ever ran.

People read "dropped"; the stored state and the API say `cancelled`.

## Drop

A drop works on any item not `done`: it stops the session, a planner's too,
leaves the queues and the finalisation turn, and withdraws open questions. The
coordinator pushes the branch, then closes the window. The worktree stays, and
the operator is told once of uncommitted changes in it. PRs stay open.

A plan takes unfinished tasks and closes any remaining sessions of done
tasks. Existing waits remain and the reply names them. New dependencies on
dropped items are refused.

**In flight.** During a merge, integration or launch, the coordinator applies
the recorded drop (`dropped.pending`) or move (`plan_move`) on the first pass
afterwards (`control.ApplyDrops`). Landing voids the task change and tells the
operator. A plan drop still takes the rest. Syncs and final task integrations
stay on the branch without finishing the task. Use `engine attempt reconcile`
for an unresolved launch. An unanswered merge cannot safely be retried.
The operator checks its outcome, or an integration whose branch disappeared
or moved.

**Completion.** With no open tasks, at least one must be done. Plan delivery
also needs one final task. The reply and `engine summary` report gaps.
Changes that appoint another final task name it and tell its session.

## Move and add

The operator can combine card edits with `engine task edit <task> --plan
<plan>` for an open plan in the same repository, or `--alone` for a managed
one-shot. A one-shot needs Outcome and Tests and waits on the task's
dependencies. Moving it into a plan marks its managed plan deleted. Closed or
integrated tasks and circular waits are refused.

Moving stops the session as dropping does, keeping any hold, history and
branch. The next kickoff names the new base and every potential old base since
the last candidate. Check the saved head against each to find its fork. Replay only the task's own
commits onto the new base and retarget its open PR. Replay listed landed
edits even if the old tip contains the task head. Until a reviewed candidate,
retries check for work already replayed. Exclude syncs. For adding or moving
into a delivering plan, load `plan-delivery.md`, “Acceptance rule”.

## Reopen

A task returns to `todo`, still held if it was, and its next session resumes
its branch. A plan returns to the state and approval it had, with the tasks
dropped with it and none dropped separately, and waits for `engine run`.
Reopening a drop that still waits calls it off.

A task is not reopened while its plan is dropped or done, while its plan's
final task delivers, or where that closes a cycle of waits.

## Delete

A delete drops the item if it is open, then marks it (`deleted`). A read by its
ID still shows it, and no list, report or message names it. The coordinator's
notices about it are on its plan, or its repository. A plan takes all its
tasks. Deletion excludes done tasks, tasks with commits on the plan branch,
and plans holding either. A merge that lands late
brings a deleted plan back as dropped.

Every store query that lists items, or their records, carries the `live`
condition (`internal/control/delete.go`). A new read operation joins
`TestNoListShowsADeletedPlanOrTask`, which walks them.

## Restore

An item that was open is reopened, unless a reopen would be refused; one
already dropped stays dropped. A plan brings back the tasks deleted with it,
and is not started. A task whose plan is deleted returns only with that plan;
one whose plan is dropped reopens with the plan.
