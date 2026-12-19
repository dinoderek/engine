# Project brief

> **Owns:** what engine is, its current state, its scope and its stack. **Not here:** how the parts fit together (`architecture.md`), where files live (`project-structure.md`).

## What

engine runs hands-off feature builds for agent-driven repos. Operator and
agent agree requirements and design, an agent plans the work, and a
coordinator runs each task in its own session through a merged PR.

| Part | What it is |
| --- | --- |
| Execution protocol | Phases, roles and states from requirements to merge. |
| Coordinator | `engine serve` starts sessions on local or SSH hosts without an LLM; a short-lived diagnostic agent advises its recovery. |
| Skills | One Claude Code and Codex plugin: `build` for one task through merge, `engine` for server planning and execution. |
| Control server | Private API for plans, tasks, attempts, updates, operator inbox and merge queues. |
| Hosts, telemetry | Host harnesses, slots and capabilities; run records and logs. |
| Project context guideline | Repo requirements for hands-off execution. |

## State

The local dashboard reads and supports a fixed set of operator writes.
`engine upgrade` upgrades the fleet. `./dev` runs the repo's gates.
Recovery diagnoses the timeouts and failures its classes cover, then acts
autonomously by default, within the `[recovery]` policy of `hosts.toml`.

## Scope

Plans live exclusively on the control server. GitHub carries code, PRs and CI.
Engine has no deploy target or `./dev deploy` verb.

## Stack

Go, one module, version pinned in `go.mod`. External tools: `git`, `gh`,
`tmux`, `ssh`, the harnesses and `sqlite3` for the Codex reader.
