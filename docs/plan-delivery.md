# Plan delivery

> **Owns:** the delivery modes and how one is selected, the gate contract, the acceptance rule, a plan's integration branch with the host ops that create and advance it, integration requests, their evidence and queue, and what an integrated task satisfies. **Not here:** server records, API and credentials in general (`control-server.md`), dispatch, the merge queue, how the coordinator reaches a host and the envelope every op replies in (`coordinator.md`).

## Modes

- **Task delivery**, the default: each task merges its own PR.
- **Plan delivery:** a plan with a frozen gate contract, an integration
  branch name and the acceptance rule below. Its tasks request integration
  into the branch (Integration, below). No coordinator pass runs that queue,
  and `merge-ready` merges a task's own PR, except while the task is in its
  plan's integration queue.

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
task branch uses, and the plan keeps it through mode changes. Only the
coordinator records its base and tip (Integration, below). No coordinator
pass calls the host ops below.

### Host ops

Only the coordinator advances a plan's integration branch, through two host
ops (`internal/hostops`), run in process or over SSH (`internal/remote`)
with the same replies. Each op works in engine's control clone of the repo,
under the clone's lock, and reads the branch on `origin` afresh before
acting. No push ever forces past another tip: each carries a lease from the
tip the op expects, or from no branch at all.

- **Outcomes.** Every decided outcome is a reply `code`, with the branch's
  `tip` when it has one and a `reason`, and exits 0. A malformed request is
  a refusal. A git failure the op cannot read back is an error: the outcome
  is unknown, never a verdict.
- **Fields.** Requests name `branch`, `expected_tip`, `head`, `form` and
  `base`. `--remote` is where a first clone comes from, as for `ready`.
- **Older hosts.** A host whose engine predates an op is told, as one on
  another protocol is, to run `engine setup --host <name>`.
- **The default branch** is never a plan's branch: both ops refuse it.

#### `plan-branch --repo <r> --branch <b> [--base <sha>]`

With a base, it creates the branch at that commit, which must be on
`origin`'s default branch after a fetch. Without one, it reads the tip.

| Code | When |
| --- | --- |
| `created` | `origin` had no such branch; it is now at the base |
| `already-created` | the branch is already at the base: an interrupted creation, so it is the plan's |
| `collision` | the branch is at another commit; it is never adopted |
| `base-outside-default` | the base is not on the default branch |
| `present`, `missing` | read: the branch's tip, or no branch |

#### `integrate --branch <b> --expected-tip <sha> --head <sha> --form task|sync`

It first reads the branch: already at the head is `already-integrated` (a
push whose reply was lost), absent is `missing-branch`, and at any tip but
the expected one is `stale`. At the expected tip, it fetches the head from
`origin` by its commit, so any host can integrate a pushed task branch, and
checks the candidate's shape:

- **task:** one commit whose sole parent is the expected tip;
- **sync:** a merge whose first parent is the expected tip and whose second
  is on the default branch.

Any other shape, a head that is not a commit, or one neither `origin` nor
the clone has, is `invalid-candidate`; a head only the clone has, such as an
unpushed commit of a worktree on that host, is pushed with the branch.
Otherwise it pushes, and replies `integrated`. A failed push is settled by
reading the branch again: at the head it is `integrated`, elsewhere `stale`
or `missing-branch`, and still at the expected tip the outcome is unknown.

## Integration

A task of a plan in plan delivery puts its reviewed commit on the plan's
branch through the plan's integration queue, never through a PR.

### The request

`engine task integrate <task> --base <sha> --head <sha> --tree <sha> --scope
focused|full [--form task|sync] --ran '<passed|failed> <command>'...
--started <time> --ended <time> --verdict APPROVED --evidence <text>` comes
from the task's own execution, with the task `in-review` and no open
question, and its plan `planned` and running. It is refused when:

- the base is not the plan's recorded tip, or the head is the base;
- a run failed or has no result, no command ran, the times are missing or
  reversed, or the verdict is not `APPROVED`;
- the scope is narrower than `control.RequiredScope`: `full` for the
  acceptance task and for a contract with no focused command;
- the form is `sync` from any task but the acceptance task.

An unchanged repeat returns the request it repeats.

### Evidence

A request's evidence is stored on its update, never rewritten, with source
`worker`: what the executor attests, including when its gate started and
ended. A head gated again gets another entry. Recording an integration adds
a `machine` entry, the base and head the host verified. `control.EvidenceOf`
lists a head's entries.

### The queue

A request joins its plan's integration queue: the merge queue's records and
phases, keyed by plan, so a plan's integrations go one at a time while other
queues carry on. `engine merge-queue <plan>` shows it. Leaving `in-review`
for anything but a hard stop withdraws it (`integrate-withdrawn`).

The coordinator records each host outcome in process
(`internal/control/integrate_record.go`); no API operation reaches these:

| Record | Effect |
| --- | --- |
| `RecordBranch` | a new branch's base and tip; the same again ends a missing branch's hold |
| `RecordIntegrated` | only from the expected tip, which must be the recorded tip and the request's base: the tip moves to the head, the task is `done` with its integration record, and the queue's other entries get an `integrate-turn` naming the new tip |
| `RecordIntegrateTurn` | a `stale` reply: an `integrate-turn` |
| `RecordIntegrateRefused` | ends the entry with `integrate-refused` and the reason |
| `RecordBranchMissing` | holds the plan's integrations and tells the operator once |

The same integration again is a no-op; one whose request left the queue
meanwhile is still recorded, telling the operator. Each update on the task
wakes its executor.

## Integrated and delivered

An integrated task is `done` with its integration record: commit, base and
request. Its plan is delivered only when a verified delivery sets it `done`,
never the all-tasks-done path, and no operation records one: such a plan,
and what waits on it, stays open. Setting such a task or plan `done`
otherwise, and `complete-external`, are 409s.

Every reader of a dependency or wait uses `control.Satisfies`: an integrated
task unblocks its own plan's tasks, while another plan's task depending on
it, and an `--after` wait on it or its plan, wait for delivery. A consumer
outside the plan of any of its tasks thus waits on the whole plan, and the
cycle checks of task create and edit, `run --after`, a change to plan
delivery count that wait, as does `engine lint` among the plan view's items.
`plan-view` adds the plan of an integrated dependency the caller can read.
