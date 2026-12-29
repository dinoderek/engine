# Changing work

> **Owns:** moving, dropping, reopening, deleting, restoring and overriding work. **Not here:** stopping work (`control-server.md`, "Stopping"), editing cards (`control-server.md`), delivery (`plan-delivery.md`, "Acceptance rule").

`engine drop|reopen|delete|restore <plan-or-task>...` takes any mix of names
and IDs, in one transaction: one refusal changes nothing. The reply's
`changes` says where each item stands and what was stopped, withdrawn or left
waiting. A one-shot's task and its managed plan always change together.
Delete and restore also take an initiative (`initiatives.md`).

Only the operator runs them, but a planner deletes its cards no session
ran, and an initiative's session drops cards (`initiatives.md`).

People read "dropped"; the store and API say `cancelled`.

## Drop

A drop works on any item not `done`: it stops the session, a planner's too,
leaves the queues and the finalisation turn, and withdraws open questions.
A planner's worktree stays.

A plan takes unfinished tasks and closes any remaining sessions of done
tasks. Existing waits remain and the reply names them. New dependencies on
dropped items are refused.

**Cleanup** runs even on stopped plans (`reconcile.NextDropStep`).

1. Push the task branch and close the window on each host.
2. Close the task branch's PR. A plan's final PR stays open.
3. Remove clean worktrees and local branches once `origin` has every commit.

GitHub keeps every branch. Failed steps retry. The operator
hears once of delays and leftovers.

**In flight.** After a merge, integration or launch, the next coordinator
pass applies recorded drops (`dropped.pending`) and moves (`plan_move`)
through `control.ApplyDrops`. Completion voids the task change and tells the
operator. A plan drop takes remaining work. Syncs and final task integrations
stay on the branch without finishing the task. Resolve uncertain launches
with `engine attempt reconcile`. For drops, the operator checks unanswered
merges and integrations on missing or moved branches. Engine cannot safely
retry them.

**Completion.** With no open tasks, at least one must be done. Plan delivery
also needs one final task. Replies and `engine summary` report gaps.
Changes that appoint another final task name it and tell its session.

## Move and add

Operators combine edits with `engine task edit <task> --plan
<plan>` for an open plan in the same repository, or `--alone` for a managed
one-shot. A one-shot needs Outcome and Tests and waits on the task's
dependencies. Moving it into a plan marks its managed plan deleted. Closed or
integrated tasks and circular waits are refused.

Moves stop sessions and keep holds, history and branches.
The kickoff lists the new base and possible old bases. Find the saved
head's fork, replay only task edits (including listed landed commits,
excluding syncs), and retarget its PR. On retry, check for completed replay.
For a delivering plan, load `plan-delivery.md`, “Acceptance rule”.

## Reopen

Reopening ends cleanup, retains holds and returns the task to `todo`.
Its session resumes the branch and hears about
closed PRs. A plan returns to the state and approval it had, with the tasks
dropped with it and none dropped separately, and waits for `engine run`.
Reopening a drop that still waits calls it off.

A task is not reopened while its plan is dropped or done, while its plan's
final task delivers, or where that closes a cycle of waits.

## Delete

Deletion drops open items and marks them `deleted`. Only direct reads
by ID and the `deleted` read show them. The coordinator posts notices about deleted items
on their plan or repository. A plan takes all its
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

## Override

For work finished outside engine, operator-only `engine plan|task override
<id> --state <state> --why <text>` sets any status, ending session, queue
place and questions; `--force` ends unresolved launches and moves. No delivery
is recorded: clean up yourself. Delivered plans stay `done`.
