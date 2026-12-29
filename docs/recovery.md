# Recovery

> **Owns:** what engine does when each of its ten failures hits, how each is detected, and the commands an operator or an agent runs to recover, including a planned reboot. **Not here:** the rules behind each response (`session-signals.md`, `coordinator.md`), host config and the server unit (`hosts-and-sessions.md`, `operator-setup.md`), the watcher's messages (`telegram.md`), the command reference (`control-server.md`).

Engine has three layers. The server (`engine serve`) runs the coordinator. Each host runs one tmux server with one session, `engine`. Each task gets one window in it, running its agent session. An initiative's session is outside these rules (`initiative-sessions.md`). A failure ends the work of the layer it hits: one window ends one task, a host's tmux server or reboot ends every task on that host, and a server failure ends nothing but cuts sessions off from their records.

Engine never asks before it resumes a dead task. First, recovery diagnoses: a short-lived agent weighs the evidence, and engine takes the permitted action it picks (`recovery-policy.md`). It asks only when recovery escalates and a choice belongs to you: a host unreachable for long, a session at its usage limit in modes that offer a choice, or a launch a host keeps refusing (`coordinator.md`, "A refused launch is asked about"). A server down is reported by message, a hung session as stuck work (`reports.md`); neither is a question. Several recovery commands are operator-only (`control-server.md`), so an agent session that runs them is refused.

## The failures

### 1. The server crashes

- **Detected:** on a host whose `hosts.toml` records a `services` unit, systemd restarts it (`Restart=on-failure`, `operator-setup.md`). Elsewhere nothing restarts the server. Sessions notice because their `engine` commands fail.
- **Engine does:** a session's command retries transient failures for a short window under its request key (`control-server.md`). An outage long enough to count wakes each idle session of a running task once and restarts stall timers (`session-signals.md`, "Server outage"). Sessions on the server's host run in their own tmux scope, so the unit's restart does not end them, unless host status reports `tmux_unit` (`tmux.md`; to move it out, 2).
- **Run:** nothing, if it comes back. If it does not, go to 8.

### 2. The server is upgraded or restarted

- **Detected:** it is planned.
- **Engine does:** `engine upgrade` stages the build everywhere, then stops the unit, backs up, swaps the build in, holds dispatch and starts the server; plugins and setups follow, each passing setup lifting its host's hold (`operator-setup.md`, "Upgrading"). Busy tasks carry on, and a session that dies during the upgrade is an engine bug: it keeps its tail and sends a notice (`session-signals.md`, "Upgrade"). A host not yet set up answers on the old protocol and is refused, so its sessions show unknown, not dead, and nothing new is placed there. An old plugin version stays while a window still runs it (`harnesses.md`).
- **Run:**
  1. On the server's host, `engine host status --json`. If it reports `tmux_unit`, the session tmux (its `pid`) started inside its `unit`, and a stop or restart of that unit would end every window there. Move it out first, ending nothing: list the unit's processes with `systemd-cgls --user-unit <unit>`, then pass the pids of the tmux server and of its descendants still listed in the unit (its pane loggers, and on some tmux builds its panes; `ps -o pid,ppid,cmd -p <pid>...` shows each one's parent) to `busctl --user call org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager StartTransientUnit 'ssa(sv)a(sa(sv))' engine-tmux.scope fail 1 PIDs au <count> <pid>... 0`. Rerun `systemd-cgls --user-unit <unit>` to see only `engine serve`'s processes left, and the status to see `tmux_unit` gone. If the status reports `tmux_unit_error` instead, the check is unknown: read the tmux server's `/proc/<pid>/cgroup` before you upgrade.
  2. `engine upgrade --dry-run`, to read the steps.
  3. `engine upgrade` (`operator-setup.md`, "Upgrading", says where to run it).
  4. For a host it reports, `engine setup --host <name>`, then rerun the upgrade.

  Rolling back the database is manual. The backup and the rules for an older database are in `control-server.md`.

### 3. One window or session is lost

- **Detected:** the next successful host read shows the window gone or its command exited.
- **Engine does:** it applies the vanish rules (`session-signals.md`, "Vanish"). A claimed task resumes on its own branch until repeated deaths fail it, and an unclaimed one gets early-death handling. The deaths that do not count are listed there. Outside legacy, recovery first chooses what follows (`recovery-deaths.md`).
- **Run:**
  1. `engine updates <task>` and `engine attach <task>` to read why it died.
  2. Nothing, for a resumed task. For a `failed` task, fix the cause, then set it back to `todo` with `engine task state <task> --version <n> --state todo`. The dashboard's retry does the same (`dashboard-writes.md`).

### 4. The tmux server dies, or the host reboots

- **Detected:** the first successful read after the host is back. Its tmux start time differs from the one saved, and every window last seen live is gone; or no tmux server runs at all (`session-signals.md`, "Host-wide loss"). Until then, the host is unreachable (7).
- **Engine does:** it reads this as one host-wide loss, not one death per task, and adds one line to `engine host log <host>`. The attempts it ends resume or return to `todo` without counting toward a cap or strike. Outside legacy, recovery may pause the host, or choose for it as one (`recovery-classes.md`, "Host"; `recovery-deaths.md`). A stale `.git/index.lock` in a kept worktree is removed before the resume (`session-start.md`). A `tmux kill-session -t engine` that leaves the server running counts each task's death instead.
- **Run:** nothing, if the host comes back. For a planned reboot, see "Planned reboot" below.

### 5. A session reaches its usage limit

- **Detected:** the harness's limit marker and state: `limited`, or waiting with a reset time.
- **Engine does:** a death is recorded as an uncounted `vanished` ending. In auto, recovery can wait at a known reset, resume, or move the task to eligible capacity. Advise adds a recommendation. Legacy uses the limit choice and timing in `session-signals.md`.
- **Run:** answer the question in `engine inbox --operator`, or run the move yourself:
  - `engine task move <task> --harness <h> --host <h>`
  - `engine host move <host> --harness <h>` for several tasks on one harness

  Add `--yes` only when you have checked that the old host is not still running the task (see 7).

### 6. A session hangs while "working"

- **Detected:** a `working` session goes quiet for the hung-session threshold (`session-signals.md`, "Hung session").
- **Engine does:** in `legacy`, the task is stuck, with its screen in a notice. Otherwise recovery waits, restarts or moves it, or hands it back (`recovery-classes.md`, "Session").
- **Run:** `engine attach <task>` to look; `engine tell <task> <text>` to nudge it; `engine task stop <task>` to push its branch and hold it in `todo`, keeping its worktree, then `engine task resume <task>`, and `engine task move <task>` to send it elsewhere.

### 7. A host is unreachable for long

- **Detected:** its `status` call fails. `engine host status --all` shows it unreachable (a cached read, which can be stale while no plan coordinates), and the dashboard shows its sessions as `unknown`.
- **Engine does:** its sessions are unknown, never dead: nothing is ended or moved, since they may still run. New tasks go elsewhere; a merge-queue head whose task is there ends `merge-refused` after a bounded wait, or outside legacy is held for merge recovery (`merge-queue.md`, "Refreshes and endings"); an integration queue whose next entry's task is there waits for it, or for its move. After the coordinator's wait, with running tasks there, you get one question (`coordinator.md`, "An unreachable host is asked about"): wait, the default; move its tasks; or stop each. If the host returns first, it resolves itself, with one note on each task. Outside legacy, recovery handles the host first, asking only if it escalates: it may pause the host, never moves work off it unread, and lifts its own pause once the host is healthy (`recovery-classes.md`, "Host").
- **Run:**
  - `engine host pause <host>`, to stop new placement there while you decide.
  - `engine host move <host>`, to move every task off it.
  - `engine task stop <task>`, for each task you want stopped.

  Moving off an unread host asks for confirmation, since the old session may still push. The old session's credential is revoked, so it cannot write to the server or request a merge (`control-server.md`, "API and storage"). Each kickoff warns that it may still push, and before any push the new session asks you if `origin`'s branch holds commits it lacks (`coordinator.md`, "Dispatch and recovery"). When the old host returns, its window is released, keeping the worktree, and you are told what was left unpushed.

### 8. The server is down and not coming back

- **Detected:** `engine watch`, a launchd agent on the operator's Mac, calls the server every minute. Two failures in a row send one Telegram message with the recovery commands (`telegram.md`, "The watcher").
- **Engine does:** outside legacy, the watcher starts a failed unit once (`recovery-classes.md`, "Server"); else nothing until the server returns. Sessions retry (1) and are woken once the gap ends. A second message says the server answers again.
- **Run:**
  - `engine server status`: the unit, API, database, disk, and the last 50 log lines, through the host `hosts.toml`'s `services` table names.
  - `engine server restart`, to restart its unit.
  - Remove `~/.local/share/engine/server/maintenance` on the server's host if an interrupted upgrade left it: it holds recovery.
  - If the server's host was off, the enabled unit starts the server at boot once the host is up (`operator-setup.md`, "The server's unit").

### 9. A host refuses to launch a task

- **Detected:** the host's reply to the launch refuses it, saying why. `engine ps` and the dashboard show the task as `dispatching (refused N times since <time>: <reason>)`.
- **Engine does:** a refusal of the host's own setup (`config`: it does not run the harness, or the harness's binary is missing) ends the dispatch and places the task on another host or harness on the next pass, telling you once; the refused pair is avoided for a while (`hosts-and-sessions.md`, "Placement"). For retries and notices on a `transient` refusal (an existing window or an unusable recorded branch), load `coordinator.md` ("Dispatch and recovery"). A harness whose binary a host's `status` finds missing takes no task there, and the host's log says so. Outside legacy, recovery first handles a dispatch refused, reserved or of unknown outcome for 10 minutes, and a task nowhere can start: it may reassign it, or end one its host shows nothing of (`recovery-classes.md`, "Dispatch").
- **Run:**
  - `engine setup --host <h>`, to fix the host: the next pass launches the task, or places it there again.
  - `engine task stop <task>`, or `engine task move <task> [--host <h>] [--harness <h>]`, or the dashboard's Stop and Move. On a refused dispatch they succeed at once: the stop holds the task, the move records where it goes, and the coordinator's next pass ends the dispatch without launching it again (`control-server.md`, "Stopping or moving a refused dispatch").
  - While a launch is in flight, or its outcome is unresolved, both are a 409. `engine attempt reconcile <attempt> <evidence>` ends an unresolved one once its host shows no window of the task's name and no run record of it (`coordinator.md`, "Dispatch and recovery").

### 10. A finalisation turn is stuck, or a delivery fails

- **Detected:** `engine merge-queue <repo>` shows turns in `final`. Only other merges on the same host wait, unless recovery keeps an overdue turn. The acceptance task's `final-offer`, `final-returned`, `final-turn`, `final-released` and `merge-refused` updates, and its notices, say why.
- **Engine does:** it releases a turn whose execution ended, whose plan stopped or whose deadline passed (outside legacy, after merge recovery), and one whose final merge was refused. It retries an undelivered offer. A refusal returns the task to running, to repair and gate fully again. A merge it cannot verify on the default branch is read back, never made twice. A PR merged at another head is never delivered. Cleanup waits for a verified delivery (`plan-finalisation.md`).
- **Run:**
  - `engine task stop <task>`, to release a stuck turn now; `engine task resume <task>` lets it ask again.
  - After a merge at another head, check what landed and revert it if wrong. If it is right, override the task, then the plan, to `done` (`changing-work.md`, "Override").
  - To undo a delivery, run the rollback its `delivered` update names.
  - Remove what a cleanup notice says it kept.

## Planned reboot

- **A session host:** run `engine host move <host>` first. It pauses the host and moves each of its tasks elsewhere. Once each moved task's branch is pushed and its window released (`coordinator.md`, "Dispatch and recovery"), reboot. Then run `engine host resume <host>`. Without the move, the reboot is still safe: the host-wide loss resumes its tasks without counting them (4).
- **The server's host:** run `engine host move <host>` first, as for a session host, then reboot. Rebooting it also stops the server, so the server's outage rules (1) and the watcher (8) apply. Run `engine server status` once it is back.

Server commands' flags and behaviour are in `control-server.md`; `engine upgrade` and `engine server` are in `operator-setup.md`, and `engine watch` in `telegram.md`. Every write takes a request key. A manual rerun gets a fresh key, so it is a new request, not a replay; to replay one, pass the key a retry printed with `--request-key`.
