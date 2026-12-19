> **Owns:** server deployment, records, API, credentials and host status. **Not here:** updates, questions and the inbox (`operator-inbox.md`), dispatch, recovery, the merge queue, host calls (`coordinator.md`), the dashboard and the session view (`dashboard.md`), session signals (`session-signals.md`), host configuration (`hosts-and-sessions.md`), executor practices (the `engine` skill).

# Control server

`engine serve` owns plans, tasks, updates, attempts and merge queue entries, and runs the coordinator.

## Start

The server needs `tmux`. Each operator's `~/.config/engine/config.toml` names its host from `hosts.toml` (`[server] host = "devbox"`):

```sh
mkdir -p ~/.config/engine
(umask 077; openssl rand -hex 32 > ~/.config/engine/server-token)
engine serve
```

`engine serve` starts the server on that host (over ssh if remote), in tmux server `engine-server` (`tmux -L engine-server attach`). It logs to `~/.local/share/engine/server/serve.log` and advertises port 7331 of the host's Tailscale name. Restart: close its window and rerun.

A `services` host starts through its systemd unit, never a second tmux server; a failed start exits 1, naming its `journalctl --user -u`.

`--foreground` runs it in place, behind an SSH tunnel or TLS proxy, with `[server] url` instead of `host`. Without config.toml, the CLI uses `http://devbox:7331`; `ENGINE_SERVER_URL` overrides both. The CLI reads its credential from `~/.config/engine/server-token` or `ENGINE_SERVER_TOKEN_FILE`; workers get the advertised URL.

Backup: stop the server, run `engine serve --backup <new-path>`, restart it, and copy the backup off-machine. Restore with the server stopped, keeping the operator credential. Backups hold credentials: keep them private.

## Records and commands

IDs are global. Every task belongs to one plan; creating one without `--plan` fails.

**Dispatch priority.** Operators can add `--priority P0|P1|P2` to plan and task creation or card edits. A priority-only edit uses the `priority` operation. It changes scheduling without invalidating approval, clearing waits or interrupting sessions. An in-flight launch returns 409 until the host answers. Use `--priority inherit` to clear a task override. An absent priority means P2 for plans and inheritance for tasks. For dispatch order, load `coordinator.md`.

Card edits, approvals and workflow changes require the current `--version`. A plan's edit invalidates its approval; an active execution, children included, prevents an edit. Approve, run and stop take a plan and persist its coordination intent (`coordinator.md`). `engine run <plan> --after <ids>` makes it wait on those plans and tasks, refusing unknown IDs and cycles; a run, stop or edit drops the wait. `get`, `list`, `ps` and `plan-view` add a plan's derived, unstored `status` (`execution-protocol.md`), a task’s refused dispatch status, and plan delivery's `progress`, `landed` and `delivery_wait` (`plan-delivery.md`). Keyed task reads show placement waits, hosts and refusals. A provider rejection is recorded on the attempt without its error text.

`engine lint <plan-id>` checks a plan's tasks before approval, changing nothing, from one snapshot including outside dependencies. For delivery modes, gate contracts and the acceptance rule, load `plan-delivery.md`; for integration and what an integrated task satisfies, `plan-integration.md`; for the finalisation turn and delivery, `plan-finalisation.md`.

**Stopping a task.** Operator-only `engine task stop <task>` ends a running execution without failing it: in one transaction it holds the task, ends its attempt `stopped` (leaving the merge queue) and sets the task `todo`. Placement and `claim` skip a held task. `engine task resume <task>` lifts the hold; the next dispatch resumes the kept branch (`session-start.md`). Stopping without a running execution, or resuming a task not held, is a 409.

**Moving a task.** Operator-only `engine task move <task> [--host <h>] [--harness <h>]` ends a running attempt `moved`, keeping its state and queue place, and resumes it on that host (else off the old one) and harness. Off an unread host, it needs confirmation (`move-unconfirmed`, 409). A keyed move keeps its harness and requires an in-scope destination advertising the key ready. Incompatible moves return 409 before ending attempts.

**Stopping or moving a refused dispatch.** A dispatching attempt is a refused dispatch while its host has refused its latest launch: the coordinator's check before each launch sets the attempt's `launching`, and a refusal clears it. A check finding `launching` still set sets `unresolved` for good: that earlier launch's window may be open, whatever later hosts answer. Stop and move succeed on one at once, recording `ending` (`stopped` or `moved`) on the attempt, which stays dispatching; the stop otherwise acts as one, and the move records its destination without confirmation, as no window opened. The coordinator's next pass, before any launch and whether or not its host answers or its plan coordinates, ends it `refused` instead, uncounted, keeping `ending`: a stopped task stays held, and a moved one is dispatched where the move sends it. Only the coordinator launches, one call at a time, so no launch follows either. On any other dispatching attempt (a launch in flight, or an unresolved outcome) both are a 409 that names `engine attempt reconcile`.

**Pausing a host.** Operator-only `engine host pause|resume <host>` sets or lifts a pause in the host's record: placement and planners skip it, a dispatch to it is a 409, sessions carry on; `engine host move <host> [--harness <h>] [--yes]` pauses it and moves its running tasks (or that harness's), as `task move` does. A task whose launch is in flight is left for a repeat. An unread host is one `move-unconfirmed` 409 for all, until `--yes` or a terminal confirms. The operator's pause, resume or move takes over one recovery set; `host status` names whose a pause is.

**A refused launch.** The coordinator's `Refused` op records, on the dispatching attempt, `refused_since` (the first refusal), `refusals` (the count), and the latest `refusal` and `refusal_cause`; against a changed item version, or an attempt no longer dispatching, it is a 409 that writes nothing. For a task's `config` refusal it also ends the attempt `refused` (uncounted: no death, no strike, its window never opened) and returns a running task to `todo`, in the same transaction, with one message on the task, addressed to the operator unless an earlier refusal of the task named the same host, harness and reason. Placement then avoids the attempt's host and harness (`hosts-and-sessions.md`, "Placement").

**A task's API key.** `engine task create|edit --api-key-name <name>` selects a key declared for its `--harness` (`hosts-and-sessions.md`, "API keys"). Invalid selections return 400. Editing an inactive task changes or clears its field. Recovery keeps the attempt’s snapshot.

**Recovery incidents.** Only the coordinator writes them, and applies recovery's `recovery-*` restart, move, hold, pause and unpause transitions, in process, but for the watcher's operator-only `outage-report` of a server outage; operator-only `engine recovery status [--json]` reads them with its policy. For their lifecycle, keys and budgets, load `recovery-policy.md`.

**Completing outside engine.** `engine task complete-external <task-id> --version <n> --pr <url>` records outside work. For an operator, on an inactive todo or failed task with no open question, it records done and an unverified PR URL.

## API and storage

`POST /v1/command` accepts the Request in `internal/control/types.go`. Unknown fields, missing credentials and unknown operations fail; the credential sets authorship. Storage details stay in logs. For message parts, load `operator-messages.md`. A refused `engine attempt reconcile` is a 409, reason `reconcile-refused`.

Every write has a request key; reusing one for another command fails. Receipts expire after 7 days, so a later reuse is a new request; a dispatch receipt stays until its attempt ends. A call retries uncertain delivery once with the same key. A session's command (with `ENGINE_ATTEMPT_ID`) also retries connect errors, timeouts and 5xx for 90 seconds under that key, and its first retry prints one stderr line naming the key; a 4xx never retries. `ENGINE_RETRY_FOR` (a Go duration, `0` for none) sets the window for every server command but `engine attach`, defaulting to none for the operator; the prompt hook and the dashboard keep their own behaviour. An edit invalidates a placement decision before execution is reserved or launched.

The server alone writes its database, a table per record kind; reads are WAL transactions beside one writer. An older schema is first copied to `<db>.pre-v7`, owner-only (an existing copy stops it), then migrated in one transaction; newer is refused. A table or index added to version 7 is created on open, which older servers of that version ignore.

Operator-only `overview` and `plan-detail` each read in one transaction; an `updates` read of one item also returns its questions' statuses (`internal/control/aggregate.go`).

The operator credential is an owner-only regular file. Each dispatch creates an execution credential scoped to its plan or task; workers cannot approve, start coordination or read the operator inbox. Ending an attempt revokes its credential. Credentials are hashed for lookup; a dispatch receipt keeps its token privately for recovery. A credential reaches its host over SSH stdin, into an owner-only run file the window command exports; hooks recover their connection from the worktree's server-session record. Credential files are never collected.

## Host status

`host-status`, an operator-only read, returns the fleet as the latest coordinator pass read it: per `hosts.toml` host, reachability, slots, windows with attempts, quota and readiness. It is held in memory, starts empty, never contacts a host, so it ages when no plan coordinates. Unlike it, each host's last tmux start time is stored (`session-signals.md`, "Host-wide loss").
