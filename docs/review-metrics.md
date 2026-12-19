# Review metrics

> **Owns:** review metrics and exports: the selection, each metric's definition, their read ops, `engine review metrics` and `engine export`. **Not here:** the records they read (`review-records.md`), timeline events and phases (`task-timeline.md`).

Metrics are computed on read from the review records, never stored, by one
module, `internal/control/review_metrics.go`. Every reader of metrics calls
it, so their numbers agree.

## Selection

`--repo`, `--plan` and `--task` select tasks. `--model` selects rounds by
their reviewer's model, and only tasks with such a round. `--since`
(inclusive) and `--until` (exclusive) bound a task's start: its first
selected round's submission or, for a task without rounds, its first
delivery audit. Each takes a date (midnight UTC), an RFC 3339 time, or an
age such as `30d` or `12h`. Without filters, every record counts. A task
with neither a round nor a delivery audit is never selected, so neither
metrics nor exports include it. A task's
execution sees only the tasks it may read.

## Metrics

A task's rounds are its selected rounds in submission order; a reviewed
task has at least one.

| Metric | Counts |
| --- | --- |
| Rounds per task | reviewed tasks' rounds: mean and median |
| First-round approval | reviewed tasks whose first round approved |
| Approval within two rounds | reviewed tasks with an approval among their first two rounds |
| Tasks with 3+ rounds | reviewed tasks with three rounds or more |
| Review time | per reviewed task, its rounds' time from start to submission, summed: total, mean and median |
| First approval to delivery | per task, from its first approval's submission to its first delivery audit at or after it |
| Must-fix and optional findings | each class's findings, and per round with parsed findings |
| Findings first raised after round 1 | findings of a task's second or later round whose disposition names no `earlier` finding |
| Optional findings by disposition | `implemented`, `deferred`, `declined`, `disputed`, or `none` yet |
| Reviews after approval | rounds after an approved round of their task, by reason |
| Review hard stops | the tasks' questions of class `review`, on the task or asked by it on its plan |
| Never escalated | findings declined or disputed on a task without a `review` question |
| Delivered heads | delivery audits by status: covered, uncovered, no review, no approval, and unsettled (pending or failed) |
| Unparsed rounds | rounds whose findings block did not parse; their findings count nowhere |

## Reading and export

The `review-metrics` read op returns them; `engine review metrics [--json]`
prints them, with the selection flags.

`engine export reviews|timeline` writes JSON Lines for the selection: one
round per line, with its findings, dispositions and `next`, or one timeline
event, with its phase. The `review-export` and `timeline-export` ops return
a page of whole tasks, about 1 MiB, and `next`: the last task it holds. The
next page asks for the tasks after it.
