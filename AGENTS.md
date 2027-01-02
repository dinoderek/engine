# AGENTS.md

> **Owns:** session rules and doc index. **Not here:** the task protocol (`docs/execution-protocol.md`), gate details (`docs/quality-gates.md`).

**Links are for depth, never rules.**

## Non-negotiables

1. **Every gate is mandatory.** Pass `./dev test for --diff` before every PR. It skips only lanes and packages the
   change cannot reach. `./dev test` runs all required lanes. A lane
   that cannot run here is a setup gap: fix it with `./dev doctor`, never
   skip it. Never report an unrun lane as passed, or fake evidence.
2. **Tests always.** Every code change adds or updates tests for the
   behaviour it changes, in the layer `docs/testing-strategy.md` assigns.
3. **Quality targets are gates, not advice.** `./dev test` enforces:
   - per function: cognitive complexity **≤ 25**, **≤ 200** lines, nesting
     **≤ 4**, **≤ 5** parameters;
   - **≤ 500** lines per file (Markdown and `go.sum` excepted);
   - the layer rules in `scripts/import-rules.tsv`;
   - gofmt, go vet, golangci-lint, the docs check, and version pins that agree.

   The `unit` lane runs the tests once, without the race detector, and
   fails below **80%** statement coverage.

   Violations live in the shrink-only baselines
   (`scripts/*-baseline.tsv`, all empty); a `//nolint` counts as one.
4. **Hard stops.** Stop and ask the operator for:
   - the protocol's hard-stop classes (`plugins/engine/skills/build/references/hard-stops.md`);
   - **loosening a gate:** a lower threshold, a baseline row, a `//nolint`, a
     linter exclusion, a bigger word budget, or an `exempt`, `ephemeral`,
     `budget-only` or `set` row added or widened in `scripts/doc-budgets.tsv`.
5. **One Go version.** `go.mod`'s `toolchain` line is the only source. Run
   every verb and lane through `./dev`, which pins it.
6. **Docs describe the current state.** No history, no "previously", no
   changelog. Sole exception: `docs/what-changed-2026.md` may cover 2026
   decisions and `README.md` may link to it.
   Docs and code never cite an issue, a PR, a task or a plan, nor
   a file in `design/`. Commit messages and PR bodies may.

## Always load

`docs/project-brief.md`, `docs/architecture.md`, `docs/project-structure.md`,
`docs/testing-strategy.md` and `docs/quality-gates.md`.

## Load on demand

| If your task changes… | Load |
| --- | --- |
| the 2026 retrospective | `docs/what-changed-2026.md` |
| how agents plan, build or review | `plugins/engine/skills/build/SKILL.md`, `plugins/engine/skills/engine/SKILL.md` and their references |
| phases, roles, states or protocol principles | `docs/execution-protocol.md` |
| dispatch, recovery or host ops | `docs/coordinator.md` |
| merges or the merge queue | `docs/merge-queue.md`; behind: `docs/merge-behind.md` |
| the `[recovery]` policy or loop, its classes, incidents or budgets, or `engine recovery status` | `docs/recovery-policy.md`; a class: `docs/recovery-classes.md` (cleanup: `docs/recovery-cleanup.md`; death: `docs/recovery-deaths.md`); decision points, legacy: `docs/recovery-inventory.md`; a diagnosis: `docs/recovery-diagnosis.md` |
| `./dev test`'s gate records, drift flags or CPU warning | `docs/gate-timings.md` |
| lane or package selection (`./dev test for --diff`), incremental coverage, the `unit` lane's base or `DEV_UNIT_BASE` | `docs/change-gates.md` |
| the gate record, `engine.toml`, report readers, `engine gate check`, or how runs are stored, judged and read | `docs/gate-records.md`; per case: `docs/gate-observations.md`; while running: `docs/test-stages.md` |
| `gate-report` or `engine timings`: its views, pages, keys, missing-data reasons or default branch | `docs/gate-reports.md` |
| review records or `engine review` | `docs/review-records.md`; metrics, exports: `docs/review-metrics.md` |
| the task timeline, events, phases, GitHub fetch or archive | `docs/task-timeline.md`; archive: `docs/run-archive.md` |
| a failure's response, recovery commands, a reboot or upgrade runbook | `docs/recovery.md` |
| session liveness, stalls, early deaths or limit recovery | `docs/session-signals.md` |
| Telegram commands, callbacks, bot setup or the watcher | `docs/telegram.md`; its sends: `docs/notifications.md` |
| server records, API or credentials | `docs/control-server.md` |
| assignments, `engine session`: records, routing, access or audit | `docs/focused-sessions.md` |
| delivery modes, gate contracts, acceptance rule, integration branch or its host ops | `docs/plan-delivery.md` |
| a plan's final PR, finalisation turn, delivery or cleanup | `docs/plan-finalisation.md` |
| integration requests, evidence, queue or its coordinator pass, a plan task's start, refresh revalidation or integrated tasks' dependants | `docs/plan-integration.md` |
| `engine ui` or the session view | `docs/dashboard.md`; its look: `docs/dashboard-style.md` |
| initiatives, ideas, findings | `docs/initiatives.md`; files, startup: `docs/initiative-documents.md`; search, index: `docs/initiative-search.md`; evidence, supersession: `docs/initiative-curation.md`; page, closing: `docs/initiative-page.md` |
| dropping, reopening, deleting, restoring, overriding work | `docs/changing-work.md` |
| what `engine ui` writes, the inbox, plan and task control, its `--host`, Origin check or request keys | `docs/dashboard-writes.md` |
| host config, placement, parking, attempts or session access | `docs/hosts-and-sessions.md` |
| kept sessions, `session-*` ops, quiet holds | `docs/initiative-sessions.md`; rounds: `docs/initiative-rounds.md`; troubleshooting: `docs/assist-sessions.md` |
| a session's worktree, window, launch or preflight | `docs/session-start.md` |
| unattended decisions or overturns | `docs/unattended.md` |
| updates, questions, pane answers or the inbox | `docs/operator-inbox.md` |
| an operator message's parts, limits or rendering | `docs/operator-messages.md` |
| a harness adapter, its contract | `docs/harnesses.md` |
| the prompt hook, typed-text log or how pane text reaches the server | `docs/pane-input.md` |
| a harness launch line or tier | `docs/launch-lines.md` |
| tmux: windows, scopes, typing, working directory | `docs/tmux.md` |
| a host's PATH prefix, the readiness probe or its notes | `docs/readiness.md` |
| what sessions record | `docs/telemetry.md` |
| report records or views: steps, results, stuck, the Now and Progress pages, report settings | `docs/reports.md`; `engine queue`: `docs/queue-report.md` |
| (or sets up) GitHub access, notifications, harness sign-in or a host | `docs/operator-setup.md` |
| what a target repo must provide, this file's shape or the doc rules | `docs/project-context.md` |
| a Go, tool or Action version (or handles a Dependabot PR) | `docs/versions.md` |
| (or decides) something unsettled | drafts in `design/` |

## Docs

- **The bar.** A persistent doc holds only what (1) the code an agent loads
  anyway does not make obvious; (2) spans code locations an agent is
  unlikely to load; or (3) is a practice to follow. Cut the rest.
- **Every link is a load trigger**: "if you change X, load Y".
- **One place per fact.** Cite the source registry, such as
  `scripts/lanes.tsv` or `go.mod`; never restate it.
- **Over budget,** split behind a load trigger, or cut what fails the bar.
- **Keep the docs true.** A change to layout, layers, tests, gates or
  versions updates its owning doc in the same PR.

`./dev test docs-check` enforces the rules in `docs/quality-gates.md`.

## Workflow

Build tasks with the `build` skill, by default **hands-off**.

- **Worktree:** `./dev worktree create <type>/<topic>` from the main checkout;
  `./dev worktree release <branch>` at cleanup.
- **Gate:** `./dev test for --diff`. Stages: static `./dev test format vet
  lint imports file-length versions docs-check harness-names`; fast
  `./dev test unit`; then the gate on the approved diff. Only for complex
  concurrency, also run `./dev test for --diff --only race` (`docs/change-gates.md`).
- **Plan delivery:** focused `./dev test for <paths>` plus changed tests.
  Full `./dev test`; GitHub Actions publishes the required `gates` check.
- **PR body:** `.github/pull_request_template.md`.
- **Merge:** squash.
- **Drift:** root-cause each `gate run` drift flag in the PR body.
- **CI failure:** read its `test-ai-results-*` artifacts.
- **Attribution:** commits and reviews name the actual harness and model.
