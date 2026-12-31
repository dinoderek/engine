> **Owns:** server, records, API, credentials and status. **Not here:** inbox (`operator-inbox.md`), dispatch (`coordinator.md`), merges (`merge-queue.md`), UI (`dashboard.md`), signals (`session-signals.md`), hosts (`hosts-and-sessions.md`).

Current executors alone use `checkpoint` (continue/yield) and `final-wait` (`plan-finalisation.md`).

# Control server

## Start

The server needs `tmux`. In `~/.config/engine/config.toml`, set `[server] host = "devbox"` to a host from `hosts.toml`.

```sh
mkdir -p ~/.config/engine
(umask 077; openssl rand -hex 32 > ~/.config/engine/server-token)
engine serve
```

`engine serve` starts on that host, over SSH when remote. Attach: `tmux -L engine-server attach`. Logs: `~/.local/share/engine/server/serve.log`. The advertised URL uses the host's Tailscale name, port 7331. Restart: close its window, rerun.

A `services` host starts through systemd alone, exiting 1 with its `journalctl --user -u` command on failure.

`--foreground` runs it in place, behind an SSH tunnel or TLS proxy, with `[server] url` instead of `host`. Without config.toml, the CLI uses `http://devbox:7331`; `ENGINE_SERVER_URL` overrides both. The CLI reads its credential from `~/.config/engine/server-token` or `ENGINE_SERVER_TOKEN_FILE`; workers get the advertised URL.

Backup: stop the server, run `engine serve --backup <new-path>`, restart it, and copy the backup and `<new-path>.archive/` off-machine. Restore with the server stopped, the archive as `archive/` beside the database, keeping the operator credential. Backups hold credentials: keep them private.

## Records and commands

**Names.** Plan and task creates require CLI `--word` (2–16 lowercase letters or digits, immutable). The API allows omission. Repairs use `repair`. Reads derive `<short>-<word>-<id>` or `<short>-<id>`. Commands accept names and IDs case-insensitively. `--repo` accepts the slug’s first eight lowercased alphanumerics (repository ID if none) or a unique short name from operator-only `engine repo short <repo> <name> --version <n>` (2–8 lowercase letters or digits). Repository IDs reserve `r<digits>`.

**One-shots.** Operator-only `engine do --repo <repo> --word <word> --title <title> --body-file <card>` approves and starts a task with Outcome and Tests under a managed `one_shot` plan. Task delivery always applies. Dropping either drops both (`changing-work.md`).

**Dispatch priority.** `--priority P0|P1|P2` goes on create or edit. Priority-only edits use `priority`. Launches block priority and ordinary edits. Plans default to P2 and tasks inherit. Dispatch order: `coordinator.md`.

Sessions' changes require the current `--version`. Operators may omit it to approve, run, stop, drop, reopen, or edit anything but a body. Ordinary edits preserve approval, state, waits and sessions. For plan moves load `changing-work.md`. Placement fields and dependencies apply at next dispatch. `set` names changed fields. Approve, run and stop persist coordination intent (`coordinator.md`). `engine run <plan> --after <ids>` waits on those items, refusing unknown or dropped IDs and cycles. A run or stop drops the wait. `get`, `list`, `ps` and `plan-view` derive plan status (`execution-protocol.md`), task refusal status, and `progress`, `landed`, `delivery_wait` (`plan-delivery.md`). Lists beyond one plan and `overview` omit plan and task bodies. `get`, `list` and `summary` show why a ready task waits, and a keyed one's host and refusals.

`engine lint <plan-id>` checks a plan's tasks. Delivery modes and acceptance: `plan-delivery.md`.

**Stopping.** `engine task stop <task>` atomically holds it, ends its attempt `stopped`, leaves its queues, withdraws its open questions and sets `todo`. The coordinator then pushes the branch (`coordinator.md`). `engine task resume <task>` lifts the hold for redispatch once pushed (`session-start.md`). A task's session, never a planner's, stops only its own task, or its plan with it (`engine plan stop <plan>`), says `--why`, and resumes none; a merge or integration under way refuses. An initiative's: `initiatives.md`.

**Waiting.** Operator or current executor: `engine task wait <task> --after <id> --version <n>` atomically adds a same-repository dependency, releases queues and finalisation, ends the attempt `waiting` and sets `todo`. Dispatch resumes its branch after delivery (`plan-integration.md`). Failed, stopped or dropped dependencies leave it stuck.

**Adding and finishing.** A running or in-review task's additions to its own open plan need Outcome and Tests. `--waiters <ids>|none` names the unstarted tasks that wait for one, by default those waiting for its adder. `engine task finish <task> --result <line>`, from its own execution, sets a task `done` once its host confirms no change (`internal/hostops/unchanged.go`). Plan delivery: `plan-integration.md`.

**Repairs.** Operator-only `engine repo follow-ups <repo> on|off --version <n>` controls automatic repairs (default off). The operator or current executor can report with `engine follow-up` (engine skill). Each repository fingerprint reuses one unfinished repair, which runs alone under task delivery. Limits: `internal/control/follow_up.go`.

**Changing hosts.** `engine task move <task> [--host <h>] [--harness <h>] [--why <text>]`, by the operator or a session (`coordinator.md`, `initiatives.md`), ends a running (or waiting, or stopped and resumed) attempt `moved`, keeping its state and queue place, and resumes it on that host (else off the old one) and harness. Off an unread host, it needs confirmation (`move-unconfirmed`, 409). A keyed move keeps its harness and requires an in-scope destination advertising the key ready.

**Refused dispatch.** Launch checks set `launching`, refusals clear it. Finding it set makes `unresolved` permanent (possible open window). Only a refused dispatch without that ambiguity accepts stop or move during dispatch. Others return 409 naming `engine attempt reconcile`. Both record `ending` (`stopped` or `moved`). Before launching, even offline or outside coordination, the next pass ends it `refused`, uncounted, retaining `ending` and the hold or move destination.

**Host controls.** Operator-only `engine host pause|resume <host>` blocks or restores placement without ending sessions. Resume lifts upgrade and quiet holds. `host move <host> [--harness <h>] [--yes]` pauses and moves matching tasks, skipping launches in flight until repeated. Unread hosts require confirmation. Operator actions take over recovery holds.

**Refused launches.** Configuration refusals end attempts uncounted, return running tasks to todo and notify once per host, harness and reason (`hosts-and-sessions.md`, "Placement").

**Harness pins.** Operator-only `--harness` and `--pin-reason` set or clear (empty) one.

**Task API keys.** `--api-key-name` selects a declared key fitting the harness pin (`hosts-and-sessions.md`, "API keys"). Recovery keeps the attempt's snapshot.

**Recovery incidents.** Only the coordinator writes them, and applies recovery's `recovery-*` restart, move, hold, pause and unpause transitions, in process, but for the watcher's operator-only `outage-report` of a server outage; operator-only `engine recovery status [--json]` reads them with its policy. Policy and lifecycle: `recovery-policy.md`.

**Other records.** For `engine review` load `review-records.md` (metrics, exports: `review-metrics.md`), for steps, results, upgrades, outages and slot use `reports.md`, for the `timeline` op `task-timeline.md`, for operator-only `engine archive` `run-archive.md`, for `engine initiative` `initiatives.md`, for the operator-only `assist-*` and `assists` ops `assist-sessions.md`, for operator-only `engine repo behind` `merge-behind.md`, for `engine task merge-approve` `merge-queue.md`.

**Dropping, reopening, deleting, restoring.** Before you change or run one, load `changing-work.md`.

**Completing outside engine.** Operator-only `engine task complete-external <task-id> --version <n> --pr <url>` marks an inactive todo or failed task done, its PR unverified. Other statuses: `changing-work.md`, "Override".

## API and storage

`POST /v1/command` accepts the Request in `internal/control/types.go`. The credential sets authorship. A refused `engine attempt reconcile` is a 409, reason `reconcile-refused`.

`gate-observations-submit` stores a file, never a receipt or record, and operator-only `gate-observations-get` reads it (`gate-observations.md`). Other writes require request keys. A live key fails for another command; receipts expire after 7 days. Dispatch receipts outlast their attempt. Uncertain delivery retries once with the same key. Sessions also retry connection errors, timeouts and 5xx for 90 seconds using that key, named on stderr. 4xx never retries. `ENGINE_RETRY_FOR` (Go duration, `0` disables) sets the window, zero by default for operators. An edit invalidates placement before execution is reserved or launched.

An older schema is first copied to `<db>.pre-v7`, owner-only (an existing copy stops it), then migrated in one transaction; newer is refused. Older version 7 servers ignore later additions, showing gate runs without packed rows until the upgrade's backup is restored.

The operator credential is an owner-only regular file. Each session has a credential of its own ("Session access"). Ending an attempt revokes its credential except for exact replay of its ending command (including planning self-close, `selfEnding`). Credentials are hashed for lookup; a dispatch receipt keeps its token privately for recovery. A credential reaches its host over SSH stdin, into an owner-only run file the window command exports; hooks recover their connection from the worktree's server-session record. Credential files are never collected.

## Session access

`accessOps` classifies every operation. Every session reads ordinary work of its repository (`reach`), initiatives and drop previews too. Another repository's is refused, left out or a bare ID. Every session also changes that work (`sharedWork`): plans, cards, priorities, delivery, initiatives. The operator hears of changes to approved plans (`tellDirected`), but a planner's ordinary card writing, and keeps pins, API keys, agreed overrides, moves and repository settings (`sessionEdits`). A session's own item decides the rest. The operator inbox, private notices and privileged operations stay closed.

The server log (on a `services` host, its journal) gets a `session-access` JSON line (`accessLine`) for each live session's request that reaches another group's work or is refused access. A write is `committed` only after its commit; its retry is `replayed`, with the same `request`. A moved item appears before (`item`) and after (`now`). To find changes across groups:

```sh
sed -n 's/^.*session-access //p' ~/.local/share/engine/server/serve.log |
  jq -c 'select(.result=="committed" and any(.targets[]?; .relation!="same"))'
```

`engine updates <id>` shows the change, whose `author` is the line's `attempt`.

## Host status

Operator-only `host-status` reads the last pass's in-memory snapshot: reachability, slots, windows with attempts, quota (windows by reported length) and readiness per `hosts.toml` host.
