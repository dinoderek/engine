# Quality gates

> **Owns:** the gate lanes' intent, baselines, the doc rules, setup, and debugging a failed gate. **Not here:** the quality targets (`AGENTS.md`), the lane list and commands (`scripts/lanes.tsv`), why the layers are what they are (`architecture.md`), where versions are pinned (`versions.md`), how a change selects lanes and packages and how its incremental coverage is judged (`change-gates.md`).

## Run the gates

`./dev test` runs every required lane in parallel, with no fail-fast;
`./dev test <lane>...` runs named lanes, `./dev test for <path>...` those
paths' lanes, and `./dev test for --diff [<base>]` the required lanes and
packages the change since its base can reach (`change-gates.md`).

Before a PR, pass `./dev test for --diff`. On PRs and pushes to `main`, CI
runs the same command on two runners, `--only unit` and `--except unit`,
uploading `test-ai-results-unit` and `test-ai-results-lanes`; `gates` needs
both. CI passes the base in `DEV_UNIT_BASE`. A newer push to a PR cancels
its older run; runs on `main` are never cancelled. CI runs no `race` lane: the
`nightly` workflow runs it on every package each night, and can be started
by hand. Both install, through `.github/actions/test-tools/`, the tools
whose absence would skip tests, and require Chromium.

## What each lane enforces

| Lane | Enforces | Configured in |
| --- | --- | --- |
| `format` | `gofmt` layout, with the pinned toolchain | — |
| `vet` | `go vet` | — |
| `lint` | golangci-lint's standard linters plus the per-function targets; every finding counts, even several on one line | `.golangci.yml`, `scripts/lint-baseline.tsv` |
| `unit` | the selected packages' tests pass, run once without the race detector, so the store's performance gate is timed; on a run of every package, **≥ 80% of statements** run by any package's tests (`-coverpkg=./...`) and CPU time stays within budget; incremental coverage: **≥ 80% of the change's statements**, or at most 3 not run; writes the timings and `coverage.out` to the results directory | `scripts/lanes.tsv` (`-min`, `-changed-min`, `-changed-allow`, `-timeout`, `-cpu-budget`) |
| `file-length` | the per-file line limit | `scripts/lanes.tsv` (`-max`), `scripts/file-length-baseline.tsv` |
| `imports` | the layer rules | `scripts/import-rules.tsv`, `scripts/import-baseline.tsv` |
| `versions` | the version pins agree | `docs/versions.md` |
| `docs-check` | the doc rules below | `scripts/doc-budgets.tsv` |
| `harness-names` | no string literal or identifier names a harness outside the adapters | `scripts/lanes.tsv` (flags) |
| `race` (extra) | the tests pass under the race detector: nightly every package's; off CI, `./dev test for --diff` adds it on a change to concurrent code (`change-gates.md`) | `scripts/lanes.tsv` (`-timeout`) |

`imports` checks only layers (the compiler rejects cycles), on non-test
imports of files built on the host OS. A rule whose importer or target matches no package fails the lane.

## Baselines only shrink

Lanes fail when a finding count differs from its baseline. Lower or delete
rows when counts fall. A `//nolint` needs a baseline row. Record the
operator's agreement to a gate change under **Deviations** in the PR.

## Doc rules

`docs-check` treats every tracked Markdown file as a persistent doc, except
under the `exempt`, `ephemeral` and `budget-only` prefixes in
`scripts/doc-budgets.tsv`, whose comments say what each skips. Skills are
budget-only because they cite paths in the repos that use them. It enforces:

1. **Word budgets:** each doc's own or the default. The `always-load` set
   must hold exactly `AGENTS.md` and the docs under its "Always load" heading.
   A doc or set at 90% of its budget or more gets a warning, never a
   failure: plan its split or cut in a docs-only change. A new or split
   doc's budget is about 115% of its words; one above the default is a hard
   stop.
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
6. **No tracker or ephemeral references** outside an ephemeral directory,
   `.github/` included: no issue or PR number or URL, plan file path, or path
   to a file in an ephemeral directory. Bare directory names and placeholders
   such as `#<task>` are fine.

## Setup and debugging

`./dev doctor` installs what Homebrew can, Go included when none is on
`PATH`, and reports any other gap with its fix; `./dev` sets `GOTOOLCHAIN`
from go.mod, so any Go can bootstrap. For a failed gate, read
`.test-ai-results/summary.md`, then `.test-ai-results/<lane>.txt`, and rerun
it with `./dev test <lane>`.
