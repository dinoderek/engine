# Plan delivery

> **Owns:** the delivery modes and how one is selected, the gate contract, the acceptance rule and a plan's integration branch. **Not here:** server records, API and credentials in general (`control-server.md`), dispatch and the merge queue (`coordinator.md`).

## Modes

- **Task delivery**, the default: each task merges its own PR.
- **Plan delivery:** a plan with a frozen gate contract, an integration
  branch name and the acceptance rule below. Dispatch, review and merges do
  not read the mode: its tasks merge their own PRs as in task delivery.

A repository's `delivery` is the default for its new plans. A plan stores its
own, frozen at creation: `plan create --delivery`, else its repository's. A
repository or plan stored without the field is task delivery. Changing a
repository's default never changes an existing plan.

The fields are JSON on the item, with no schema change: an older server reads
such a plan as task delivery, and drops the fields when it next writes it.

## Commands

All are operator-only and take `--version`; a stale one is a 409.

| Command | Does |
| --- | --- |
| `engine repo delivery <repo> --delivery task\|plan` | sets the repository's default |
| `engine repo gates <repo> --focused <cmd> --full <cmd> [--check <name>]...` | replaces the repository's gate contract |
| `engine plan create ... --delivery task\|plan` | overrides the default at creation |
| `engine plan delivery <plan> --delivery task\|plan` | changes the plan's mode |

`plan show` returns the plan's `delivery`, `gates` and `integration`, so the
operator sees them before approving it.

A request carrying a mode, a gate contract or an integration branch from a
worker or the coordinator is a 403. One from the operator anywhere but these
commands is a 400, and so is any integration branch.

## Changing a plan's mode

A change is its own `delivery` update. It keeps the approval, the state,
`--after` waits, the priority and every other field. A change to the mode a
repository or plan already has is a 409, and so is a plan's change when it:

- is done;
- has an integrated commit: its integration tip is past its base;
- has work in flight: an active execution, or a task running, in review, at
  a hard stop or in the merge queue.

A change to plan delivery also needs a gate contract (below), and, once the
plan is `planned`, its acceptance task.

## Gate contract

The operator's text, which the server stores and shows but never runs:

- **focused:** the command a task runs on its candidate;
- **full:** the command the final candidate runs, unnarrowed;
- **checks:** the PR check names the final merge requires.

Each command is one line of at most 1000 characters; check names are
distinct, one line of at most 200. `repo gates` replaces the whole contract.

A new plan snapshots its repository's contract, in either mode, and keeps it
through mode changes and later repository changes. A plan without one takes
its repository's on changing to plan delivery. Selecting plan delivery,
for a repository or a plan, without a contract is a 409.

## Acceptance rule

A plan in plan delivery has one acceptance task: its sole terminal task (no
task of the plan depends on it), blocked, directly or through others, by
every other task. Dependencies outside the plan do not count
(`control.AcceptanceTask`).

The planner writes cards before their dependencies, so the rule binds from
the move to `planned`:

- `engine lint` reports a breach as a `plan delivery:` problem;
- the move to `planned` is a 409 without the acceptance task;
- once planned, a task create or edit that would lose it is a 409.

A task added to a planned plan must depend on the acceptance task, and
becomes the new one. To add any other task, edit the plan: it returns to
`prepare`, for a new approval and a new move to `planned`.

## Integration branch

The server allocates a plan's integration branch name when plan delivery is
first selected, as `engine-delivery/<plan>-<8 hex digits>`, a namespace no
task branch uses, and the plan keeps it through mode changes. The record also
has fields for the branch's base and tip, which no operation sets. Nothing creates the branch on a host.
