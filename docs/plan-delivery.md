# Plan delivery

> **Owns:** delivery modes, gates, acceptance, integration branch operations. **Not here:** the final PR, finalisation, delivery and cleanup (`plan-finalisation.md`), API and credentials (`control-server.md`), dispatch and host transport (`coordinator.md`), the merge queue (`merge-queue.md`).

## Modes

Task delivery merges one PR per task. Plan delivery integrates tasks on a
shared branch. Only the acceptance task requests the final merge, which may land behind its base as a task's may (`merge-behind.md`). For
integration requests, coordinator processing or dependency semantics, load
`plan-integration.md`; for the final merge, `plan-finalisation.md`.

Creation freezes the repository default unless overridden. Missing fields
mean task delivery. Older servers treat plans as task delivery and drop
delivery fields on write.

## Commands

Changes require `--version` (409 if stale). The operator alone changes a
repository. A session may do the rest in its own (`control-server.md`,
"Session access").

| Command | Does |
| --- | --- |
| `engine repo delivery <repo> --delivery task\|plan` | sets the repository's default |
| `engine repo gates <repo> --focused <cmd> --full <cmd> [--check <name>]... [--full-refresh]` | replaces the repository's gate contract |
| `engine plan create ... --delivery task\|plan` | overrides the default at creation |
| `engine plan delivery <plan> --delivery task\|plan` | changes the plan's mode |

`plan show` returns the plan's `delivery`, `gates` and `integration`, so the
operator sees them before approving it.

A mode or a gate contract anywhere but in these commands is refused, and so is
any integration branch.

## Changing a plan's mode

Run `engine plan preview <plan>`. This read previews the opposite mode. Inspect delivered and remaining tasks, stale instructions,
approval, acceptance, gates, branch and blockers. Stop active dispatch with
`engine plan stop <plan>` and let sessions finish. A waiting plan already
has dispatch off. Stopping it clears its waits.

Resolve questions, queued work and unrecorded branch call outcomes first. Running, in-review or blocked
tasks, active attempts and any recorded PR on unfinished work prevent
conversion. Check cards for task PR and merge directions. Common phrases
block conversion until edited. For each remaining attempt that could have
launched, the host's `check-work` requires a closed session, clean checkout
and identical branch tip on origin. Open or merged branch PRs and missing evidence block conversion. Verify external merges before using `engine task complete-external`.

Preview again. Apply with `engine plan delivery <plan> --delivery plan
--version <version> --snapshot <snapshot> --request-key <key>`. The server
rechecks hosts and validates the preview against current records in one
write. It asks no host for one refused for its sender, fields, version
or mode, or repeated (`converts`). A stale
snapshot returns 409. Use the same procedure with
`--delivery task` to revert before integration. The snapshot is optional
for revert and empty unplanned plans. Completion or integration fixes the
mode. A provisioned branch must still be at its recorded base on origin, even if no integration was acknowledged.

Reservation rechecks the plan version used for placement, so a stale pass
cannot launch under the old mode after restart.

The delivery update keeps tasks, priority, waits and approval intact.
Delivered tasks remain done and satisfy external consumers. Only remaining
tasks, including integrated ones, participate in acceptance. Conversion
creates no remote ref.

## What an operator sees

Reads derive these facts (`internal/control/progress.go`); nothing stores
them. `plan show`, `plan-view` and the dashboard's plan pane give a plan in
plan delivery its `progress`:

- `branch`, `base`, `tip`: its integration branch;
- `tasks`, `integrated` (on the branch only), `delivered` (on the
  default branch: every task once the plan is delivered, and any merged
  before conversion) and `no_change` (finished without one);
- `waiting`: each `reason`, with the plan's own `task` and the outside
  `item` it concerns: `uncreated-branch`, `missing-branch`,
  `moved-branch`, `integration-queue`, `refresh`, `final-turn` (the
  plan holding it; none while the task is next), `full-gate` (acceptance validation), `merge`, or
  `consumers` (waiting for delivery);
- `validation`: the `focused` and `full` gates attested, passed or failed,
  each a `count` and `seconds`, a gate attested again counted once.

Its tasks, in `task show`, `ps` and the pane, add `landed` and
`delivery_wait`. Task delivery has none of these.

## Gate contract

The operator's text, which the server stores and shows but never runs;
`engine revalidate` runs it on the task's host:

- **focused:** the command a task runs on its candidate, and a focused
  refresh runs with `TASK_BASE` set (`merge-behind.md`);
- **full:** the unnarrowed command, for acceptance and syncs;
- **full refresh:** requires the full command at every such step when set with
  `--full-refresh`. By default a clean sync or acceptance edit after a full
  pass can run less (`plan-integration.md`).
- **checks:** the PR check names the final merge requires.

Each command is one line of at most 1000 characters; check names are
distinct, one line of at most 200. `repo gates` replaces the whole contract.

A new plan snapshots its repository's contract, in either mode, and keeps it
through mode changes and later repository changes. A plan without one takes
its repository's on changing to plan delivery. Selecting plan delivery,
for a repository or a plan, without a contract is a 409.

### Sophia rollout

The operator performs these steps on Sophia. Engine makes no automatic
machine edits or live plan conversions. Keep the OS delivery default and
founder fleet unchanged.

1. Confirm push-triggered workflows exclude both the
   `engine-delivery/` and task branch namespaces.
2. On a plan branch, verify
   `SOPHIA_GATE_BASE=<recorded-task-base> make test-impacted` before enabling
   it. Check how it handles whole-tree guards alongside package selection.
3. Use `engine repo gates` to record the selector plus changed tests and
   required integration, security, contract, UI and migration checks as
   focused. Use complete `make test` as full. Require `ci/tier1`,
   `policy/guards` and `local-gate/make-test`, with the named contributor
   publishing the required statuses on the actual reviewed final head.
4. Record any repository override the intermediate workflow requires in
   the plan before switching it.
5. Preview and convert one eligible pilot using “Changing a plan's mode”
   above. Pick a plan with meaningful unstarted work, prefer one with no
   open PRs, and exclude performance experiments that require independent
   full controls.
6. Repeat the preview for each further plan before converting it.

## Acceptance rule

A plan in plan delivery has one acceptance task: its sole terminal task (no
task of the plan depends on it), blocked, directly or through others, by
every other task. Dependencies outside the plan do not count
(`control.AcceptanceTask`), nor do dropped tasks.

Cards are written before their dependencies, so the rule binds from
the move to `planned`:

- `engine lint` reports a breach as a `plan delivery:` problem;
- the move to `planned` is a 409 without the acceptance task;
- once planned, a session's task create or edit that would lose it is a 409.

The operator's edit or drop may lose it. The reply and `engine summary` say
what is missing, the other tasks go on, and only the delivery waits until the
plan has a single final task again.

Adding or moving a task into a planned plan requires Outcome and Tests.
A task depending on the acceptance task becomes the new acceptance task.
Otherwise an addition becomes a prerequisite of the acceptance task and its session is told. A queued request or finalisation turn is
withdrawn and the session ends waiting. Dispatch resumes its branch when
ready. A final merge in flight refuses the addition, and the acceptance task
adds none while it delivers.

A task finished without a change leaves this graph, and those that waited for
it wait for its prerequisites in its place. If none is left and nothing was
integrated, the plan ends without delivery (`plan-integration.md`).

## Integration branch

The server allocates a plan's integration branch name when plan delivery is
first selected, as `engine-delivery/<plan>-<8 hex digits>`, a namespace no
task branch uses, and the plan keeps it through mode changes. Only the
coordinator records its base and tip (`plan-integration.md`).

Once the plan is `planned`, the coordinator's pass creates the branch
from its own host before any of the plan's tasks starts; the planner
needs none. It reads the branch, records a creation at the default
branch's commit the read reports, then creates it. A creation whose reply
was lost is made again: the op takes a branch at its base as created. A
branch at any other commit is never adopted: the plan's tasks wait, the
operator is told once, and the creation starts again once the name is
free.

### Host ops

The coordinator uses `internal/hostops` locally or over SSH
(`internal/remote`). Both operations lock the control clone and reread
origin. Pushes require a lease on the expected tip or absence.

- **Outcomes.** Every decided outcome is a reply `code`, with the branch's
  `tip` when it has one and a `reason`, and exits 0. A malformed request is
  a refusal. A git failure the op cannot read back is an error: the outcome
  is unknown, never a verdict.
- **Fields.** Requests name `branch`, `expected_tip`, `head`, `form` and
  `base`. `--remote` is where a first clone comes from, as for `ready`.
- **Older hosts.** A host whose engine predates an op is told, as one on
  another protocol is, to run `engine setup --host <name>`.
- **The default branch** is never a plan's branch: both ops refuse it.

#### `plan-branch --repo <r> --branch <b> [--base <sha> | --delete --expected-tip <sha>]`

With a base, it creates the branch at that commit, which must be on
`origin`'s default branch after a fetch. With `--delete`, it deletes the
branch from the expected tip. With neither, it reads the tip, and replies
the default branch's commit as `default`.

| Code | When |
| --- | --- |
| `created` | `origin` had no such branch; it is now at the base |
| `already-created` | the branch is already at the base: an interrupted creation, so it is the plan's |
| `collision` | the branch is at another commit; it is never adopted |
| `base-outside-default` | the base is not on the default branch |
| `present`, `missing` | read: the branch's tip, or no branch |
| `deleted`, `missing`, `kept` | delete: gone, already gone, or at another tip, so kept |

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
