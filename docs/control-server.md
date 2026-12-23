> **Owns:** server deployment, records, API, credentials and host status. **Not here:** updates, questions and the inbox (`operator-inbox.md`), dispatch, recovery, host calls (`coordinator.md`), the merge queue (`merge-queue.md`), the dashboard and the session view (`dashboard.md`), session signals (`session-signals.md`), host configuration (`hosts-and-sessions.md`), executor practices (the `engine` skill).

# Control server

## Start

The server needs `tmux`. In `~/.config/engine/config.toml`, set `[server] host = "devbox"` to a host from `hosts.toml`.

```sh
mkdir -p ~/.config/engine
(umask 077; openssl rand -hex 32 > ~/.config/engine/server-token)
engine serve
```

`engine serve` starts on that host, over SSH when remote. Attach with `tmux -L engine-server attach`. Logs go to `~/.local/share/engine/server/serve.log`; the advertised URL uses the host's Tailscale name, port 7331. Close its window and rerun to restart.

A `services` host starts through systemd alone. On failure, it exits 1 with its `journalctl --user -u` command.

`--foreground` runs it in place, behind an SSH tunnel or TLS proxy, with `[server] url` instead of `host`. Without config.toml, the CLI uses `http://devbox:7331`; `ENGINE_SERVER_URL` overrides both. The CLI reads its credential from `~/.config/engine/server-token` or `ENGINE_SERVER_TOKEN_FILE`; workers get the advertised URL.

Backup: stop the server, run `engine serve --backup <new-path>`, restart it, and copy the backup and `<new-path>.archive/` off-machine. Restore with the server stopped, the archive as `archive/` beside the database, keeping the operator credential. Backups hold credentials (keep them private) but no observation cache.

## Records and commands

**Names.** Plan and task creates require CLI `--word` (2–16 lowercase letters or digits, immutable). The API allows omission. Repairs use `repair`. Reads derive `<short>-<word>-<id>` or `<short>-<id>`. Commands accept names and IDs case-insensitively. Prefixes are verified before replay. `--repo` accepts the slug’s first eight lowercased alphanumerics (repository ID if none) or a unique short name from operator-only `engine repo short <repo> <name> --version <n>` (2–8 lowercase letters or digits). Repository IDs reserve `r<digits>`.

**One-shots.** Operator-only `engine do --repo <repo> --word <word> --title <title> --body-file <card>` approves and starts a task with Outcome and Tests under a managed `one_shot` plan. Both share the word. Task delivery always applies. Optional `--after` works like run. Operator-only `engine task cancel <task> --version <n>` cancels both under plan cancellation rules.

**Dispatch priority.** Operators set `--priority P0|P1|P2` on create or edit. The priority-only `priority` operation preserves approvals, waits and sessions. During a launch it returns 409 until the host answers. Plans default to P2 and tasks inherit. For dispatch order, load `coordinator.md`.

Card edits, approvals and workflow changes require the current `--version`. Plan edits invalidate approval. Active executions, children included, block edits. Approve, run and stop persist coordination intent (`coordinator.md`). `engine run <plan> --after <ids>` waits on those items, refusing unknown or cancelled IDs and cycles. A run, stop or edit drops the wait. `get`, `list`, `ps` and `plan-view` derive plan status (`execution-protocol.md`), task refusal status, and `progress`, `landed`, `delivery_wait` (`plan-delivery.md`). Lists beyond one plan and `overview` omit plan and task bodies. Keyed reads show placement waits, hosts and refusals. Attempts record provider rejection without error text.

`engine lint <plan-id>` checks a plan's tasks before approval, changing nothing, from one snapshot including outside dependencies. For delivery modes, gate contracts and acceptance rule, load `plan-delivery.md`; for integration and what an integrated task satisfies, `plan-integration.md`; for the finalisation turn and delivery, `plan-finalisation.md`.

**Stopping.** Operator-only `engine task stop <task>` atomically holds it, ends its attempt `stopped`, leaves the merge queue and sets `todo`. Placement and claim skip holds. The coordinator then pushes the branch, telling the operator once on failure (`coordinator.md`). `engine task resume <task>` lifts the hold for redispatch once pushed (`session-start.md`).

**Waiting.** Operator or current executor: `engine task wait <task> --after <id> --version <n>` atomically adds a same-repository dependency, releases queues and finalisation, ends the attempt `waiting` and sets `todo`. Dispatch resumes its branch after delivery (`plan-integration.md`). Satisfied waits do nothing. Questions and in-flight launches, merges or integrations return 409. Failed, stopped or cancelled dependencies block and notify once.

**Repairs.** Operator-only `engine repo follow-ups <repo> on|off --version <n>` controls automatic repairs (default off). The operator or current executor can report with `engine follow-up` (engine skill). Each repository fingerprint reuses one unfinished repair. A new repair runs independently under task delivery with repository gates and review. Repairs cannot report recursively. Titles allow 200 bytes on one line. Fingerprints start with an ASCII letter or digit and allow up to 128 ASCII letters, digits or `._:/-` characters.

**Moving a task.** Operator-only `engine task move <task> [--host <h>] [--harness <h>]` ends a running (or waiting, or stopped and resumed) attempt `moved`, keeping its state and queue place, and resumes it on that host (else off the old one) and harness. Off an unread host, it needs confirmation (`move-unconfirmed`, 409). A keyed move keeps its harness and requires an in-scope destination advertising the key ready. Incompatible moves return 409 before ending attempts.

**Refused dispatch.** Launch checks set `launching`, refusals clear it. Finding it set makes `unresolved` permanent (possible open window). Only a refused dispatch without that ambiguity accepts stop or move during dispatch. Others return 409 naming `engine attempt reconcile`. Both record `ending` (`stopped` or `moved`). No confirmation needed. Before launching, even offline or outside coordination, the next pass ends it `refused`, uncounted, retaining `ending` and the hold or move destination.

**Host controls.** Operator-only `engine host pause|resume <host>` blocks or restores placement without ending sessions. Resume lifts upgrade holds. `host move <host> [--harness <h>] [--yes]` pauses and moves matching tasks, skipping launches in flight until repeated. Unread hosts require confirmation. Operator actions take over recovery holds (`host status`).

**Refused launches.** `Refused` records timing, count, reason and cause on a dispatching attempt. Stale versions return 409. Configuration refusals end task attempts uncounted, return running tasks to todo and notify once per host, harness and reason (`hosts-and-sessions.md`, "Placement").

**Harness pins.** Plans and tasks default to automatic placement. Only operators add, change or clear (empty) a pin, with `--harness` and `--pin-reason`. Ordinary edits must repeat it. `engine updates` records the decision.

**Task API keys.** `--api-key-name` selects a declared key compatible with the card's harness pin (`hosts-and-sessions.md`, "API keys"). Recovery keeps the attempt's snapshot.

**Recovery incidents.** Only the coordinator writes them, and applies recovery's `recovery-*` restart, move, hold, pause and unpause transitions, in process, but for the watcher's operator-only `outage-report` of a server outage; operator-only `engine recovery status [--json]` reads them with its policy. Policy and lifecycle: `recovery-policy.md`.

**Review records.** An execution submits review rounds and dispositions with `engine review` (`review-records.md`; metrics and exports: `review-metrics.md`).

**Task timeline.** The `timeline` op reads a task's ordered events and phases (`task-timeline.md`).

**Run archive.** Operator-only `engine archive list|get` reads archived runs (`run-archive.md`).

**Cancelling a plan.** Operator-only `engine plan cancel <plan> --version <n>` sets it and its unfinished tasks `cancelled`, which nothing leaves, dropping coordination, waits and queue places. It is a 409 while one runs, merges, asks, holds the finalisation turn or blocks another plan's task. PRs, branches and worktrees are yours to close.

**Merge approvals.** Operator-only `engine task merge-approve`: load `merge-queue.md`.

**Completing outside engine.** Operator-only `engine task complete-external <task-id> --version <n> --pr <url>` marks an inactive todo or failed task done with an unverified PR URL, provided no question is open.

## API and storage

`POST /v1/command` accepts the Request in `internal/control/types.go`. Unknown fields, missing credentials and unknown operations fail; the credential sets authorship. Storage details stay in logs. For message parts, load `operator-messages.md`. A refused `engine attempt reconcile` is a 409, reason `reconcile-refused`.

`gate-observations-submit` stores a file, never a receipt or record, and operator-only `gate-observations-get` reads it (`gate-observations.md`). Other writes require request keys. Using a live key for another command fails. Receipts expire after 7 days, freeing the key. Dispatch receipts outlast their attempt. Uncertain delivery retries once with the same key. Sessions (`ENGINE_ATTEMPT_ID`) also retry connection errors, timeouts and 5xx for 90 seconds using that key, naming it on stderr at first retry. 4xx never retries. `ENGINE_RETRY_FOR` (Go duration, `0` disables) sets the window, zero by default for operators. An edit invalidates placement before execution is reserved or launched.

The server alone writes its database, a table per record kind; reads are WAL transactions beside one writer. An older schema is first copied to `<db>.pre-v7`, owner-only (an existing copy stops it), then migrated in one transaction; newer is refused. A table or index added to version 7 is created on open, which older servers of that version ignore.

The operator credential is an owner-only regular file. Each dispatch creates an execution credential scoped to its plan or task; workers cannot approve, start coordination or read the operator inbox. Ending an attempt revokes its credential, except exact replay of the wait or blocking report that ended it. Credentials are hashed for lookup; a dispatch receipt keeps its token privately for recovery. A credential reaches its host over SSH stdin, into an owner-only run file the window command exports; hooks recover their connection from the worktree's server-session record. Credential files are never collected.

## Host status

Operator-only `host-status` reads the last pass's in-memory snapshot: reachability, slots, windows with attempts, quota and readiness per `hosts.toml` host. The server also persists each host's last tmux start time (`session-signals.md`, "Host-wide loss").
