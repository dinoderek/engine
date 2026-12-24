# Reports

> **Owns:** the stuck state: its reasons and limits; the records kept for progress reports: steps, results, upgrades, outages, slot use and waits; what each means and how long it is kept. **Not here:** a task's timeline (`task-timeline.md`), how outages and upgrades are handled (`session-signals.md`), placement (`hosts-and-sessions.md`).

Nothing waits on a report record, and none changes what a pass decides. The
server returns them as data, never as formatted text.

## Stuck

A plan or task is stuck when it goes no further until the operator acts.
`StuckItems` (`internal/control/stuck.go`) works it out on each read, so an
entry ends with its cause and is never acknowledged. `engine summary`, the
dashboard's inbox and Telegram all show its answer; add no second rule. An
entry holds the reason, since when, why, and the command to run.

| Reason | The item is stuck when |
| --- | --- |
| `question` | an open question holds it |
| `waiting` | its session has waited 10 minutes for input without asking, or not claimed its task in 5 |
| `quiet` | its session, in a turn, has shown no activity for 1 hour |
| `recovery` | recovery gave up, or only recommends an action |
| `blocked` | it waits on something that cannot finish without the operator, or for 30 minutes on a host that cannot be read |
| `failed` | the task or the planner failed, or the plan fails its lint |
| `refused` | hosts have refused to start it for 30 minutes |
| `branch` | its integration branch is missing or was moved |

Not stuck: a session at a usage limit that will reset, one whose merge is
queued, work the operator stopped, a done task's worktree that recovery kept,
and a cause recovery still handles. A wait or a quiet spell is left out while
another reason explains it, and `recovery` takes in the block, refusal or
failure it gave up on. Host trouble is never stuck: it is in the host's log
and `engine host status`.

**Where a cause comes from.** The read finds what the records show. The
coordinator finds the rest, such as a waiting session, and each pass
replaces the plan's causes (`Service.SawCauses`), so a pass that finds one no
longer clears it. A host that does not answer keeps its sessions' causes. Each
limit is one constant that decisions and causes share.

**Notices.** Every notice kind has a class (`NoticeClasses` in
`internal/control/parts.go`): a question, commentary on its item's thread, a
line in its host's log, or `stuck`, commentary on a condition the read shows.
Nothing alerts on a notice. A new producer whose condition only the operator
ends must use the `stuck` kind and add a cause, or ask a question.

## What is recorded

| Record | Written | Kept |
| --- | --- | --- |
| Step: an update of kind `step` | by `engine step <task-or-plan> "<text>"` | as every update |
| Result: `result` on the item | with `done`, from the admitted request's `--result` | with the item |
| Upgrade run (`Tx.UpgradeRuns`) | at each run's start and end marks | for good |
| Outage (`Tx.Outages`) | by the pass that finds the gap | for good |
| Slot use (`Tx.SlotUses`) | by each pass, for each host that changed | 90 days after a later record replaces it |
| Waits (`HostBoard`) | by each pass | in memory, until the next pass |

**Steps.** One line of at most 80 characters: what a session is doing now. A
session posts them on its own work. A step has no recipient and its kind is
in no list of messages, so it wakes no one, is in no inbox and is never a
latest message; keep it out of `humanKinds` and the wake kinds. Sessions
forget steps: show a step with its age, and never read a missing or old one
as a fault. A failed `engine step` stops nothing.

**Results.** One optional line of at most 120 characters. It is stored on the
merge or integration request, and copied to the task only when that request
is recorded done, so a refused, withdrawn or replaced request leaves none. A
repeat with another line is a new request. A plan's acceptance task keeps its
last integration's line unless its final request gives one. Without a result, show
the title alone.

**Upgrades.** A run holds the server's commit before it, the target, how many
changes lie between and the newest 50 titles. `engine upgrade` reads the
titles from GitHub before it stops the server; what it cannot read is left
out, and a run whose end was never recorded has none. Deaths are judged by
the newest run's mark alone, never by these rows.

**Outages.** An outage runs from the last moment the coordinator is known to
have run to the start of the pass that found the gap. One that overlaps the
newest upgrade run names that run's start: count it as the upgrade's.

**Slot use.** A record holds from its time until the host's next one, so a
range starts with the record in force at its start, which is kept however old
it is. A host that is unreachable, or `unread` because nothing is
coordinated, has no known busy slots, and repeats its last known slot counts.
A host that leaves `hosts.toml` gets one last `unread` record, code `other`.
A session parked in the merge queue holds no slot.

A record with a free slot says why it is not used, as a code with a detail:

| Code | The free slot is not used because |
| --- | --- |
| `nothing-ready` | no task is ready, or nothing is coordinated |
| `no-heavy-slot` | the task needs a heavy slot, and only ordinary ones are free |
| `usage-limit` | the task's harness is at a usage limit on the host |
| `paused` | the host is paused, or held by an upgrade |
| `unreachable` | the host did not answer |
| `other` | the detail says: a harness's cap, a lacking capability, a task tied to another host |

With several tasks waiting, the detail names one: the first in start order of
those with the first of `no-heavy-slot`, `usage-limit` and `other`.

**Waits.** `Waits` in `internal/reconcile` gives each ready task that does
not start the placement reason that `engine task show`, `engine summary` and
the slot record all use. A task held, blocked or at a question is not ready
and has none; nor has any task of a plan that is not planned.
