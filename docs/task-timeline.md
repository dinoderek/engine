# Task timeline

> **Owns:** each task's timeline: its events, their sources and keys, when they are derived and stored, the GitHub fetch, phases, the read and the append. **Not here:** the records the events come from (`control-server.md`, `review-records.md`), the merge queue (`merge-queue.md`).

The server keeps one ordered timeline per task, from its own records, GitHub
times and what other sources append. Nothing waits on it: a failure to derive
or fetch never holds up a merge, an integration or a delivery.

## Events

An event is keyed by task, source and source ID. The `timeline` table
keeps events indefinitely and never overwrites them. Open spans appear on reads and are stored
once they end.

| Source | Events |
| --- | --- |
| `attempt` | each session, a span from its dispatch (`dispatch`, `retry`, or `move` after a moved attempt) to its end; `session-end` with its reason; `idle` and `limited` spells; a limit `resume` |
| `update` | `session-start`; each `step`; state changes; created, held, resumed, completed outside, finished without a change and cleaned; each `question` a span to its resolution, with its `reply` and `answer` (or `withdrawn`) updates, a plan question's included; each merge, integrate or finalisation-turn request a span to the reply that ends its wait, else the next request of its kind; the queue and delivery replies, a plan's delivery being its acceptance task's final `merged` |
| `review` | each round, a span from its start to its submission; its `disposition` |
| `review-audit` | delivery audit results and failed attempts. For coverage and retries, load `review-records.md`. |
| `github` | `pr-opened`, `pr-merged`, each `push`, each `ci` run, and the fetch's own `github-fetched`, `github-failed` and `github-abandoned` |
| `run` | the run summary: a `gate` span per lane, a `reviewer` span per reviewer subagent, and `run-summary` (`run-archive.md`) |
| `archive` | `archived`, `archive-partial`, `archive-failed`, `archive-abandoned` and `archive-missing` |

## Derivation

Reads combine stored events with events derived from records. The
coordinator stores derived events each pass while a task has a session,
at limit resume and at GitHub fetch.

An attempt keeps only its current idle and limit starts. A wait on engine
is idle time too, though no stall. The pass that
sees a spell end stores it. An outage ends idle spells at the last pass
before it. An attempt ending closes its open spells. Empty spells are
omitted.

## GitHub times

A GitHub fetch falls due when a merge or integration records the task
done. A plan's acceptance task is due at its final merge. Each pass
before the merge queue, up to three `github-times` host ops use the
task's current host or the server's. With `gh`, each reads the PR and
up to a hundred pushes and Actions runs per attempt branch and PR head.
A push uses the repository activity time. A completed run spans its
start to its last update.

A failed fetch stores `github-failed` and is retried a minute later, the
wait doubling to an hour; the tenth failure also stores
`github-abandoned`, and the fetch is not retried. A host whose engine predates the op fails until upgraded.

## Phases

Phases are computed on read, never stored. Each span gives one: a question
`operator`, a limit spell `limited`, a review round or `reviewer` span `reviewing`, a `gate`
event `gating`, a CI run `ci`, a queue request `queued`, an idle spell
`idle`, a session `working`. Where spans overlap, the phase is the first in
that order. A stretch no span covers is a `gap`, and after a `done` task's
last merge or integration, a covered stretch is `cleanup`.

Phases run from the first span's start to the close: the read's time while
the task is unfinished, else its last event other than GitHub fetch, audit and archive bookkeeping, and `run-summary`.
An open span runs to the close. An event's phase is the stretch starting at,
or holding, its time. Events are ordered by time, then source (`attempt`,
`update`, `review`, `github`, then the rest by name), then source ID, with
numbers compared as numbers.

## Reading and appending

`engine timeline <task> [--json]` reads events and phases via `timeline`,
with the task's read scope. Update text uses the scope of `updates`.

`Tx.AppendTimeline` takes a task, source, source ID, time, kind, detail
and span end. It reports whether the event was new. Missing keys or
times, reversed spans and open spans fail the transaction. Each `gate` span adds the
attempt's matching run reference, drift flags and peak load when available.

## Repository task floor

`engine timeline floor --repo <id> [--since <when>] [--json]` calls
`timeline-floor` for a readable repository. An execution with repository
access sees the aggregate across all its plans. The read counts tasks by
their recorded transition to `done`, from the inclusive cutoff through
the read time. The cutoff defaults to 30 days and accepts a date (midnight UTC),
RFC 3339 time or age such as `30d`.

Each task contributes the sum of its closed dispatch, retry and move
spans, or zero with no closed spans. The lower quartile is the value at
rank ⌈n/4⌉ in ascending order. The median averages the two middle values
for an even sample. Both round to the nearest whole minute, with halves
rounded up. The read stores nothing. With no tasks, text says so and JSON
reports a zero count and zero minute fields.
