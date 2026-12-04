# Hosts and sessions

> **Owns:** host config, task placement, the attempt as the session registry, how sessions are started and reached. **Not here:** dispatch and host ops (`coordinator.md`), session signals (`session-signals.md`), what a session does (the skills, `plugins/engine/skills/`), what it records (`telemetry.md`), each harness's adapter (`harnesses.md`) and launch line and tiers (`launch-lines.md`), how engine drives tmux (`tmux.md`).

## Hosts

For dispatch, Git credentials and run credential files, load `coordinator.md`.

**One file, every host.** `~/.config/engine/hosts.toml` is the same on every host (`engine setup --host <name>` copies it); each host's own name is in `~/.config/engine/host`.

**Names and addresses.** A host's name is its `[host.<name>]` key, never a hostname or IP; its `address` goes to `ssh` as is, unposted.

**Slots.** `(ram_gb - reserve_gb) / gb_per_session`, rounded down, is a host's sessions; `max_sessions` replaces it. Only a live window with a same-named run takes a slot.

**Heavy sessions.** A task is heavy when it requires a top-level `heavy_capabilities` entry; a host's `max_heavy_sessions` caps heavy sessions below its slots.

**Capabilities** are declared per host (`internal/hosts/hosts.go`). A task requires its card's plus its repository's, which `engine repo edit` replaces.

```toml
default_harness = "claude"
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

**Services.** The optional `services` table names the control server's `systemctl --user` unit on its host. Another manager, one key without the other, or a unit not ending `.service` is refused at load. Only the host `engine server status|restart` and the watcher reach may record it; each refuses a config where several do.

Each harness runs through its pinned `bin`, never a `PATH` lookup. For launch lines and tiers, load `launch-lines.md`.

## Placement

In start order, each ready task goes to a host with a free slot (a heavy slot for a heavy task), the chosen harness signed in and under its cap, every capability the task requires, not paused, a tmux server whose working directory exists (`tmux.md`), a passed readiness probe for its repo (`readiness.md`), and no usage limit on that host × harness (`session-signals.md`, "Death at a limit"). Among those, most free slots wins, then fewest capabilities, then lowest name.

For an unpinned card, `harness_ratio` scores each positive-weight harness by `(live sessions across hosts + 1) / weight`; the lowest wins, ties prefer `default_harness`, then name. If no host fits, the next harness is tried. Without a ratio, `default_harness` is used.

**Quota.** An unpinned card tries near-full harnesses last, unless all are: those that used `quota_threshold` percent of any window, by default `{ five_hour = 90, seven_day = 95 }`. The fleet's newest reading counts; a window past its reset, or absent, is empty.

An unplaced task stays ready; the operator is notified once if no host could take it with every slot free. The planner starts at `deep` on the plan's harness, else `default_harness`.

## Attempts and naming

An attempt is the session registry: the server's record of a task's or plan's session (host, harness, run ID, tmux window, state; `engine attempt list`). 

A session is named `<repo>-<task>` in its tmux window, run ID and branch; the harness apps title it `t<n> · <title>` (`p<n>` for a planner).

## Starting a session

The coordinator picks the host (`coordinator.md`); `control-spawn` then:

1. creates the worktree on `task/<repo>-<task>` (the repo's `worktree create` when it has one, else `git worktree add`) and marks the branch with its run (`branch.<branch>.engineRun`). A re-dispatch adopts a branch a run of the task marked, window or not, as it is (unpushed and uncommitted work included), fast-forwarded to `origin`'s tip when clean and behind it; refused when the two diverged or `origin` is ahead of uncommitted changes; the kickoff names its head. Before adopting, it removes the worktree's `.git/index.lock` when no process holds it open and no git process works there (`lsof` must be installed, else a locked adoption fails); the kickoff notes the removal; a held lock refuses adoption. A resume of an unmarked branch reopens `origin`'s at its tip;
2. trusts the worktree, and any directory the launch adds, for its harness, and opens the window `<repo>-<task>`;
3. runs the launch line at the task's tier with the adapter's flags and a kickoff naming the `engine` skill's mode, the task or plan, attempt and reviewer model. `ENGINE_*` variables and `ENGINE_UNATTENDED=1` (hands-off) come from `/bin/sh`, or from the adapter when the session joins a remote-control daemon;
4. writes `run.json` (`telemetry.md`) before the window opens for a daemon-joined session, whose hooks find their run by it.

Spawn refuses a missing `hosts.toml` or host entry, an unknown or unrunnable harness, or an existing window; slots, capabilities and caps are placement's alone.

**Preflight:** `engine start --check` runs `gh auth status`, then a light-tier session exercising `gh`, `engine` and `/tmp`; it exits 1 on a gh failure or a denied, stalled or skipped step.

## Seeing and reaching sessions

- **Browser:** the dashboard, `engine ui`, on loopback or through a tunnel.
- **Terminal:** `engine ps` lists tasks with their attempts; `engine attach <task-id>` runs `tmux attach` on the host, over `ssh -t` if remote.
- **Phone:** an SSH app over Tailscale: `tmux attach -t engine`, `Ctrl-b w`.
- **Apps:** Claude apps and claude.ai/code (Remote Control); Codex apps when the session joined the daemon.
