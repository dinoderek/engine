> **Owns:** server deployment, records, API, credentials and host status. **Not here:** updates, questions and the inbox (`operator-inbox.md`), dispatch, recovery, the merge queue, host calls (`coordinator.md`), the dashboard and the session view (`dashboard.md`), session signals (`session-signals.md`), host configuration (`hosts-and-sessions.md`), executor practices (the `engine` skill).

# Control server

`engine serve` owns plans, tasks, updates, attempts and merge queue entries, and runs the coordinator.

## Start

The server needs `tmux`. In `~/.config/engine/config.toml`, set `[server] host = "devbox"` to a host from `hosts.toml`.

```sh
mkdir -p ~/.config/engine
(umask 077; openssl rand -hex 32 > ~/.config/engine/server-token)
engine serve
```

`engine serve` starts on that host (SSH for remote hosts). Attach with `tmux -L engine-server attach`. Logs go to `~/.local/share/engine/server/serve.log`; the advertised URL uses the host's Tailscale name, port 7331. Close its window and rerun to restart.

A `services` host starts through systemd alone. On failure, it exits 1 with its `journalctl --user -u` command.

`--foreground` runs it in place, behind an SSH tunnel or TLS proxy, with `[server] url` instead of `host`. Without config.toml, the CLI uses `http://devbox:7331`; `ENGINE_SERVER_URL` overrides both. The CLI reads its credential from `~/.config/engine/server-token` or `ENGINE_SERVER_TOKEN_FILE`; workers get the advertised URL.

Backup: stop the server, run `engine serve --backup <new-path>`, restart it, and copy the backup and its `<new-path>.archive/` off-machine. Restore with the server stopped, the archive back as `archive/` beside the database, keeping the operator credential. Backups hold credentials: keep them private.

## Records and commands

IDs are global. Every task belongs to one plan; creating one without `--plan` fails.

**Dispatch priority.** Operators set `--priority P0|P1|P2` on create or edit. The priority-only `priority` operation preserves approvals, waits and sessions. During a launch it returns 409 until the host answers. Plans default to P2 and tasks inherit. For dispatch order, load `coordinator.md`.

Card edits, approvals and workflow changes require the current `--version`. A plan's edit invalidates its approval; an active execution, children included, prevents an edit. Approve, run and stop take a plan and persist its coordination intent (`coordinator.md`). `engine run <plan> --after <ids>` makes it wait on those plans and tasks, refusing unknown or cancelled IDs and cycles; a run, stop or edit drops the wait. `get`, `list`, `ps` and `plan-view` add a plan's derived, unstored `status` (`execution-protocol.md`), a task’s refused dispatch status, and plan delivery's `progress`, `landed` and `delivery_wait` (`plan-delivery.md`). Keyed task reads show placement waits, hosts and refusals. A provider rejection is recorded on the attempt without its error text.

`engine lint <plan-id>` checks a plan's tasks before approval, changing nothing, from one snapshot including outside dependencies. For delivery modes, gate contracts and the acceptance rule, load `plan-delivery.md`; for integration and what an integrated task satisfies, `plan-integration.md`; for the finalisation turn and delivery, `plan-finalisation.md`.

**Stopping a task.** Operator-only `engine task stop <task>` ends a running execution without failing it: in one transaction it holds the task, ends its attempt `stopped` (leaving the merge queue) and sets the task `todo`. Placement and `claim` skip a held task. `engine task resume <task>` lifts the hold; the next dispatch resumes the kept branch (`session-start.md`). Stopping without a running execution, or resuming a task not held, is a 409.

**Moving a task.** Operator-only `engine task move <task> [--host <h>] [--harness <h>]` ends a running attempt `moved`, keeping its state and queue place, and resumes it on that host (else off the old one) and harness. Off an unread host, it needs confirmation (`move-unconfirmed`, 409). A keyed move keeps its harness and requires an in-scope destination advertising the key ready. Incompatible moves return 409 before ending attempts.

**Stopping or moving a refused dispatch.** A dispatching attempt is a refused dispatch while its host has refused its latest launch: the coordinator's check before each launch sets the attempt's `launching`, and a refusal clears it. A check finding `launching` still set sets `unresolved` for good: that earlier launch's window may be open. Stop and move succeed on one at once, recording `ending` (`stopped` or `moved`) on the attempt, which stays dispatching; the stop otherwise acts as one, and the move records its destination without confirmation, as no window opened. The coordinator's next pass, before any launch and whether or not its host answers or its plan coordinates, ends it `refused` instead, uncounted, keeping `ending`: a stopped task stays held, and a moved one is dispatched where the move sends it. Only the coordinator launches, one call at a time, so no launch follows either. On any other dispatching attempt (a launch in flight, or an unresolved outcome) both are a 409 that names `engine attempt reconcile`.

**Pausing a host.** Operator-only `engine host pause|resume <host>` sets or lifts a pause in the host's record: placement and planners skip it, a dispatch to it is a 409, sessions carry on; `engine host move <host> [--harness <h>] [--yes]` pauses it and moves its running tasks (or that harness's), as `task move` does. A task whose launch is in flight is left for a repeat. An unread host is one `move-unconfirmed` 409 for all, until `--yes` or a terminal confirms. The operator's pause, resume or move takes over one recovery set; `host status` names whose a pause is.

**A refused launch.** The coordinator's `Refused` op records, on the dispatching attempt, `refused_since` (the first refusal), `refusals` (the count), and the latest `refusal` and `refusal_cause`; against a changed item version, or an attempt no longer dispatching, it is a 409 that writes nothing. For a task's `config` refusal it also ends the attempt `refused` (uncounted: no death, no strike, its window never opened) and returns a running task to `todo`, in the same transaction, with one message on the task, addressed to the operator unless an earlier refusal of the task named the same host, harness and reason. Placement then avoids the attempt's host and harness (`hosts-and-sessions.md`, "Placement").

**Task API keys.** `engine task create|edit --api-key-name <name>` selects a declared key for `--harness` (`hosts-and-sessions.md`, "API keys"). Inactive tasks can change or clear it. Recovery keeps the attempt's snapshot.

**Recovery incidents.** Only the coordinator writes them, and applies recovery's `recovery-*` restart, move, hold, pause and unpause transitions, in process, but for the watcher's operator-only `outage-report` of a server outage; operator-only `engine recovery status [--json]` reads them with its policy. For their lifecycle, keys and budgets, load `recovery-policy.md`.

**Review records.** An execution submits its review rounds and their dispositions with `engine review`; for their keys, findings block and attestation, load `review-records.md`; for review metrics and exports, `review-metrics.md`.

**Task timeline.** The `timeline` op reads a task's ordered events and phases; for their sources, storage and the append, load `task-timeline.md`.

**Run archive.** Operator-only `engine archive list|get` reads each run's archived files; for their storage, uploads and retries, load `run-archive.md`.

**Cancelling a plan.** Operator-only `engine plan cancel <plan> --version <n>` sets it and its unfinished tasks `cancelled`, which nothing leaves, dropping coordination, waits and queue places. It is a 409 while one runs, merges, asks, holds the finalisation turn or blocks another plan's task. PRs, branches and worktrees are yours to close.

**Completing outside engine.** Operator-only `engine task complete-external <task-id> --version <n> --pr <url>` marks an inactive todo or failed task done with an unverified PR URL, provided it has no open question.

## API and storage

`POST /v1/command` accepts the Request in `internal/control/types.go`. Unknown fields, missing credentials and unknown operations fail; the credential sets authorship. Storage details stay in logs. For message parts, load `operator-messages.md`. A refused `engine attempt reconcile` is a 409, reason `reconcile-refused`.

Writes require request keys. Using a live key for another command fails. Receipts expire after 7 days, freeing the key for reuse. Keep dispatch receipts at least until their attempt ends. Uncertain delivery retries once with the same key. Sessions (`ENGINE_ATTEMPT_ID`) also retry connection errors, timeouts and 5xx for 90 seconds using that key, naming it on stderr at first retry. 4xx never retries. `ENGINE_RETRY_FOR` (Go duration, `0` disables) sets the window, zero by default for operators. `engine attach`, the prompt hook and dashboard use their own behaviour. An edit invalidates placement before execution is reserved or launched.

The server alone writes its database, a table per record kind; reads are WAL transactions beside one writer. An older schema is first copied to `<db>.pre-v7`, owner-only (an existing copy stops it), then migrated in one transaction; newer is refused. A table or index added to version 7 is created on open, which older servers of that version ignore.

Operator-only `overview` and `plan-detail` each read in one transaction; an `updates` read of one item also returns its questions' statuses (`internal/control/aggregate.go`).

The operator credential is an owner-only regular file. Each dispatch creates an execution credential scoped to its plan or task; workers cannot approve, start coordination or read the operator inbox. Ending an attempt revokes its credential. Credentials are hashed for lookup; a dispatch receipt keeps its token privately for recovery. A credential reaches its host over SSH stdin, into an owner-only run file the window command exports; hooks recover their connection from the worktree's server-session record. Credential files are never collected.

## Host status

Operator-only `host-status` reads the last pass's in-memory snapshot: reachability, slots, windows with attempts, quota and readiness per `hosts.toml` host. It starts empty and ages between passes. The server also persists each host's last tmux start time (`session-signals.md`, "Host-wide loss").
