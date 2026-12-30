# Starting a session

> **Owns:** worktrees, session launch, kickoff, refusals, preflight and resume. **Not here:** placement (`hosts-and-sessions.md`), dispatch (`coordinator.md`), launch lines (`launch-lines.md`), adapters (`harnesses.md`), tmux (`tmux.md`), records (`telemetry.md`), kept sessions (`initiative-sessions.md`), troubleshooting (`assist-sessions.md`).

**Repository instructions.** On `engine repo add` or `engine repo edit <id> --version <n>`, use `--instructions <text>` or `--instructions-file <path|->` (8 KiB, 64 KiB after shell quoting). Read with `engine repo show <id>`. Clear with `--instructions ""`. Each task kickoff includes the current text, resumes too. Cards, planners and running sessions stay unchanged.

The coordinator picks the host (`coordinator.md`); `control-spawn` then:

1. claims `engine/p<plan>-t<task>` before `worktree create` or `git worktree add`, suffixing from `-2` on local or `origin` conflicts. A branch named `engine` blocks the namespace. Plan delivery branches from the dispatched plan tip, which `origin`'s plan branch must contain (`plan-integration.md`). The attempt records its branch when the window opens. Resume uses the newest earlier branch record, from `origin` on a fresh clone. Without one, a started attempt uses `engine/<repo>-<task>` or `task/<repo>-<task>` if marked by its own run. Adoption refuses commits `origin` lacks, naming the push command, or a fast-forward blocked by local changes. It removes `.git/index.lock` only if `lsof` finds no holder or git process there. The kickoff names the resumed head and any lock removed;
2. trusts the worktree and added directories for the harness, and opens the window `<repo>-<task>` in the session `engine`;
3. launches at the task tier or `planner` role with adapter flags. The kickoff names skill mode, task or plan, attempt and `reviewer` harness, model and effort. `ENGINE_*` variables and `ENGINE_UNATTENDED=1` (hands-off) come from `/bin/sh`, or the adapter for a daemon-joined session;
4. writes `run.json` (`telemetry.md`) before a keyed or daemon-joined window opens, then adds the window target.

Spawn refuses a missing host file, `hosts.toml` or host entry, an unrunnable harness, or an existing window; slots, capabilities and caps are placement's.

**On a named API key** (`--api-key-name`), spawn refuses, naming host and key, an undeclared or unready key or incompatible launch options. Embedded sessions use the named login on the OpenAI API. The host account and its tasks can read the credential.

**Preflight:** `engine start --check` runs `gh auth status`, then a hands-off light-tier session exercising the skill, `gh`, `engine` and `/tmp`; exits 1 if gh failed or the session was denied, stalled or skipped a step.

A same-host move can reuse the worktree, including uncommitted changes (`coordinator.md`). A stopped or waiting task that left some resumes only there, unless moved. After recovery's restart or move, spawn refuses a worktree lacking the old session's head (`recovery-classes.md`).
