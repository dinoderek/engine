# Task timeline

> **Owns:** each task's timeline: its events, their sources and keys, when they are derived and stored, the GitHub fetch, phases, the read and the append. **Not here:** the records the events come from (`control-server.md`, `review-records.md`), the merge queue (`coordinator.md`).

The server keeps one ordered timeline per task, from its own records, GitHub
times and what other sources append. Nothing waits on it: a failure to derive
or fetch never holds up a merge, an integration or a delivery.

## Events

An event is keyed by task, source and source ID, stored once in the
`timeline` table and never changed. The table joins version 7 by its
additive path (`control-server.md`, "API and storage"); retention never
sweeps it. A span has an end. One still running is open: a read shows it,
and it is stored only once it has ended. The kinds are constants in
`internal/control/timeline_derive.go` and `internal/control/timeline_ops.go`.

| Source | Events |
| --- | --- |
| `attempt` | each session, a span from its dispatch (`dispatch`, `retry`, or `move` after a moved attempt) to its end; `session-end` with its reason; `idle` and `limited` spells; a limit `resume` |
| `update` | `session-start`; state changes; created, held, resumed, completed outside and cleaned; each `question` a span to its resolution, with its `reply` and `answer` updates, a plan question's answer included; each merge, integrate or finalisation-turn request a span to the reply that ends its wait, else the next request of its kind; the queue and delivery replies, a plan's delivery being its acceptance task's final `merged` |
| `review` | each round, a span from its start to its submission; its `disposition` |
| `review-audit` | delivery audit results and failed attempts. For coverage and retries, load `review-records.md`. |
| `github` | `pr-opened`, `pr-merged`, each `push`, each `ci` run, and the fetch's own `github-fetched`, `github-failed` and `github-abandoned` |
| `run` | the run summary: a `gate` span per lane, a `reviewer` span per reviewer subagent, and `run-summary` (`run-archive.md`) |
| `archive` | `archived`, `archive-partial`, `archive-failed`, `archive-abandoned` and `archive-missing` |

## Derivation

A read adds, to the stored events, what the records give that is not
stored yet, so a task from before timelines reads one from the records it
has. The coordinator stores a task's derived events at each pass while the task has a
session, at a limit resume and at its GitHub fetch.

An attempt keeps only the start of its current idle or limit spell, so the
pass that sees one end stores it, ending then. A server outage ends idle
spells at the last pass before it. An ended attempt's open spell ends with
it. A spell that ends as it starts is not stored.

## GitHub times

A task's fetch falls due once: when a merge, or an integration that
finishes it, records it done. A plan's acceptance task is due at its final
merge. Each pass, before the merge queue, makes up to three due fetches with
the `github-times` host op, on the task's current host, else the server's
own. With that host's `gh` it reads the PR (`gh pr view`), then for each
branch of the task's attempts and the PR's head, the pushes in the
repository's activity API and the GitHub Actions runs, a hundred of each.
A push's time is the activity's; a run is a span from its start to its last
update once completed. Other CI systems are not read.

A failed fetch stores `github-failed` and is retried a minute later, the
wait doubling to an hour; the tenth failure also stores
`github-abandoned`, and the fetch is not retried. A host whose engine predates the op fails until upgraded.

## Phases

Phases are computed on read, never stored. Each span gives one: a question
`operator`, a limit spell `limited`, a review round or `reviewer` span `reviewing`, a `gate`
event `gating`, a CI run `ci`, a queue request `queued`, an idle spell
`idle`, a session `working`. Where spans overlap, the phase is the first in
that order. A stretch no span covers is a `gap`, and after a finished task's
last merge or integration, a covered stretch is `cleanup`.

Phases run from the first span's start to the close: the read's time while
the task is unfinished, else its last event other than GitHub fetch, audit and archive bookkeeping, and `run-summary`.
An open span runs to the close. An event's phase is the stretch starting at,
or holding, its time. Events are ordered by time, then source (`attempt`,
`update`, `review`, `github`, then the rest by name), then source ID, with
numbers compared as numbers.

## Reading and appending

The `timeline` read op returns a task's events, each with its phase, and its
phases, scoped like the task's other reads. `engine timeline <task>` prints
them, or with `--json` the read's reply. A worker gets no text of an
update it could not read with `updates`, such as a question on another plan.

Another source appends with `Tx.AppendTimeline`: task, its own source name,
source ID, time, kind, detail and, for a span, its end. It reports whether
it stored the event; an event already stored under the key stays as it is.
One without a task, source, source ID, kind or time, ending before it
starts, or still open, fails the transaction. A gate lane's run is a span of
kind `gate`; its detail adds the attempt's stored run of that start: reference, verdict, drift.
