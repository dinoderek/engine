# Reports

> **Owns:** the stuck state: its reasons and limits; the records kept for progress reports: steps, results, upgrades, outages, slot use and waits; what each means and how long it is kept; the status and progress reports and their settings. **Not here:** a task's timeline (`task-timeline.md`), the dashboard's look (`dashboard-style.md`), how outages and upgrades are handled (`session-signals.md`), placement (`hosts-and-sessions.md`), the live queue (`queue-report.md`).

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

Not stuck: a session at a usage limit that will reset, one that waits on
engine (`session-signals.md`, "Stalls"), work the operator stopped, a done task's worktree that recovery kept,
and a cause recovery still handles. A wait or a quiet spell is left out while
another reason explains it, and `recovery` takes in the block, refusal or
failure it gave up on. Host trouble is never stuck: it is in the host's log
and `engine host status`.

An initiative's round that is ready, late or held by a prompt is not stuck
either. `Waiting` in the summary and the status report holds it
(`waitingRounds`), and every surface shows it as waiting for you, apart from
what is stuck. All group an initiative's plans (`initiatives.md`).

**Where a cause comes from.** The read finds what the records show. The
coordinator finds the rest, such as a waiting session, and each pass replaces
the plan's causes (`Service.SawCauses`), so a pass that finds one no longer
clears it. No answer from a host ends no cause: its sessions', an unpushed
branch's, or an item's that no host could start. Each limit is one constant
that decisions and causes share. A cause that mostly ends by itself, such as a
failed push, counts once it has lasted its limit (`Cause.After`). One of the
whole fleet is told on each running plan: an unreadable `hosts.toml`, or a
scheduler whose passes all failed for 10 minutes.

**Notices.** Every notice kind has a class (`NoticeClasses` in
`internal/control/parts.go`): a question, commentary on its item's thread, a
line in its host's log, or `stuck`, commentary on a condition the read shows.
Nothing alerts on a notice; an initiative's round has a message of its own
(`initiative-rounds.md`). A new producer whose condition only the operator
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
A parked session holds no slot (`hosts-and-sessions.md`, "Slots").

A record with a free slot says why it is not used, as a code with a detail:

| Code | The free slot is not used because |
| --- | --- |
| `nothing-ready` | no task is ready, or nothing is coordinated |
| `no-heavy-slot` | the task needs a heavy slot, and only ordinary ones are free |
| `usage-limit` | the task's harness is at a usage limit on the host |
| `paused` | the host is paused, held by an upgrade, or held quiet |
| `unreachable` | the host did not answer |
| `other` | the detail says: a harness's cap, a lacking capability, a task tied to another host |

With several tasks waiting, the detail names one: the first in start order of
those with the first of `no-heavy-slot`, `usage-limit` and `other`.

**Waits.** `Waits` in `internal/reconcile` gives each ready task that does
not start the placement reason that `engine task show`, `engine summary` and
the slot record all use. A task held, blocked or at a question is not ready
and has none; nor has any task of a plan that is not planned.

## The status report

The operator-only `status` read serves `engine report status` (data with
`--json`) and Now. Running work uses the summary’s sessions. A step before
the session started belongs to another attempt. Done includes tasks on a
plan branch, counted separately until delivery.

The board publishes a snapshot at the end of dispatch. Next takes the first
ten waits across turns in placement order and counts the rest. Changed tasks
drop out until another pass. Slot counts include reservations and exclude
parked sessions. The harness split counts live windows. While no work is
coordinated the last host read keeps its timestamp. Before any read there
is no timestamp. Now shows the newest page of each host’s log.

## Settings

`engine report settings` shows them and `engine report settings <setting>
<value>` changes one. They are the operator's alone to read or
change, and hold from the next Telegram scan. The Now page has a form.

| Setting | Values | Default |
| --- | --- | --- |
| `notifications` | `actions` or `all`: what Telegram sends unasked (`notifications.md`) | `actions` |
| `plan_messages` | `plan`, `task` or `off`: how Telegram follows plans | `plan` |
| `quiet` | a daily span such as `22:00-07:00`, in the server host's time zone, in which every message is silent, or `none` | `none` |
| `progress_times`, `status_times` | when Telegram sends each report: times such as `09:00,18:00`, or `none` | `09:00`; `none` |
| `pinned_status` | `on` or `off`: a status message kept pinned in Telegram | `on` |

Only changed settings are stored. A new one is a row of `reportSettings` in
`internal/control/reportsettings.go` and a field of the form. The server
refuses an unknown key or value, saying what it accepts.

## The progress report

The operator-only op `progress` returns what happened in a period:
`engine report progress` prints it, or its data with `--json`, and the
dashboard's Progress page shows it. Each surface words and draws the data
itself, so a new kind of event or reason needs words in `report_text.go`,
`progress.js`, `slots.js` and `internal/telegram/progresstext.go`.

**Period.** From its start, included, to its end, excluded; the last 24 hours
unless the request says, and at most 31 days. An end in the future is now. An
age counts real hours, through a change of clock.

**Finished and delivered.** A task finishes when it becomes `done`, and is on
main when its repository delivers it: at once in task delivery, with its
plan's final PR in plan delivery. One finished without a change is counted
apart, never on main. The totals count what finished in the
period. A task that finished before it and reached main in it is listed with
its plan, marked `earlier`, and not counted again.

| Level | Events |
| --- | --- |
| Headline | plan or one-shot completed, engine upgraded, server down |
| Listed | task finished, plan started, task failed, question asked, decision taken for the operator, host unreachable or paused, usage limit reached, session died or moved |
| Counted only | review rounds, gate runs, merge queue retries, automatic recoveries |
| Left out | cancellations, pushes, CI runs, routine messages |

What finished is in `delivered`, never in `events`. An outage or a host's
pause that belongs to an upgrade is part of the upgrade's event. While
nothing is coordinated no host is read, which ends no pause, limit or
unreachable spell.

**Slot rows.** Which slot a session used is not recorded: rows are worked out
at each read. Each session, in the order they started, takes the first free
row of its host and keeps it to its end, so the same records give the same
rows. A session waiting to merge holds no slot, so its stretch is hollow, and
the session that took its slot may need an `extra` row. A wait for a
finalisation turn is drawn filled, parked or not. Phases are the task
timeline's; a session that outlives its task runs on as `cleanup`, or as
`gap` when the task failed.

**Empty stretches.** A slot's row with no session takes its reason from slot
use, with three codes of its own: `unrecorded`, when no record covers it;
`in-use`, when every slot was busy, its session being on another row; and
`no-slot`, when the host had fewer slots.

**Size.** A report too large for one reply folds stretches shorter than
`coarse` seconds into their neighbours; totals, lists and counts stay exact.
