# Engine

<!--
> **Owns:** Engine overview. **Not here:** contributor rules (`AGENTS.md`).
-->

## What Engine does

**Engine coordinates coding agents from an approved plan through to merged pull requests.** Once the operator and an agent agree on scope and design, Engine schedules tasks, tracks reviews and tests, and manages merges.

- **Task scheduling.** Each task gets its own session and Git worktree. Dependencies determine which tasks can run in parallel.
- **Host selection.** Engine matches tasks to available machines. A task requiring the iOS simulator can run on a Mac while another runs on Linux.
- **Operator decisions.** Operators can monitor sessions and answer questions from the dashboard or respond to optional Telegram alerts.
- **Delivery.** Repositories can merge one pull request per task or combine reviewed tasks on an integration branch for a single pull request.

## The technology

Engine runs on macOS and Linux. A Go server stores plans, tasks and execution attempts in SQLite behind a private HTTP API. GitHub hosts code, pull requests and CI checks.

- **Coordination.** A rules-based scheduler compares stored state with live sessions to decide what can start, resume or merge without a model call.
- **Agent sessions.** Adapters launch Claude Code and Codex in tmux, locally or over SSH. The plugin supplies skills for planning and implementing tasks.
- **Recovery.** A separate agent can diagnose stalled sessions. Engine checks proposed actions against live conditions, policy and retry limits.
- **Review and test records.** The dashboard connects review findings to commits and shows test durations, failures and coverage trends for participating repositories.

## Links

[What changed in 2026](docs/what-changed-2026.md)

[Permissions](plugins/engine/skills/engine/references/permissions.md) · [Operator setup](docs/operator-setup.md) · [Execution protocol](docs/execution-protocol.md) · [Architecture](docs/architecture.md) · [Dashboard](docs/dashboard.md) · [Repository requirements](docs/project-context.md)

[Contributing](AGENTS.md) · Run `./dev doctor` then `./dev test`.
