# Plan finalisation

> **Owns:** how a plan's final PR is bound, the finalisation turn, the final request, the coordinator's final merge and how it verifies the landed result, the delivery record and the cleanup after it. **Not here:** delivery modes, the gate contract, the acceptance rule, the integration branch and its host ops (`plan-delivery.md`), integration (`plan-integration.md`), the merge queue's general rules (`merge-queue.md`), the operator's recovery steps (`recovery.md`).

## The final PR

The coordinator gives `merge` the plan's binding (`--plan-branch`,
`--plan-tip`, one `--check` per contract check). A request on less than the
full gate also binds the expected default-branch commit and tested tree
(`--plan-held-base`, `--plan-tree`). Before the task-mode verdicts, the host
refuses:

| Code | When |
| --- | --- |
| `wrong-source` | the PR's head is not the plan branch in the same repository |
| `wrong-base` | it targets anything but the default branch |
| `merged-outside` | it merged at a head other than the tip: never delivered; the operator is told |
| `omitted-commits` | its head lacks the recorded tip |
| `head-moved` | its head holds the tip and more |
| `missing-check`, `red` | a named check has no run on the head, or its newest did not succeed |

No checks at all, or a skipped or neutral named check, is not green. A missing named check waits only
while other checks run or none has reported. Then, as for a task, the PR
must be green, mergeable, unblocked and not behind its base; where a base is
bound, the live base must be it. Behind, it merges as a
task's does (`merge-behind.md`), except by rebase, whose landed commit
cannot show its base.

## Finalisation

Each repository grants one turn per acceptance host (`internal/control/final_hosts.go`).

- **Request.** Run `engine task final-turn <task>` from the acceptance
  execution, running or in-review, other tasks done, plan running with
  a recorded tip and no question blocking either.
  Request order per host decides. The reply grants a free turn only to the
  first in line, and only if its session holds a slot
  (`hosts-and-sessions.md`, "Slots"). Extend twice by 45 minutes with
  `final-extend --body <reason>`.
- **Handoff** (`internal/control/final_handoff.go`,
  `internal/controlrun/turns.go`). Otherwise the first ready waiter keeps its
  place, with no holder and no merge held, until a pass can reserve its
  session a slot. That pass writes a `final-offer`, holds other merges and
  wakes it. The recorded wake, or the task's own turn command writes
  `final-turn` and starts the deadline, `control.FinalTurnWait`. Nothing
  else the session does starts a turn. An offer goes back once its session
  stops qualifying. A failed wake is retried at
  the prompt, after reading the input box. Once offers held merges for
  `control.FinalOfferWait`, `final-returned` takes the last
  back: merges resume for as long, and later waiters stay behind.
- **Engine's failure.** A first waiter that could run for `FinalOfferWait`
  of unbroken reads without its turn is stuck, with one notice and no
  diagnosis. Capacity, limits, unread hosts and sessions only the
  operator can move never count.
- **Hold.** Only other merges on that host wait. Integrations, other hosts,
  outside pushes and merges in flight still land. Recovery can
  keep an overdue holder in review without pausing merges unless another
  task waits there (`recovery-classes.md`).
- **Storage.** `final.holder` and `final.others` hold grants and offers, an
  offer without a deadline; `waiting` spans hosts.
- **Release,** with one `final-released` update: on delivery; the task's
  stop, move, wait, hard stop or failure; a refused final merge; `final-release
  --body <outcome>` from the task, optionally with a red gate's evidence;
  and, each coordinator pass, an ended execution, a stopped plan or a passed
  deadline, unless recovery keeps it. A waiter that is no longer ready is
  told, never granted. The task's own release and a refused final merge
  return an in-review task to running, to repair.

### The final request

In plan delivery `merge-ready` comes only from the acceptance task holding
the turn: its PR, the recorded tip as `--head`, and its gate evidence
(integrate's flags except `--form` and `--refresh-base`). Set `--base`
to the expected default-branch commit. Use full evidence, or repeat the exact
tree, scope, commands and timing the tip was integrated on, with its chain's
last default-branch parent (`plan-integration.md`). It is a 409 without the turn, with an
unfinished prerequisite, a head other than the tip, a gap in recorded
integration ancestry, a broken chain or invalid gate evidence. Integration or rework voids
the request.

### Delivery

Only the coordinator, in process, records how a final merge ended
(`internal/control/final_record.go`):

| Record | Effect |
| --- | --- |
| `RecordDelivered` | at the requested head, still the recorded tip, the plan's `delivered` record (PR, head, tested base, merged commit, method, rollback, full gates attested and, merged while behind, `behind`), then the plan and acceptance task `done`, delivering every integrated task; the same again is a no-op. Elsewhere: as `RecordMergedOutside` |
| `RecordMergedOutside` | `merge-refused`, the operator told once, the turn released: never delivered |
| `RecordFinalRefused` | `merge-refused` and any notice, once, the evidence kept on the request |

## The final merge

The final request joins its repository's merge queue. A live host call
keeps the task bound to its plan through the reply, even on withdrawal.
Additions wait for that result too. Every way it or its
turn ends takes it out. On its host only the holder may become head. A
contract with no check is refused without a call, telling the operator.

| Reply | Then |
| --- | --- |
| `merged`, landed | `RecordDelivered` |
| pending, a failed or unreachable call | waits, as a task's merge does |
| `behind`, `conflict`, `head-moved` | a `merge-turn`: make a sync candidate, validate it at the scope the turn names, else under the acceptance contract, integrate it and request again; the turn's deadline bounds it, extended by `final-extend`, never `merge-extend` |
| `red` | `RecordFinalRefused`: the turn is released and the task returns to running |
| any other refusal | the same, telling the operator |
| the queue's bounds on failures and hosts | the same, telling the operator, but advising no repair: a merge that landed is read back |
| `merged-outside` | `RecordMergedOutside` |

**Landed.** For a plan's PR, `merge` replies `merged`, with its `head` and
merge `commit`, only once a read shows the PR merged at the tip and the
default branch holding that commit. Anything less is an error: the next
call reads it back, so a merge whose reply was lost is recorded once and
never made twice. An unanswered call's saved permission outlives its request, so the same
head's next request reads the outcome back. Delivery on less than the full gate also verifies the
landed tree and first parent, or, merged while behind, records the base it
landed on beside the one judged. Rebase delivery requires the full gate. A
merge landing while its request changed is still recorded.

## After delivery

Each pass, the coordinator cleans up after every delivered plan
(`internal/controlrun/delivered.go`), and only then:

- **Tasks.** Once an integrated task's session is released, its kept
  worktree is released on its host as a done task's, and its local branch
  deleted if at its integrated commit or on the default branch. Its branch
  on `origin` stays.
- **The plan's branch** is deleted from `origin`, from its recorded tip, on
  the coordinator's host. At another tip, it is kept.
- **Records.** Each is recorded once (`internal/control/delivery_cleanup.go`).
  The plan stays coordinated until both are done; one `delivery-cleaned`
  update then names what was released and what stays.
- **The operator is told** what a release left, a task host gone from
  `hosts.toml` (not retried), a failed release or refused deletion
  (retried), and a kept branch. An unreachable host is retried silently.

The acceptance session gets a merged task's cleanup turn.
