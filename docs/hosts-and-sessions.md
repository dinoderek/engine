# Hosts and sessions

> **Owns:** host config, task placement, the attempt as the session registry and how sessions are reached. **Not here:** how a session is started (`session-start.md`), dispatch and host ops (`coordinator.md`), session signals (`session-signals.md`), what a session does (the skills, `plugins/engine/skills/`), what it records (`telemetry.md`), each harness's adapter (`harnesses.md`) and launch line and tiers (`launch-lines.md`), how engine drives tmux (`tmux.md`).

## Hosts

For dispatch, Git credentials and run credential files, load `coordinator.md`.

**One file, every host.** `~/.config/engine/hosts.toml` is the same on every host (`engine setup --host <name>` copies it); each host's own name is in `~/.config/engine/host`.

**Addresses** go directly to `ssh`.

**Slots.** `(ram_gb - reserve_gb) / gb_per_session`, rounded down, is a host's sessions; `max_sessions` replaces it. The host counts live windows with same-named runs, so never an initiative's session (`initiative-sessions.md`). The coordinator discounts an executor waiting at the prompt on its own merge request from ordinary, heavy and harness counts. Its window stays live for observation and duplicate prevention. Dialogs, background jobs, limits and uncertain identities keep their slots. Pending wakes reserve capacity on the original host before new placements, oldest message first across plans. The server's host status reports this adjusted capacity.

**Heavy sessions.** A task is heavy when it requires a top-level `heavy_capabilities` entry; a host's `max_heavy_sessions` caps heavy sessions below its slots.

**Capabilities** are declared per host (`internal/hosts/hosts.go`). A task requires its card’s and repo’s capabilities.

```toml
default_harness = "claude"
harness_ratio = { claude = 4, codex = 1 }
gb_per_session = 8
reserve_gb = 8
heavy_capabilities = ["ios", "vm"]

[host.mac]
address = "<user>@<tailscale name>"
harnesses = ["claude", "codex"]
ram_gb = 48
reserve_gb = 16
max_heavy_sessions = 2
capabilities = ["macos", "ios", "vm", "docker"]
bin = { claude = "~/.local/bin/claude", codex = "~/.local/bin/codex" }

[host.devbox]
address = "<user>@<tailscale name>"
harnesses = ["claude", "codex"]
ram_gb = 32
capabilities = ["linux", "vm", "docker"]
bin = { claude = "~/.local/bin/claude", codex = "~/.local/bin/codex" }
```

**Services.** The optional `services` table names the control server's `systemctl --user` unit on its host, and optionally, as `ui`, the dashboard's (`engine ui`) unit, which must differ from the server's. Another manager, one key without the other, a `ui` without both, or a unit not ending `.service` is refused at load. Only one host may record it: that host is where `engine server status|restart` and the watcher reach the server.

Each harness runs through its pinned `bin`, never a `PATH` lookup. For launch lines, tiers and roles such as `decider`, load `launch-lines.md`.

**Recovery.** For the optional `[recovery]` table, load `recovery-policy.md`.

**API keys.** An `[api_keys.<name>]` table declares a named API key a task may select instead of its harness's usual sign-in. It holds metadata only: non-empty `hosts` and `harnesses`, each defined in the file; any other key, a secret or a path included, is refused at load. Setup and `engine serve` refuse a declaration whose harness's adapter cannot run on a named key. Each listed host stores the key itself: to enroll, check or smoke it, load `operator-setup.md`.

```toml
[api_keys.codex-openai]
hosts = ["mac", "devbox"]
harnesses = ["codex"]
```

## Placement

In start order, each ready task goes to a host with a free slot (a heavy slot for a heavy task), the chosen harness signed in, launchable and under its cap, every capability the task requires, not paused, held quiet or held by `engine upgrade` (`readiness.md`), a tmux server whose working directory exists (`tmux.md`), a passed readiness probe for its repo (`readiness.md`), and no usage limit on that host × harness (`session-signals.md`, "Death at a limit"). Among those, most free slots wins, then fewest capabilities, then lowest name.

**Paused.** A pause is the operator's (`engine host pause`) or recovery's own; the host record and `engine host status` say whose. The operator's pause, resume or move takes recovery's over, a resume lifts an upgrade's hold and a quiet hold too, and recovery lifts only its own: to change that, load `recovery-classes.md`.

**Quiet.** `engine host quiet` keeps new sessions, keyed ones too, off a host for a measurement. It never sets, lifts or replaces a pause or an upgrade's hold. Its end applies when the record is read (`QuietAt`), so no pass or restart prolongs it. For who holds it and when it ends early, load `initiative-sessions.md`.

**Named API keys.** Keyed tasks keep their harness and require in-scope hosts advertising the key ready. Host status reports local readiness without paths or key bytes. Keyed placement skips subscription sign-in and usage gates.

**Launchable.** Each `status` reports, per harness the host lists, whether its pinned binary is an executable file, by a stat that never runs it. Placement skips an unlaunchable host × harness, and the wait names it; the pair is back on the first `status` that finds the binary. The operator gets one note per host, harness and reason, naming `engine setup --host <h>`.

**Load.** Each `status` carries a load sample. The server keeps one per host per pass for 14 days.

**Refused.** A task whose launch a host refused for its own setup (an attempt ended `refused`, not by the operator's stop or move: `control-server.md`) avoids that host × harness for 10 minutes, as the refusal may have a cause `status` cannot see; after that, the pair is back once `status` shows it launchable. An unpinned card may take another harness on the host, a pinned one only another host, a moved task only where its move sends it. With none, the task waits without a placement notice, the operator having had the refusal's; a refusal `status` cannot see is then tried again every 10 minutes, telling the operator only of a new reason.

Dispatch names its rule: `card`, `move`, `ratio` or `default`. An unpinned task tries positive weights by ascending `(live sessions + 1) / weight`, breaking ties by `default_harness`, then name. Without a ratio it uses `default_harness`. To set fixed or temporary weights from the CLI or dashboard, load [dashboard writes](dashboard-writes.md).

**Quota.** An unpinned card tries near-full harnesses last, unless all are: those that used `quota_threshold` percent of any window, by default `{ five_hour = 90, seven_day = 95 }`. The fleet's newest reading counts; a window past its reset, or absent, is empty.

An unplaced task stays ready; the operator is notified once if no host could take it with every slot free. The planner uses its `planner` role (`launch-lines.md`) and the plan's harness, operator balance or `default_harness`.

## Attempts and naming

An attempt is the session registry: the server's record of a task's or plan's session (`engine attempt list`). `engine ps`, `engine attach` and the dashboard resolve through it.

To change how a session starts, load `session-start.md`.

A session is named `<repo>-<task>` in its tmux window and run ID. Harness titles use `<name> · <title>`. For name derivation, load `control-server.md`.

## Seeing and reaching sessions

- **Browser:** the dashboard, `engine ui`, on loopback or Tailscale, port 7332.
- **Terminal:** `engine ps` lists tasks and waiting plans; `engine attach <task-id>` runs `tmux attach` on the host, over `ssh -t` if remote; `engine host status --all` shows the fleet.
- **Phone:** an SSH app over Tailscale: `tmux attach -t engine`, `Ctrl-b w`.
- **Apps:** Claude apps and claude.ai/code (Remote Control); Codex apps when the session joined the daemon.
