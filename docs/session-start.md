# Starting a session

> **Owns:** how a session is started: its worktree and branch, its window, the launch line and kickoff, the run record, spawn's refusals, the preflight check, and a moved task's resume. **Not here:** host placement and slots (`hosts-and-sessions.md`), dispatch and host ops (`coordinator.md`), launch lines and tiers (`launch-lines.md`), each harness's adapter (`harnesses.md`), driving tmux (`tmux.md`), what a run records (`telemetry.md`).

The coordinator picks the host (`coordinator.md`); `control-spawn` then:

1. claims `engine/p<plan>-t<task>` before `worktree create` or `git worktree add`, taking the first free suffix from `-2` if used locally or on `origin`. A branch named `engine` blocks the namespace. A plan delivered by branch starts a new branch from the dispatch's plan tip instead of the default branch, refusing a tip `origin`'s plan branch lacks (`plan-integration.md`). The attempt records its branch when the window opens. Resume uses the newest earlier branch record, from `origin` on a fresh clone. A started attempt without a branch record uses `engine/<repo>-<task>` or `task/<repo>-<task>` if marked by its own run. Adoption refuses commits `origin` lacks or a fast-forward blocked by local changes. It removes an `.git/index.lock` only when `lsof` finds no holder or git process there. The kickoff names the resumed head and any lock removed;
2. trusts the worktree and any added directories for the harness, and opens the window `<repo>-<task>` in the session `engine`;
3. runs the launch line at the task's tier, or a plan's `planner` role, with the adapter's flags and a kickoff naming the skill's mode, task or plan, attempt, and the `reviewer` role's harness, model and effort. `ENGINE_*` variables and `ENGINE_UNATTENDED=1` (hands-off) come from `/bin/sh`, or the adapter for a daemon-joined session;
4. writes `run.json` (`telemetry.md`) before a keyed or daemon-joined window opens, then adds the window target.

Spawn refuses a missing host file, `hosts.toml` or host entry, an unknown or unrunnable harness, or an existing window; slots, capabilities and caps are placement's.

**On a named API key** (`--api-key-name`), spawn refuses, naming host and key, an undeclared or unready key or incompatible launch options. Embedded sessions use the named login on the OpenAI API. The host account and its tasks can read the credential.

**Preflight:** `engine start --check` runs `gh auth status`, then a hands-off light-tier session exercising the skill, `gh`, `engine` and `/tmp`; exits 1 if gh failed or the session was denied, stalled or skipped a step.

A same-host move can reuse the worktree, including uncommitted changes (`coordinator.md`). After recovery's restart or move, spawn refuses a worktree lacking the old session's head (`recovery-classes.md`).
