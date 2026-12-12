# Starting a session

> **Owns:** how a session is started: its worktree and branch, its window, the launch line and kickoff, the run record, spawn's refusals, the preflight check, and a moved task's resume. **Not here:** host placement and slots (`hosts-and-sessions.md`), dispatch and host ops (`coordinator.md`), launch lines and tiers (`launch-lines.md`), each harness's adapter (`harnesses.md`), driving tmux (`tmux.md`), what a run records (`telemetry.md`).

The coordinator picks the host (`coordinator.md`); `control-spawn` then:

1. creates the worktree on `engine/<repo>-<task>` (the repo's `worktree create`, else `git worktree add`) and marks the branch with its run (`branch.<branch>.engineRun`); a `task/<repo>-<task>` branch is the task's only when so marked; otherwise it is the repo's, never adopted. A re-dispatch adopts a marked branch, window or not, uncommitted work included, fast-forwarded to `origin` when clean and behind; refused when they diverged or `origin` is ahead of uncommitted changes; the kickoff names its head. Before adopting, it removes a `.git/index.lock` no process holds and no git process uses (needs `lsof`), noted in the kickoff; a held lock refuses adoption. An unmarked branch's resume reopens `origin`'s tip;
2. trusts the worktree, and any directory the launch adds, for its harness, and opens the window `<repo>-<task>` in the session `engine`;
3. runs the launch line at the task's tier with the adapter's flags and a kickoff naming the skill's mode, task or plan, attempt and reviewer model. `ENGINE_*` variables and `ENGINE_UNATTENDED=1` (hands-off) come from `/bin/sh`, or the adapter for a daemon-joined session;
4. writes `run.json` (`telemetry.md`) before a keyed or daemon-joined window opens, then adds the window target.

Spawn refuses a missing host file, `hosts.toml` or host entry, an unknown or unrunnable harness, or an existing window; slots, capabilities and caps are placement's.

**On a named API key** (`--api-key-name`), spawn refuses, naming host and key, an undeclared or unready key or incompatible launch options. Embedded sessions use the named login on the OpenAI API. The host account and its tasks can read the credential.

**Preflight:** `engine start --check` runs `gh auth status`, then a hands-off light-tier session exercising the skill, `gh`, `engine` and `/tmp`; exits 1 if gh failed or the session was denied, stalled or skipped a step.

A moved task resumes on its old host from the kept worktree, uncommitted work too, and elsewhere from `origin`'s branch (`coordinator.md`).
