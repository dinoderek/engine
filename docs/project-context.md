# Project context guideline

> **Owns:** what a repo must provide so executors can run hands-off. **Not here:** what the executor does (the `build` skill, `plugins/engine/skills/build/`), the protocol's phases and states (`execution-protocol.md`).

Language-neutral, the guideline names outcomes and registries; each repo picks
its tools.

## Core (every repo)

### 1. Entrypoint and loading

- `AGENTS.md` is the single entrypoint; `CLAUDE.md` symlinks to it. **Rules
  live in the file; links are for depth, never rules.** At most 1000 words:
  Non-negotiables (with the repo's extra hard-stop classes), Always load, Load
  on demand, Docs, Workflow.
- **Always load:** brief (what, state, scope, stack), architecture, project
  structure, testing strategy, quality gates; the check caps them, with
  `AGENTS.md`, at about 4000 words.
- **Load on demand:** a trigger table in `AGENTS.md` ("if your task… load…")
  is the **only** routing; the README keeps no doc table. Every persistent doc
  but the entrypoints (`AGENTS.md`, `README.md`) is in it or in always-load.
- **Persistent docs** are every tracked Markdown file outside the ephemeral
  (`design/`) and exempt directories the docs registry names (such as
  `.github/`). Each opens with one `> **Owns:** … **Not here:** …` line with
  no load trigger; its links say when to follow them.

### 2. One command per job

A single script (e.g. `./dev`) has the verbs `doctor` (fixes "can't run";
engine runs it unattended before placing work, so it never prompts and exits
non-zero while a gap remains), `run`, `test [lane | for <paths>]` (`for`: the
required lanes the paths trigger), `worktree create | release`, `deploy` and
`deps`. An unused verb is left out; the usage says so. With no verb it prints
only that usage, which engine reads. Docs cite verbs, not commands.

### 3. Worktrees

- Work in a worktree, never the main checkout; never stash (it is shared).
- `worktree create` branches from the remote's default branch into a worktree
  outside the checkout and provisions what the task needs; an existing local
  branch is checked out as it is. `worktree release` tears it down,
  idempotently.
- Engine runs `dev worktree create <branch>` when an executable `dev` at the
  root lists `worktree create` in its no-verb usage (within three minutes),
  else `git worktree add`. For a done task it runs `dev worktree release` if
  listed, `git worktree remove` on any worktree left, and deletes the local
  branch unless it holds commits the PR never got. A launch failing before its
  window opens does the same, then deletes a branch it made.

### 4. Quality gates

For plan delivery, declare the focused command and its coverage, the
unnarrowed full command, and required PR checks and publishers in `AGENTS.md`,
which the operator records before approval (`plan-delivery.md`). Keep
push-triggered workflows off plan and task branches, so intermediate pushes
run no CI.

A repo opts into scoped refresh with the exact line
`Engine refresh: ./dev test for` in its base branch's AGENTS.md (for a plan
task, at the plan tip). Its path registry must cover every input, selecting
the full suite for unknown or shared ones. Engine passes both sides' paths,
deletions and both names of a move included. Root files, shared inputs,
scripts or GitHub configuration force the full gate. For merge eligibility and
refresh evidence, load `coordinator.md`.

The exact line `Engine refresh: retain review` in the plan tip's AGENTS.md
lets a plan task's refreshed candidate that is Git's automatic merge of the
reviewed one keep its review (`plan-integration.md`).

- List lanes in `lanes.tsv`. `./dev test` runs them in parallel without
  fail-fast and writes `.test-ai-results/summary.md`. **CI runs the same
  command.** Record local-only lanes in the PR. Merge requires local gates and
  all CI checks.
- Gate records reach one of three levels per lane (`gate-records.md`):
  `lane` from the gate summary alone; `tests` when an `engine.toml` at the root
  declares the lane's test report (`go-test-json` or `junit-xml`) and its
  path; `coverage` when it also declares a coverage report (`go-cover` or
  `lcov`). Engine reads the reports and writes the record; the repo converts
  nothing. A repo without `engine.toml` stays at `lane` and changes nothing.
  `engine gate check` validates the file against the last run. The `test`
  verb's last step runs `engine gate record`.
- A rule making an agent involve the operator mid-task (agreeing lanes,
  approving a merge) blocks a hands-off run; Prepare finds it for the operator
  to change or override.
- Default targets: coverage 80% of lines and of branches (statements where the
  stack lacks branch coverage, as Go does); per function, cognitive complexity
  ≤ 25, ≤ 200 lines, nesting ≤ 4, ≤ 5 parameters; per file, ≤ 500 lines of
  code or config; no import cycles, plus layer rules (layers only where the
  compiler rejects cycles, as Go's does); lint, format, types and the docs
  check.
- Existing violations go in baselines that only shrink: a row no longer needed
  fails its lane until lowered or deleted. An inline suppression needs a row;
  loosening a target is a hard stop.
- A testing-strategy doc places each claim in a layer; a project-structure doc
  places new code; one runbook for humans covers hosted operations and
  release. The import-rules lane enforces module boundaries; prose does not.

### 5. Versions and freshness

Every version has one source file (a lockfile, say) that docs cite, never
restate. Gates run exactly that version, locally and in CI; a versions lane
fails when anything runs another or pins drift apart. Dev tools are pinned in
the stack's lockfile where possible, so the dependency bot bumps them.
`./dev deps` reports outdated packages and audit findings; a `versions.md` doc
gives each version's source and the upgrade policy. Dependabot or Renovate
runs weekly, grouped, with a cooldown; patch and minor updates merge on green.

### 6. Docs discipline

- **Budgets:** every persistent doc has a word budget in `doc-budgets.tsv`. A
  doc over budget is split or trimmed; a bigger budget, or an exempt,
  ephemeral or set row added or widened, needs the operator.
- **One place per fact:** docs cite the source registry or code.
- **A docs check**, in the repo's stack, verifies budgets, the always-load
  set, links and cited paths (files, never lines), headers, the index, cited
  gate lanes, and tracker and ephemeral references.
- **Current state only:** no "previously" or changelog (history lives in git
  and PRs). Plans and task cards live in the engine server, not the repo; docs
  and code never cite an issue, a PR or a task (commit messages and PR bodies
  may). Drafts live in one ephemeral directory, exempt from every doc rule and
  never cited.

## Optional modules

- **Product facts**, when agents keep re-deciding product behaviour: one
  stable ID per decision (`<subject>.<slug>`) with kind, status, why and code,
  run as tests; an `open` fact is a hard stop.
- **Design system**, when the repo has a UI: a catalog of **which component to
  reach for**, never its props, failing the check when it misses a component
  folder; tokens alone set colour, spacing and type, and a lint ratchet bans
  literals.
- **Isolated environments**, for stateful infrastructure: a slot lease per
  worktree, with derived ports; commands needing it refuse without it.
- **Test-directory READMEs**, for local test conventions: read one before
  editing its directory's tests.
