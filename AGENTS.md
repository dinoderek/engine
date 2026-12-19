# AGENTS.md

> **Owns:** the rules every session in this repo follows, and the index of every doc. **Not here:** the protocol a task follows (`docs/execution-protocol.md`), how each gate works (`docs/quality-gates.md`).

`CLAUDE.md` links here. **Links are for depth, never rules.**

## Non-negotiables

1. **Every gate is mandatory.** Get `./dev test` green before every PR; CI
   runs the same lanes. A lane that cannot run here is a setup gap: fix it
   with `./dev doctor`, never skip it. Never report an unrun lane as
   passed, or fake evidence.
2. **Tests always.** Every code change adds or updates tests for the
   behaviour it changes, in the layer `docs/testing-strategy.md` assigns. A
   gate check gets a test proving it fails on a violation.
3. **Quality targets are gates, not advice.** `./dev test` enforces:
   - per function: cognitive complexity **≤ 25**, **≤ 200** lines, nesting
     **≤ 4**, **≤ 5** parameters;
   - **≤ 500** lines per file (Markdown and `go.sum` excepted);
   - the layer rules in `scripts/import-rules.tsv`;
   - gofmt, go vet, golangci-lint, the docs check, and version pins that agree.

   Coverage (**≥ 80%**) is the `extra` lane `./dev test coverage`, outside
   `./dev test` and CI.

   Existing violations live in the shrink-only baselines
   (`scripts/*-baseline.tsv`, all empty); a `//nolint` counts as one.
4. **Hard stops.** Stop and ask the operator for:
   - the protocol's hard-stop classes (`plugins/engine/skills/build/references/hard-stops.md`);
   - **loosening a gate:** a lower threshold, a baseline row, a `//nolint`, a
     linter exclusion, a bigger word budget, or an `exempt`, `ephemeral`,
     `budget-only` or `set` row added or widened in `scripts/doc-budgets.tsv`.
5. **One Go version.** `go.mod`'s `toolchain` line is the only source. Run
   every verb and lane through `./dev`, which pins it. Docs cite `go.mod`,
   never the version.
6. **Docs describe the current state.** No history, no "previously", no
   changelog. Docs and code never cite an issue, a PR, a task or a plan, nor
   any file in `design/`, which is ephemeral. Commit messages and PR bodies
   may.

## Always load

- `docs/project-brief.md`: what engine is, its state, scope and stack.
- `docs/architecture.md`: components, layers and binding decisions.
- `docs/project-structure.md`: where everything lives and where new code goes.
- `docs/testing-strategy.md`: which test layer a claim belongs in.
- `docs/quality-gates.md`: lanes, targets, baselines, doc rules, setup, failures.

## Load on demand

| If your task… | Load |
| --- | --- |
| changes how agents plan, build or review | `plugins/engine/skills/build/SKILL.md`, `plugins/engine/skills/engine/SKILL.md` and their references |
| changes phases, roles, states or protocol principles | `docs/execution-protocol.md` |
| changes dispatch, recovery, merges, the merge queue or host ops | `docs/coordinator.md` |
| changes the `[recovery]` policy, the recovery loop, a recovery class, its incidents or budgets, or `engine recovery status` | `docs/recovery-policy.md`; for what a class does, `docs/recovery-classes.md` (cleanup: `docs/recovery-cleanup.md`; death: `docs/recovery-deaths.md`); for decision points and legacy handling, `docs/recovery-inventory.md`; for a diagnosis, `docs/recovery-diagnosis.md` |
| changes gate timings or `./dev timings` | `docs/gate-timings.md` |
| changes review records or `engine review` | `docs/review-records.md`; for metrics or exports, `docs/review-metrics.md` |
| changes the task timeline, events, phases, GitHub fetch or archive | `docs/task-timeline.md`; archive `docs/run-archive.md` |
| changes a failure's response, the recovery commands, a planned reboot or an upgrade's runbook | `docs/recovery.md` |
| changes how the coordinator reads a session's liveness, stalls, early deaths or limit recovery | `docs/session-signals.md` |
| changes Telegram alerts, callbacks, bot setup or the server watcher | `docs/telegram.md` |
| changes server records, API or credentials | `docs/control-server.md` |
| changes delivery modes, gate contracts, the acceptance rule, an integration branch or its host ops | `docs/plan-delivery.md` |
| changes a plan's final PR, finalisation turn, delivery or cleanup | `docs/plan-finalisation.md` |
| changes integration requests, evidence, queue or its coordinator pass, a plan task's start, refresh revalidation or integrated tasks' dependants | `docs/plan-integration.md` |
| changes `engine ui` or the session view | `docs/dashboard.md`; for its look, `docs/dashboard-style.md` |
| changes what `engine ui` writes, the inbox, plan and task control, its `--host`, Origin check or request keys | `docs/dashboard-writes.md` |
| changes host config, placement, attempts or session access | `docs/hosts-and-sessions.md` |
| changes how a session is started: worktree, window, launch, preflight | `docs/session-start.md` |
| changes updates, questions, pane answers or the inbox | `docs/operator-inbox.md` |
| changes an operator message's parts, limits or rendering | `docs/operator-messages.md` |
| changes a harness adapter or what the core asks of one | `docs/harnesses.md` |
| changes the prompt hook, the typed-text log or how pane answers reach the server | `docs/pane-input.md` |
| changes a harness launch line or tier, or the rules for them | `docs/launch-lines.md` |
| changes how engine drives tmux: windows, scopes, typing, working directory | `docs/tmux.md` |
| changes a host's PATH prefix, the readiness probe or its notes | `docs/readiness.md` |
| changes what is recorded about sessions or where it is stored | `docs/telemetry.md` |
| sets up GitHub access, notifications, harness sign-in or a host | `docs/operator-setup.md` |
| changes what a target repo must provide, or the shape of this file or the doc rules | `docs/project-context.md` |
| changes a Go, tool or Action version, or handles a Dependabot PR | `docs/versions.md` |
| decides something not yet settled | the drafts in `design/` |

## Docs

- **The bar.** A persistent doc holds only what (1) the code an agent loads
  anyway does not make obvious; (2) spans code locations an agent is
  unlikely to load, typically to keep product or engineering behaviour
  consistent; or (3) is a practice to follow. Cut the rest.
- **Header.** Every doc opens with one line, `> **Owns:** … **Not here:** …`.
- **Every link is a load trigger** ("if you are changing X, load Y"), never
  an unconditional "see also".
- **One place per fact.** Cite a registry that is the source
  (`scripts/lanes.tsv`, `scripts/import-rules.tsv`, `scripts/doc-budgets.tsv`,
  `go.mod`); never restate it.
- **Budgets.** In `scripts/doc-budgets.tsv`. Over budget:
  split behind a load trigger, or cut what fails the bar.
- **Keep the docs true.** A change to layout, layers, tests, gates or
  versions updates its owning doc in the same PR. A new persistent doc gets
  a row above.

`./dev test docs-check` enforces these, except the bar, link wording, one
place per fact and keeping docs true: those are yours and the reviewer's.

## Workflow

Build a task with the `build` skill (`plugins/engine/skills/build/SKILL.md`).
Default mode: **hands-off**.

- **Worktree:** `./dev worktree create <type>/<topic>` from the main checkout;
  `./dev worktree release <branch>` at cleanup.
- **Gate:** `./dev test`. Stages: static `./dev test format vet lint imports
  file-length versions docs-check harness-names`; fast `./dev test unit
  perf`.
- **Plan delivery:** focused `./dev test for <paths>` plus changed tests.
  Full `./dev test`; GitHub Actions publishes the required `gates` check.
- **Reviewer checklist:** this file.
- **PR body:** `.github/pull_request_template.md`.
- **Merge:** squash, pinned to the reviewed head.
- **Drift:** root-cause each `./dev timings drift` flag in the PR body.
- **CI failure:** read the run's `test-ai-results-*` artifacts.
- **Attribution:** commits and reviews name the actual harness and model.
