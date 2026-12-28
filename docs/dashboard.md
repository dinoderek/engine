# Dashboard and session view

> **Owns:** the dashboard's reads (`engine ui`) and the session view it and the CLI read. **Not here:** the records, API and inbox (`control-server.md`, `operator-inbox.md`), the dashboard's writes (`dashboard-writes.md`), how a pass reads a session (`session-signals.md`).

For the records it reads, load `control-server.md`; to change its writes, `dashboard-writes.md`.

## Dashboard

`engine ui` serves `127.0.0.1:7332` and, unless `--local`, that port of the machine's Tailscale addresses; `--listen` takes another loopback address.

GET and HEAD forward only `readOps` in `internal/ui/upstream.go`, with `Cache-Control: no-store`. Failed reads leave prior data marked stale. For the Gates page, load `gate-reports.md`.

Decisions shows delegated answers and review rulings (`unattended.md`). Task panels show reviews, attestations, audits and timelines. The Metrics view filters by repo, plan, reviewer model and UTC dates. To change its counts, load `review-metrics.md`.

A refresh reads `overview`, `plan-detail` and thread `updates` after its cursor. A 400 or 404 on an aggregate read triggers fallback for ten minutes. Descriptions render as CommonMark plus tables: raw HTML stays text, images show alt text, and only absolute http, https and mailto links act. For message parts, load `operator-messages.md`. The inbox and thread render parts or the full body as text.

Rows and panels show names but links keep IDs. One-shots open the task directly. The list defaults to coordinated plans, newest change first; only its Deleted state lists deleted work (`changing-work.md`). A plan's creation and last change are its first update and the newest on it or its tasks, acknowledgements aside.

The per-plan view lists unfinished prerequisites, other plans' included. Inbox shows questions and stuck work. For Now and Progress, load `reports.md`; for Initiatives, `initiatives.md`. A todo task waiting to start has the plan's question as feedback. On Plans and Sessions, "Needs feedback" opens the question's thread at its update over it, on the plan's thread when it asked (`internal/ui/static/sessions.js`).

Plan delivery shows branch, progress, waits, validation and task landings (`plan-delivery.md`). Finalisation names the holder, host and which merges pause (`plan-finalisation.md`).

Each task has one summary: done or dropped is done (dropped is uncounted); failed and needs-human are blocked; an active attempt, or a running or in-review state, is in progress; an unfinished prerequisite or a held todo task, or one under the plan's open question (its read's `question`), is blocked; todo under an approved plan is ready; anything else is blocked. Coordination does not change it.

## Session view

`session-view`, an operator-only read, returns one row per item's current, unended or resumable attempt, by item number. The fields in `internal/control/sessions.go` are the whole contract; credentials, screens, run files and bodies never join them.

- `last_seen` is when a host last reported the window live; it survives `unknown` and `exited` observations.
- `observed` is the harness's `working`, `waiting` or `limited`; `live` for an open window with no harness state; `exited` once a reachable host shows the window gone; otherwise `unknown`. An exited attempt stays listed until engine ends it.
- `feedback` is the item's unresolved question, including one its session asked on its plan. Waiting without one is not a feedback request.
- `latest` is the item's newest message update (`humanKinds` in `internal/control/sessions.go`) with a body, excluding coordinator notices. A task's preview never shows its plan's messages.

Observations live in an in-memory cache keyed by attempt, so a request never contacts a host. Coordinator passes store their host reads, and a background loop refreshes stale ones, one read in flight per host. The timings are in `internal/controlrun/observe.go`.
