# Quality gates

> **Owns:** the gate lanes' intent, the quality targets, baselines, the doc rules, setup, and debugging a failed gate. **Not here:** the lane list and commands (`scripts/lanes.tsv`), why the layers are what they are (`architecture.md`), where versions are pinned (`versions.md`).

## Run the gates

`./dev test` runs every required lane in parallel, with no fail-fast;
`./dev test <lane>...` runs named lanes, `./dev test for <path>...` those
paths' lanes.

Before a PR, pass every `required` lane in `scripts/lanes.tsv`. On PRs and
pushes to `main`, CI runs the same lanes on two runners, so the race-detector
suite has its cores to itself: `./dev test unit` and `./dev test --except
unit`. Each uploads `.test-ai-results/` (`test-ai-results-unit`,
`test-ai-results-lanes`), and the `gates` job passes only when both do. CI
installs tools whose absence would skip tests, and requires Chromium. No required lane runs only locally.

## What each lane enforces

| Lane | Enforces | Configured in |
| --- | --- | --- |
| `format` | `gofmt` layout, with the pinned toolchain | — |
| `vet` | `go vet` | — |
| `lint` | golangci-lint's standard linters plus the per-function targets below | `.golangci.yml`, `scripts/lint-baseline.tsv` |
| `unit` | the whole test suite passes under the race detector | `scripts/lanes.tsv` (`-timeout`) |
| `perf` | the store's performance gate, timed without the race detector | `scripts/lanes.tsv` (`-run`) |
| `file-length` | **≤ 500 lines** per text file, except Markdown and `go.sum` | `scripts/lanes.tsv` (`-max`), `scripts/file-length-baseline.tsv` |
| `imports` | the layer rules | `scripts/import-rules.tsv`, `scripts/import-baseline.tsv` |
| `versions` | the version pins agree | `docs/versions.md` says what it checks |
| `docs-check` | the doc rules below | `scripts/doc-budgets.tsv` |
| `harness-names` | no string literal or identifier names a harness outside the adapters | `scripts/lanes.tsv` (flags) |
| `coverage` (extra) | **≥ 80% of statements**, whole module, when run by name: `./dev test coverage` | `scripts/lanes.tsv` (`-min`) |

Per function (`lint`): cognitive complexity **≤ 25**, **≤ 200** lines,
control nesting **≤ 4** and **≤ 5** parameters. Every finding counts,
including several on one line.

Coverage uses `-coverpkg=./...`: code counts as covered when any package's
tests run it.

`imports` checks only layers (the compiler rejects cycles), on non-test
imports of files built on the host OS. A rule whose importer or target matches no package fails the lane.
Load `architecture.md` before changing a rule.

## Baselines only shrink

Lanes fail when a finding count differs from its baseline. Lower or delete
rows when counts fall. Every `//nolint` counts as a finding and needs a
baseline row.

For gate changes, follow the hard stops in `AGENTS.md` and record operator
agreement under **Deviations** in the PR.

## Doc rules

`docs-check` treats every tracked Markdown file as a persistent doc, except
under the `exempt`, `ephemeral` and `budget-only` prefixes in
`scripts/doc-budgets.tsv`. `.github/` is exempt (no header, budget or index
row), `design/` ephemeral (no rule applies), and `plugins/` budget-only: a
skill is not a doc and cites paths in the repos that use it, so it keeps rules
1 and 6 only. It enforces:

1. **Word budgets** (whitespace-separated words): each doc's own or the
   default. A `set` row caps docs loaded together; the `always-load` set must
   hold exactly `AGENTS.md` and the docs under its "Always load" heading.
   A doc or set at 90% of its budget or more gets a warning, never a
   failure: plan its split or cut in a docs-only change. A new or split
   doc's budget is about 115% of its words; a budget above the default or
   an existing row is still a hard stop.
2. **Links resolve and cited paths exist.** Every relative link, and every
   code-span word naming a repository path, must exist relative to the doc or
   the root, outside fenced blocks. Gitignored outputs count. Cite a file,
   never a line.
3. **The header.** The first lines carry exactly one
   `> **Owns:** … **Not here:** …` line, with no load trigger.
4. **The index is complete.** Every doc except the entrypoints (`AGENTS.md`
   and `README.md`) appears in `AGENTS.md`'s "Always load" or "Load on
   demand". `CLAUDE.md` is a symlink to `AGENTS.md`.
5. **Lane citations are real.** Every `./dev test <lane>` names a lane.
6. **No tracker or ephemeral references** in any file outside an ephemeral
   directory, `.github/` included: no issue or PR number or URL, no plan file
   path, and no path to a file in an ephemeral directory. The bare directory
   name is fine, and so are placeholders such as `#<task>`.

## Setup and debugging

`./dev doctor` installs what Homebrew can and reports any other gap with its
fix, and installs Go with Homebrew when none is on `PATH`; `./dev` sets `GOTOOLCHAIN` from go.mod, so any Go can bootstrap. For a failed gate, read
`.test-ai-results/summary.md` (one PASS or FAIL line per lane), then
`.test-ai-results/<lane>.txt`, which starts with the command and exit code,
and rerun it with `./dev test <lane>`.
