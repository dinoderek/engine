# Execution protocol

> **Owns:** the principles, the phases at a glance, task and plan states and who moves them, the inbox, merge conflicts, and why rulings and hard stops are shaped as they are. **Not here:** what an agent does (the `build` and `engine` skills, `plugins/engine/skills/`), what each harness's adapter provides (`harnesses.md`), dispatch (`coordinator.md`), merges (`merge-queue.md`), records and the inbox's storage (`control-server.md`, `operator-inbox.md`), where sessions run (`hosts-and-sessions.md`), what a repo must provide (`project-context.md`).

The `build` and `engine` skills hold agent behaviour; this doc never restates
their rules.

## Principles

- **Hands-off when dispatched, stops by rule.** An executor decides open
  questions itself. Hard stops may receive delegated decisions (`unattended.md`).
- **Enforce in code, not prompts.** Engine executors never merge; the
  coordinator merges the reviewed and gated commit once its checks are green.
  The merge guard blocks merges in an engine session and unpinned, auto or
  admin merges elsewhere, catching mistakes, not deliberate evasion.
- **An approval ends review.** Optional findings applied after an APPROVED
  verdict keep it, so they cost gates, not another round; every other later
  change keeps its scoped review, and the final head passes its gates.

## Phases

| Phase | Who | Ends when |
| --- | --- | --- |
| 1. Prepare: requirements (the what), design (the how) and the task split, then the cards | You and an agent | You approve it (`engine plan approve`). |
| 2. Plan: the cards, only for a plan approved without them | A planner, alone | Plan lint passes and the plan is `planned`. |
| 3. Execute: one task, from card to merged PR | One executor per task | The coordinator merges the PR on green. |

For a single card, the operator can enter Execute directly with `engine do` (`control-server.md`). The coordinator checks the card before dispatch.

Prepare settles questions, including any repo overrides, or leaves decisions to the agent. For watching a run, load `operator-setup.md`, "Watching a run".

## Rulings and hard stops

- **You read only what is costly to undo.** One grade reaches you, `review`: a
  decision whose undo needs another PR and touches persisted data, a surface
  others use, or a shape another task builds on. A task sends them as
  one inbox digest with its merge request and never waits. Anything
  smaller is at most a `low` note in the PR body. More than two `review`
  rulings mean Prepare under-specified the card.
- **Hard stops are the only interruptions, asked once.** Repeated questions
  usually share a root cause, such as a red default branch no task may repair; only
  that proved-red gate is asked once, on the plan, and every other question
  on the task.
- **A gate failure the task did not cause is handled, not asked about.**
  Waiting costs hours; the answer is nearly always fix, repair or rerun.

## States

| Entity | States |
| --- | --- |
| Plan | `prepare` → `approved` (operator) → `planned` → `done`. Its status adds `blocked` while the operator is needed (a plan question, a task `needs-human` or `failed`), `waiting` while it waits on other plans or tasks to start, and `executing` once a task starts. Dropping one drops its unfinished tasks too, until reopened (`changing-work.md`). |
| Task | `todo` → `running` → `in-review` (PR open) → `done` by merge, or, in plan delivery, by integration into its plan's branch: integrated, not yet delivered (`plan-integration.md`), or, with no change to land, by its session's finish (`control-server.md`). `needs-human` replaces `running` or `in-review` until the hard stop's last open question is resolved; `failed` when its sessions keep dying (`session-signals.md`). |

"Ready" and plan status are computed (`control.PlanStatus`), never stored.
You approve the plan; the planner, or the coordinator on passing lint, sets
`planned`. The executor sets `running`, `needs-human` and `in-review`; the
merge, or its finish, marks the task `done`. A running task may add tasks to
its plan without another approval. The coordinator sets a plan `done` and a task
`failed`, and starts a waiting plan on the first pass after all it waits on
is `done`. One that failed, stopped or was dropped leaves it waiting, telling you once.

## The inbox and merge conflicts

A task's updates in the server are the asynchronous channel to a running
session: the operator answers a hard stop or adds an instruction, and a task
tells another when its outcome affects it (`engine tell`).

There is no file ownership: parallelism comes only from dependencies, and an
executor resolves conflicts by merging the default branch. Each repository has
one merge queue (`merge-queue.md`).
