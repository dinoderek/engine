> **Owns:** server deployment, records, API, credentials, the inbox and host status. **Not here:** dispatch, recovery, the merge queue, host calls (`coordinator.md`), the dashboard (`dashboard.md`), session signals (`session-signals.md`), host configuration (`hosts-and-sessions.md`), executor practices (the `engine` skill).

# Control server

`engine serve` owns the records and runs the coordinator. For dispatch, recovery and merges, load `coordinator.md`.

## Start

The server needs `tmux`. Each operator's `~/.config/engine/config.toml` names its host from `hosts.toml` (`[server] host = "devbox"`):

```sh
mkdir -p ~/.config/engine
(umask 077; openssl rand -hex 32 > ~/.config/engine/server-token)
engine serve
```

`engine serve` starts the server on that host (over ssh if remote), in tmux server `engine-server`. It logs to `~/.local/share/engine/server/serve.log` and advertises port 7331 of the host's Tailscale name. To restart, close its window and rerun.

A `services` host starts through its systemd unit, never a second tmux server; a failed start exits 1, naming its `journalctl --user -u`.

`--foreground` runs it in place, for other networks: behind an SSH tunnel or TLS proxy, with `[server] url` instead of `host`. Without config.toml, the CLI uses `http://devbox:7331`; `ENGINE_SERVER_URL` overrides both. The CLI reads its credential from `~/.config/engine/server-token` or `ENGINE_SERVER_TOKEN_FILE`; workers get the advertised URL.

Backup: stop the server, run `engine serve --backup <new-path>`, restart it, and copy the backup off-machine. Restore with the server stopped, keeping the operator credential. Backups hold credentials: keep them private.

## Records and commands

IDs are global. Every task belongs to one plan; creating one without `--plan` fails.

Edits, approvals and workflow changes require the current `--version`. A plan's edit invalidates its approval; an active execution, children included, prevents an edit. Approve, run and stop take a plan and persist its coordination intent (`coordinator.md`). `get`, `list` and `plan-view` add a plan's `status` (`execution-protocol.md`).

`engine lint <plan-id>` checks a plan's tasks before approval, changing nothing, from one snapshot including outside dependencies.

**Stopping a task.** Operator-only `engine task stop <task>` ends a running execution without failing it: in one transaction it holds the task, ends its attempt `stopped` (leaving the merge queue) and sets the task `todo`. Placement and `claim` skip a held task. `engine task resume <task>` lifts the hold; the next dispatch resumes the kept branch (`hosts-and-sessions.md`). Stopping without a running execution, or resuming a task not held, is a 409.

**Moving a task.** Operator-only `engine task move <task> [--host <h>] [--harness <h>]` ends a running attempt `moved`, keeping its state and queue place, and resumes it on that host (else off the old one) and harness. Off a host the latest pass did not read, it is a 409 (`move-unconfirmed`: the old session may still push) until `--yes` or a terminal confirms.

**Pausing a host.** Operator-only `engine host pause|resume <host>` sets or lifts a pause: placement and planners skip it, a dispatch to it is a 409, sessions carry on; `engine host move <host> [--harness <h>] [--yes]` pauses it and moves its running tasks (or that harness's), as `task move` does. A task still dispatching is left for a repeat. An unread host is one `move-unconfirmed` 409 for all.

**Completing outside engine.** `engine task complete-external <task-id> --version <n> --pr <url>` records outside work. For an operator, on an inactive todo or failed task with no open question, it records done and a PR URL, unverified.

## API and storage

`POST /v1/command` accepts the Request in `internal/control/types.go`. Unknown fields, missing credentials and unknown operations fail; the credential sets authorship. A refused `engine attempt reconcile` is a 409, reason `reconcile-refused`.

Every write has a request key; reusing one for another command fails. Receipts expire after 7 days, so a later reuse is a new request; a dispatch receipt stays until its attempt ends. A call retries uncertain delivery once with the same key. A session's command (with `ENGINE_ATTEMPT_ID`) also retries connect errors, timeouts and 5xx for 90 seconds under that key; a 4xx never retries. `ENGINE_RETRY_FOR` (a Go duration, `0` for none) sets the window for every server command but `engine attach`, defaulting to none for the operator; the prompt hook and the dashboard keep their own behaviour. An edit invalidates a placement decision before execution is reserved or launched.

The server alone writes its database, a table per record kind; reads are WAL transactions beside one writer. An older schema is first copied to `<db>.pre-v7`, owner-only (an existing copy stops it), then migrated in one transaction; newer is refused.

Operator-only `overview` and `plan-detail` each read in one transaction; an `updates` read also returns its questions' statuses (`internal/control/aggregate.go`).

The operator credential is an owner-only regular file. Each dispatch creates an execution credential scoped to its plan or task; workers cannot approve, start coordination or read the operator inbox. Ending an attempt revokes its credential. Credentials are hashed for lookup; a dispatch receipt keeps its token for recovery.

## Updates and operator inbox

Updates are immutable and ordered; read up to 200 after a cursor. A question atomically holds a task in `needs-human`: its own, or the asking task (the update's `task`) when a session asks on its plan. Acknowledgements and replies leave it unresolved. Resolution records the decision and restores each held task's earlier state, unless another question holds it, its state changed or its execution ended. A task's own questions, including one it asked on its plan, block its state changes, completion, merge and quota resume. A plan's question blocks only planner handoff and its tasks' first dispatch. A **fleet question** (the coordinator's, about a host) has no item and holds nothing; for what an answer runs, load `coordinator.md` (unreachable) or `session-signals.md` (limit).

**Choices and class.** `ask` takes `choices`, `recommended` (an index) and `class` (a hard-stop class in lower case); `internal/control/question.go` holds the limits. `updates`, `inbox`, a plan's `question` and `feedback` return them. A resolution by choice records its text as the body, then any note. Resolving a resolved question (by operator or pane answer) is a 409 `already-resolved`, writing nothing; a replayed request key returns its first result.

**Pane input.** `pane-input`, from a session's prompt hook (`harnesses.md`), records the operator's pane text verbatim on its item. It records a `pane-answer` resolving the oldest open question holding it that predates the typed text (host clock, ±30 seconds), the session's own first, never a task's for a planner, and releases holds as a resolution does; otherwise, or for a harness command such as `/compact`, it is a `pane-message` resolving nothing. A post unsigned, failing the attempt's `pane_key`, or missing from the transcript still counts, adding one coordinator note to the operator.

Operator messages appear in the cross-repository inbox: informational ones leave on acknowledgement, singly or in bulk (`ack-all`, never questions); questions leave on resolution. Idle, unrestricted sessions get wake-up pointers for others' messages on their item; tasks also for their plan's messages and resolutions, except coordinator notices and operator messages.

## Host status

`host-status`, an operator-only read, returns the fleet as the latest coordinator pass read it: per `hosts.toml` host, reachability, slots, windows with attempts, quota and readiness. It is held in memory, starts empty, never contacts a host, so it ages when no plan coordinates. Unlike it, each host's last tmux start time is stored (`session-signals.md`, "Host-wide loss").
