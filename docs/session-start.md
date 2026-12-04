# Starting a session

> **Owns:** how a session is started: its worktree and branch, its window, the launch line and kickoff, the run record, spawn's refusals, the preflight check, and a moved task's resume. **Not here:** host placement and slots (`hosts-and-sessions.md`), dispatch and host ops (`coordinator.md`), launch lines and tiers (`launch-lines.md`), each harness's adapter (`harnesses.md`), how engine drives tmux (`tmux.md`), what a run records (`telemetry.md`).

The coordinator picks the host (`coordinator.md`); `control-spawn` then:

1. creates the worktree on `task/<repo>-<task>` (the repo's `worktree create` when it has one, else `git worktree add`) and marks the branch with its run (`branch.<branch>.engineRun`). A re-dispatch adopts a branch a run of the task marked, window or not, as it is (unpushed and uncommitted work included), fast-forwarded to `origin`'s tip when clean and behind it; refused when the two diverged or `origin` is ahead of uncommitted changes; the kickoff names its head. Before adopting, it removes the worktree's `.git/index.lock` when no process holds it open and no git process works there (`lsof` must be installed, else a locked adoption fails); the kickoff notes the removal; a held lock refuses adoption. A resume of an unmarked branch reopens `origin`'s at its tip;
2. trusts the worktree, and any directory the launch adds, for its harness, and opens the window `<repo>-<task>` in the session `engine`;
3. runs the launch line at the task's tier with the adapter's flags and a kickoff naming the `engine` skill's executor or planner mode, the task or plan, attempt and reviewer model. `ENGINE_*` variables and `ENGINE_UNATTENDED=1` (hands-off) come from `/bin/sh`, or from the adapter when the session joins a remote-control daemon;
4. writes `run.json` (`telemetry.md`) before the window opens for a daemon-joined session, whose hooks find their run by it.

Spawn refuses a missing host file, `hosts.toml` or host entry, an unknown or unrunnable harness, or an existing window; slots, capabilities and caps are placement's alone.

**Preflight:** `engine start --check` runs `gh auth status`, then a hands-off light-tier session exercising the skill, `gh`, `engine` and `/tmp`; it exits 1 if gh failed or the session was denied, stalled or skipped a step.

A moved task resumes on its old host from the kept worktree, uncommitted work too, and elsewhere from `origin`'s branch (`coordinator.md`).
