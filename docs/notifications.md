# Notifications

> **Owns:** what Telegram sends unasked under each value of `notifications`, what rings, how stuck work is grouped into alerts, plan messages, quiet hours. **Not here:** delivery, buttons, commands and the watcher (`telegram.md`), why an item is stuck and the settings' values (`reports.md`), a round's messages (`initiative-rounds.md`).

`actions`, the default, interrupts only for what the operator has to act on and
for major failures. `all` also sends what engine does by itself. A new message
is one or the other: gate it on `ReportSettings.Routine` unless the operator
must act on it.

| Sent unasked | `actions` | `all` |
| --- | --- | --- |
| A question that needs an answer | rings | rings |
| Stuck work | rings once for each cause | rings once for each entry |
| Stuck work you chose to wait on | no | silent |
| A round to decide on, or a prompt in its session | rings | rings |
| A late round | rings if it has no session | rings |
| A planning session's link | no | rings |
| Plan and task messages, completions | no | as `plan_messages` says |
| Scheduled reports, the daily decisions | no | silent |
| The pinned status | silent | silent |
| A troubleshooting session's message (`assist-sessions.md`) | silent | silent |
| Server down, recovery escalated (the watcher) | rings | rings |
| Server answers again | silent | rings |
| Recovery started the server, or recommends it | no | rings |

Commands always answer, and `/progress` holds the decisions not yet seen
(`telegram.md`, "Reports").

## Stuck work

One audible message goes out when an item becomes stuck (`reports.md`), naming
why and the command to run. The message is edited, silently, when why changes
and when it clears. The same alert sends nothing within 30 minutes of clearing.
What a question covers sends nothing either: the question's message tells it,
silently if the alert has rung.

**One cause, one alert.** At `actions` entries are one alert only where the
records prove one cause (`control.Alerts`), never because they look alike:

- They have the same shared cause: the same repair starts each, such as a
  sign-in, a harness's binary or a host's own setup (`Cause.Ways`), or it is the
  whole fleet's, as an unreadable `hosts.toml` or a failing scheduler is
  (`Cause.Shared`). A refusal for any other reason is of one execution, and
  incidents under one parent have only begun together.
- An item waits only on items that failed, were stopped or are blocked, and
  each of those has an alert, which then names it as held up.

An entry with a second cause of its own is in no other's alert. A cause of the
whole fleet rings apart from the item's own. A question about refused starts, or
its answer, covers only the entries it names and only that refusal. The alert
says what is held up, what recovery tried and one command. A new cause that
several items can have must set `Ways` or `Shared`, or each of them rings.

**When the setting changes** nothing is sent again, but a cause of the whole
fleet that was told only beside an item's own. An alert takes over the
standing message of one of its entries, and the others' stay until they clear. At
`all`, an entry that a standing alert covers, or takes in, sends none of its own.

## Plans

At `all`, each plan or one-shot has one silent message from when it starts,
edited whenever what it shows changes: finished tasks with their result lines,
running tasks with their host, and how many are left. When it
completes, a new, audible message lists its tasks and results. A dropped
plan only has its message edited. The setting `plan_messages` (`reports.md`)
replaces the plan's message with one silent message for each task's start and
finish (`task`), or with nothing (`off`); completions are sent in every mode.
A live message is left as it is while the mode is not `plan`, and edited again
once it is. A message that nears Telegram's limit drops its oldest finished
tasks, as a count.

At `actions` a live plan message is still edited, and what would have been sent
counts as told, so turning `all` on tells only what happens next.

## Quiet hours

In the setting `quiet`'s span every message is still sent, but
silently, and scheduled reports wait for its end. The watcher does not read
it.
