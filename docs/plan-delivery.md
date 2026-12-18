# Plan delivery

> **Owns:** the delivery modes and how one is selected, the gate contract, the acceptance rule, a plan's integration branch with the host ops that create and advance it, how its final PR is bound, the finalisation turn, the final request and delivery. **Not here:** server records, API and credentials in general (`control-server.md`), dispatch, the merge queue, how the coordinator reaches a host and the envelope every op replies in (`coordinator.md`).

## Modes

- **Task delivery**, the default: each task merges its own PR.
- **Plan delivery:** a plan with a frozen gate contract, an integration
  branch name and the acceptance rule below. Its tasks request integration
  into the branch, a queue no coordinator pass runs; only the acceptance
  task's `merge-ready`, the final request, merges. If you are changing
  integration requests or what an integrated task satisfies, load
  `plan-integration.md`.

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

Run `engine plan preview <plan>` as operator. This read previews the
opposite mode. Inspect delivered and remaining tasks, stale instructions,
approval, acceptance, gates, branch and blockers. Stop active dispatch with
`engine plan stop <plan>` and let sessions finish. A waiting plan already
has dispatch off. Stopping it clears its waits.

Resolve questions and queued work first. Running, in-review or blocked
tasks, active attempts and any recorded PR on unfinished work prevent
conversion. Check cards for task PR and merge directions. Common phrases
block conversion until edited. For each remaining attempt that could have
launched, the host's `check-work` requires a closed session, clean checkout
and identical branch tip on origin. Open or merged branch PRs and missing evidence block conversion. Verify external merges before using `engine task complete-external`.

Preview again. Apply with `engine plan delivery <plan> --delivery plan
--version <version> --snapshot <snapshot> --request-key <key>`. The server
rechecks hosts and validates the preview against current records in one
write. A stale snapshot returns 409. Use the same procedure with
`--delivery task` to revert before integration. The snapshot is optional
for revert and empty unplanned plans. Completion or integration fixes the
mode. A provisioned branch must still be at its recorded base on origin, even if no integration was acknowledged.

The delivery update keeps tasks, priority, waits and approval intact.
An edited plan needs renewed approval before dispatch. Delivered tasks
remain done and satisfy external consumers. Only remaining tasks, including
integrated ones, participate in acceptance. Conversion creates no remote
ref.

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
coordinator records its base and tip (`plan-integration.md`). No
coordinator pass calls the host ops below.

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

## The final PR

`merge` takes a plan's final-PR binding (`--plan-branch`, `--plan-tip`, one
`--check` per name in its gate contract's `checks`) for the coordinator to
supply; a task's PR has none and merges as before. Before the task-mode
verdicts, the host refuses:

| Code | When |
| --- | --- |
| `wrong-source` | the PR's head is not the plan branch in the same repository |
| `wrong-base` | it targets anything but the default branch |
| `merged-outside` | it merged at a head other than the tip: never delivered; the operator is told |
| `omitted-commits` | its head lacks the recorded tip |
| `head-moved` | its head holds the tip and more |
| `missing-check`, `red` | a named check has no run on the head, or its newest did not succeed |

The request's head must be the recorded tip. No checks at all, or a skipped
or neutral named check, is not green. A missing named check waits only
while other checks run or none has reported. Then, as for a task, the PR
must be green, mergeable, unblocked and not behind its base.

## Finalisation

A repository's finalisation turn (`internal/control/final.go`) lets one
acceptance task validate and merge its plan's PR with nothing else merging.

- **Request.** `engine task final-turn <task>`, from the acceptance task's
  execution, running or in-review, every other task done, no open question
  on it or its plan, and its plan running with a recorded tip. A free turn
  is granted at once, else in request order; the `final-turn` update names
  its deadline, `control.FinalTurnWait` after the grant. `final-extend
  --body <reason>` adds 45 minutes, twice per turn.
- **Hold.** While a turn is held, the repository's merge queue starts no
  merge: a head being checked returns to the queue. Integrations go on. A
  merge already in flight or an external push can still land: the final PR
  is then behind, and refused.
- **Release,** with one `final-released` update: on delivery; the task's
  stop, move, hard stop or failure; a refused final merge; `final-release
  --body <outcome>` from the task, optionally with a red gate's evidence;
  and, each coordinator pass, an ended execution, a stopped plan or a passed
  deadline. A waiter that is no longer ready is told, never granted. The
  task's own release and a refused final merge return an in-review task to
  running, to repair.

### The final request

In plan delivery `merge-ready` comes only from the acceptance task holding
the turn: its PR, the plan's recorded tip as `--head`, and the full gate's
evidence on it (integrate's flags but `--form`; `--base` is the
default-branch commit it expects to merge onto). It is a 409 from any other
task, without the turn, with a task not done, a head other than the tip, a
tip whose recorded integrations skip an integrated commit, a focused scope,
or evidence of another head. An integration request or rework (`running`) voids it;
a moved base refuses the merge. Neither keeps review: gate fully and request
again.

### Delivery

Only the coordinator, in process, records a final merge
(`internal/control/final_record.go`); no coordinator pass makes that call:

| Record | Effect |
| --- | --- |
| `RecordDelivered` | at the requested head, still the recorded tip, the plan's `delivered` record (PR, head, base, merged commit, method, rollback, full gates attested), then the plan and acceptance task `done`, delivering every integrated task; the same again is a no-op. Elsewhere: `merge-refused`, the operator told once, never delivered |
| `RecordFinalRefused` | `merge-refused`, once, the evidence kept on the request |

The rollback reverts the merged commit: `-m 1` for a merge commit, the
base-to-commit range for a rebase.
